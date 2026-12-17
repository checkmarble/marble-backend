package sargen

import (
	"bytes"
	"context"
	"io"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"gocloud.dev/blob"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

// writeAnalysis stands in for the analyst writing the analysis, which has no
// route of its own here: it stores the text and writes it in the format's
// analyst field as a manual value, under the same version check as any edit.
func writeAnalysis(ctx context.Context, uc *Usecase, id uuid.UUID, version int, analysis string) (core.DeclarationState, error) {
	return uc.editDeclaration(ctx, id, version, func(e *declarationEdit) error {
		e.Analysis = analysis
		path, err := e.Format.Spec().AnalystLeaf()
		if err != nil || path == "" {
			return err
		}
		res := core.ApplyFills(e.Format.Spec(), e.Doc, []core.Fill{{
			Path: path, Value: analysis, Origin: core.OriginManual,
		}}, core.ApplyOptions{Overwrite: core.OverwriteAll})
		issues := make([]core.Issue, 0, len(res.Rejected))
		for _, r := range res.Rejected {
			issues = append(issues, r.Issue)
		}
		if len(issues) > 0 {
			return issuesToError(issues)
		}
		return nil
	})
}

// fakes groups the in-memory collaborators of a test usecase.
type fakes struct {
	OrgId   uuid.UUID
	CaseId  uuid.UUID
	InboxId uuid.UUID
	// Ctx carries credentials of OrgId.
	Ctx context.Context

	// SiblingCaseId is another case of OrgId (same inbox). OtherOrgId,
	// OtherInboxId and OtherCaseId belong to another organization.
	SiblingCaseId uuid.UUID
	OtherOrgId    uuid.UUID
	OtherInboxId  uuid.UUID
	OtherCaseId   uuid.UUID

	Repo      *fakeRepo
	Blobs     *fakeBlobs
	Security  *fakeSecurity
	Tx        *fakeTxFactory
	CaseFiles *fakeCaseFiles

	Decisions    *fakeDecisions
	Ingested     *fakeIngested
	CaseEntities *fakeCaseEntities
	Selection    *fakeSelectionRepo
	Mappings     *fakeMappingsRepo
	DataModel    *fakeDataModel

	// Generation jobs, tasks, questions; the enqueuer and the AI access check
	// (allowed by default: f.AI.Deny()); the usecase clock (starts at a fixed
	// instant, f.Clock.Advance(d)).
	Gen      *fakeGenRepo
	Enqueuer *fakeEnqueuer
	AI       *fakeAiAccess
	Clock    *fakeClock
}

// newTestUsecase wires a Usecase on in-memory fakes. The case (fakes.CaseId,
// organization fakes.OrgId, inbox fakes.InboxId) exists and is accessible;
// fakes.SiblingCaseId is another case of the same organization and
// fakes.OtherCaseId a case of fakes.OtherOrgId. Readers serve each
// organization's data only to that organization.
// Call f.Security.Forbid() to make ReadOrUpdateCase fail. Inject a custom
// format with uc.formatGetter = ....
func newTestUsecase(t *testing.T) (*Usecase, *fakes) {
	t.Helper()
	f := &fakes{
		OrgId:         uuid.New(),
		CaseId:        uuid.New(),
		InboxId:       uuid.New(),
		SiblingCaseId: uuid.New(),
		OtherOrgId:    uuid.New(),
		OtherInboxId:  uuid.New(),
		OtherCaseId:   uuid.New(),
		Repo:          newFakeRepo(),
		Blobs:         &fakeBlobs{files: map[string][]byte{}, contentTypes: map[string]string{}},
		Security:      &fakeSecurity{},
		Tx:            &fakeTxFactory{},
		CaseFiles:     &fakeCaseFiles{},
	}
	f.Decisions = &fakeDecisions{DefaultCase: f.CaseId.String()}
	f.DataModel = &fakeDataModel{OrgId: f.OrgId}
	f.Ingested = newFakeIngested()
	f.Ingested.OrgId = f.OrgId
	f.Ingested.model = f.DataModel
	f.CaseEntities = &fakeCaseEntities{CaseId: f.CaseId.String(), ingested: f.Ingested}
	f.Selection = &fakeSelectionRepo{}
	f.Mappings = &fakeMappingsRepo{}
	f.Clock = &fakeClock{t: time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)}
	f.Repo.now = f.Clock.Now
	f.Gen = newFakeGenRepo(f.Clock.Now)
	f.Enqueuer = &fakeEnqueuer{}
	f.AI = &fakeAiAccess{allowed: true}
	f.Ctx = context.WithValue(context.Background(), utils.ContextKeyCredentials,
		models.Credentials{OrganizationId: f.OrgId})
	uc := NewUsecase(Deps{
		ExecutorFactory:          fakeExecFactory{},
		TransactionFactory:       f.Tx,
		EnforceCaseSecurity:      f.Security,
		EnforceDataModelSecurity: f.Security,
		Repository:               f.Repo,
		CaseEvents:               f.Repo,
		CaseReader:               fakeCaseReader{f},
		CaseFiles:                f.CaseFiles,
		InboxReader:              fakeInboxReader{f},
		BlobRepository:           f.Blobs,
		BucketUrl:                "mem://bucket",
		SelectionRepo:            f.Selection,
		MappingsRepo:             f.Mappings,
		DecisionReader:           f.Decisions,
		CaseEntityLister:         f.CaseEntities,
		CaseEntityObjects:        f.CaseEntities,
		IngestedReader:           f.Ingested,
		DataModelReader:          f.DataModel,
		Generation:               f.Gen,
		Enqueuer:                 f.Enqueuer,
		AiAccess:                 f.AI,
		JobTimeout:               30 * time.Minute,
		Now:                      f.Clock.Now,
	})
	return uc, f
}

// fakeExecFactory embeds the interface: only NewExecutor is used.
type fakeExecFactory struct {
	executor_factory.ExecutorFactory
}

func (fakeExecFactory) NewExecutor() repositories.Executor { return &mocks.Executor{} }

// errFakeRetriable stands for a deadlock or a serialization failure: the fake
// transaction runs fn again, like the real one.
var errFakeRetriable = errors.New("fake serialization failure")

// fakeTxFactory runs fn on a placeholder transaction (the fakes ignore it; there
// is no rollback). Like the real one, it retries fn once on a retriable error
// and wraps the error it returns ("Error executing transaction"). It embeds
// the interface: only Transaction is used.
type fakeTxFactory struct {
	executor_factory.TransactionFactory
	// FailAfterCommit is returned once fn succeeded: the outcome of the commit
	// is unknown to the caller (connection lost during COMMIT). The fakes keep
	// what fn wrote, as if the commit had happened.
	FailAfterCommit error
}

func (t *fakeTxFactory) Transaction(ctx context.Context, fn func(tx repositories.Transaction) error) error {
	err := fn(&mocks.Transaction{})
	if errors.Is(err, errFakeRetriable) {
		err = fn(&mocks.Transaction{})
	}
	if err == nil {
		err = t.FailAfterCommit
	}
	return errors.Wrap(err, "Error executing transaction")
}

type fakeCaseReader struct{ f *fakes }

func (r fakeCaseReader) GetCaseById(_ context.Context, _ repositories.Executor, caseId string) (models.Case, error) {
	switch caseId {
	case r.f.CaseId.String(), r.f.SiblingCaseId.String():
		return models.Case{Id: caseId, OrganizationId: r.f.OrgId, InboxId: r.f.InboxId}, nil
	case r.f.OtherCaseId.String():
		return models.Case{Id: caseId, OrganizationId: r.f.OtherOrgId, InboxId: r.f.OtherInboxId}, nil
	}
	return models.Case{}, models.NotFoundError
}

// fakeInboxReader lists the inbox of each organization; an organization
// without fixtures has none.
type fakeInboxReader struct{ f *fakes }

func (r fakeInboxReader) ListInboxes(_ context.Context, _ repositories.Executor, orgId uuid.UUID, _ bool) ([]models.Inbox, error) {
	switch orgId {
	case r.f.OrgId:
		return []models.Inbox{{Id: r.f.InboxId, OrganizationId: orgId}}, nil
	case r.f.OtherOrgId:
		return []models.Inbox{{Id: r.f.OtherInboxId, OrganizationId: orgId}}, nil
	}
	return nil, nil
}

type fakeSecurity struct {
	mu                   sync.Mutex
	forbidden            bool
	forbidDataModelWrite bool
}

func (s *fakeSecurity) Forbid() { s.mu.Lock(); s.forbidden = true; s.mu.Unlock() }

func (s *fakeSecurity) ForbidDataModelWrite() {
	s.mu.Lock()
	s.forbidDataModelWrite = true
	s.mu.Unlock()
}

func (s *fakeSecurity) ReadOrUpdateCase(_ models.CaseMetadata, _ []uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.forbidden {
		return errors.Wrap(models.ForbiddenError, "case not accessible")
	}
	return nil
}

func (s *fakeSecurity) WriteDataModel(_ uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.forbidden || s.forbidDataModelWrite {
		return errors.Wrap(models.ForbiddenError, "data model write forbidden")
	}
	return nil
}

// fakeRepo is an in-memory SarDeclarationRepository with optimistic versioning.
type fakeRepo struct {
	mu           sync.Mutex
	Declarations map[uuid.UUID]models.SarDeclaration
	Settings     map[string]models.SarOrgFormatSettings // key: orgId/family
	Exports      map[uuid.UUID]models.SarDeclarationExport
	// FailExportCreate makes CreateSarDeclarationExport fail.
	FailExportCreate error
	// FailExportCreateOnce makes the next CreateSarDeclarationExport fail, once.
	FailExportCreateOnce error
	// CreatedInTx and SummaryReadsInTx record whether the declaration was
	// created, and each exports summary (the last read of buildState) was read,
	// in a transaction.
	CreatedInTx      bool
	SummaryReadsInTx []bool
	// OnLock, when set, runs under the repository lock each time a declaration
	// is read for update, on the copy about to be returned. It may edit the
	// stored row through r (no locking there) to simulate a concurrent write
	// committed before the lock, or edit the copy to simulate a row that changed
	// under the lock.
	OnLock func(r *fakeRepo, d *models.SarDeclaration)
	// Transitions are the recorded state changes; CaseEvents the case events.
	Transitions []models.SarDeclarationTransition
	CaseEvents  []models.CreateCaseEventAttributes
	Documents   map[uuid.UUID]map[uuid.UUID]models.SarDeclarationDocument
	Ratings     map[uuid.UUID]map[string]models.SarConfidenceRating
	// Acknowledgments are the uploaded acknowledgments of receipt; FailAcknowledgmentCreate
	// makes CreateSarAcknowledgment fail.
	Acknowledgments          map[uuid.UUID]models.SarAcknowledgment
	FailAcknowledgmentCreate error
	now                      func() time.Time
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		Declarations: map[uuid.UUID]models.SarDeclaration{},
		Settings:     map[string]models.SarOrgFormatSettings{},
		Exports:      map[uuid.UUID]models.SarDeclarationExport{},
		Documents:    map[uuid.UUID]map[uuid.UUID]models.SarDeclarationDocument{},
		Ratings:      map[uuid.UUID]map[string]models.SarConfidenceRating{},

		Acknowledgments: map[uuid.UUID]models.SarAcknowledgment{},
	}
}

func (r *fakeRepo) CreateSarAcknowledgment(_ context.Context, _ repositories.Executor, a models.SarAcknowledgment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.FailAcknowledgmentCreate != nil {
		return r.FailAcknowledgmentCreate
	}
	r.Acknowledgments[a.Id] = a
	return nil
}

func (r *fakeRepo) GetSarAcknowledgment(_ context.Context, _ repositories.Executor, id uuid.UUID) (models.SarAcknowledgment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.Acknowledgments[id]
	if !ok {
		return models.SarAcknowledgment{}, errors.Wrap(models.NotFoundError, "acknowledgment")
	}
	return a, nil
}

func inTx(exec repositories.Executor) bool {
	_, ok := exec.(*mocks.Transaction)
	return ok
}

func (r *fakeRepo) CreateSarDeclaration(_ context.Context, exec repositories.Executor, d models.SarDeclaration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.CreatedInTx = inTx(exec)
	if d.Version == 0 {
		d.Version = 1
	}
	if d.Status == "" {
		d.Status = models.SarStatusPending
	}
	if d.Status.IsCurrent() {
		for _, e := range r.Declarations {
			if e.CaseId == d.CaseId && e.Status.IsCurrent() {
				return models.ErrSarCurrentExists // the unique index
			}
		}
	}
	r.Declarations[d.Id] = d
	return nil
}

func (r *fakeRepo) UpdateSarDeclarationStatus(_ context.Context, _ repositories.Executor,
	d models.SarDeclaration, t models.SarDeclarationTransition,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	stored, ok := r.Declarations[d.Id]
	if !ok {
		return models.NotFoundError
	}
	stored.Status, stored.SubmittedAt, stored.SubmittedBy = d.Status, d.SubmittedAt, d.SubmittedBy
	stored.CancelledAt, stored.CancelledBy, stored.CancelReason = d.CancelledAt, d.CancelledBy, d.CancelReason
	if d.Filing != nil {
		stored.Filing = d.Filing
	}
	stored.UpdatedAt = time.Now()
	r.Declarations[d.Id] = stored
	r.Transitions = append(r.Transitions, t)
	return nil
}

func (r *fakeRepo) ListSarDeclarationTransitions(_ context.Context, _ repositories.Executor,
	declarationId uuid.UUID,
) ([]models.SarDeclarationTransition, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []models.SarDeclarationTransition{}
	for _, t := range r.Transitions {
		if t.DeclarationId == declarationId {
			out = append(out, t)
		}
	}
	return out, nil
}

func (r *fakeRepo) CreateCaseEvent(_ context.Context, _ repositories.Executor,
	attrs models.CreateCaseEventAttributes,
) (models.CaseEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.CaseEvents = append(r.CaseEvents, attrs)
	return models.CaseEvent{EventType: attrs.EventType}, nil
}

func (r *fakeRepo) GetSarDeclaration(_ context.Context, _ repositories.Executor, id uuid.UUID) (models.SarDeclaration, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.Declarations[id]
	if !ok {
		return models.SarDeclaration{}, errors.Wrap(models.NotFoundError, "declaration")
	}
	return d, nil
}

func (r *fakeRepo) GetSarDeclarationForUpdate(_ context.Context, _ repositories.Executor, id uuid.UUID) (models.SarDeclaration, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.Declarations[id]
	if !ok {
		return models.SarDeclaration{}, errors.Wrap(models.NotFoundError, "declaration")
	}
	if r.OnLock != nil {
		r.OnLock(r, &d)
	}
	return d, nil
}

func (r *fakeRepo) ListSarDeclarationsByCase(_ context.Context, _ repositories.Executor, caseId uuid.UUID) ([]models.SarDeclaration, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []models.SarDeclaration{}
	for _, d := range r.Declarations {
		if d.CaseId == caseId {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (r *fakeRepo) UpdateSarDeclarationDocument(_ context.Context, _ repositories.Executor, id uuid.UUID,
	expectedVersion int, document []byte, analysis string,
) (int, error) {
	return r.updateVersioned(id, expectedVersion, func(d *models.SarDeclaration) {
		d.Document, d.Analysis = document, analysis
	})
}

func (r *fakeRepo) updateVersioned(id uuid.UUID, expectedVersion int, mutate func(*models.SarDeclaration)) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.Declarations[id]
	if !ok || d.Version != expectedVersion {
		return 0, models.ErrSarVersionConflict
	}
	if mutate != nil {
		mutate(&d)
	}
	d.Version++
	d.UpdatedAt = time.Now()
	r.Declarations[id] = d
	return d.Version, nil
}

func (r *fakeRepo) UpdateSarDeclarationStructuredContext(_ context.Context, _ repositories.Executor, id uuid.UUID,
	expectedVersion int, document []byte, analysis string, sc *models.SarStructuredContext,
) (int, error) {
	return r.updateVersioned(id, expectedVersion, func(d *models.SarDeclaration) {
		d.Document, d.Analysis, d.StructuredContext = document, analysis, sc
	})
}

func (r *fakeRepo) BumpSarDeclarationVersion(_ context.Context, _ repositories.Executor, id uuid.UUID,
	expectedVersion int,
) (int, error) {
	return r.updateVersioned(id, expectedVersion, nil)
}

func (r *fakeRepo) ListSarDeclarationDocuments(_ context.Context, _ repositories.Executor, declarationId uuid.UUID) ([]models.SarDeclarationDocument, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.Documents[declarationId]
	out := make([]models.SarDeclarationDocument, 0, len(m))
	for _, doc := range m {
		out = append(out, doc)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].CaseFileId.String() < out[j].CaseFileId.String()
	})
	return out, nil
}

func (r *fakeRepo) CountSarDeclarationDocuments(_ context.Context, _ repositories.Executor, declarationId uuid.UUID) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.Documents[declarationId]), nil
}

func (r *fakeRepo) UpsertSarDeclarationDocument(_ context.Context, _ repositories.Executor, doc models.SarDeclarationDocument) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Documents[doc.DeclarationId] == nil {
		r.Documents[doc.DeclarationId] = map[uuid.UUID]models.SarDeclarationDocument{}
	}
	r.Documents[doc.DeclarationId][doc.CaseFileId] = doc
	return nil
}

func (r *fakeRepo) DeleteSarDeclarationDocument(_ context.Context, _ repositories.Executor, declarationId, caseFileId uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.Documents[declarationId], caseFileId)
	return nil
}

func ratingKey(sectionKey string, role models.SarConfidenceRatingRole) string {
	return sectionKey + "|" + string(role)
}

func (r *fakeRepo) ListSarConfidenceRatings(_ context.Context, _ repositories.Executor, declarationId uuid.UUID) ([]models.SarConfidenceRating, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.Ratings[declarationId]
	out := make([]models.SarConfidenceRating, 0, len(m))
	for _, rating := range m {
		out = append(out, rating)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SectionKey != out[j].SectionKey {
			return out[i].SectionKey < out[j].SectionKey
		}
		return out[i].Role < out[j].Role
	})
	return out, nil
}

func (r *fakeRepo) UpsertSarConfidenceRating(_ context.Context, _ repositories.Executor, rating models.SarConfidenceRating) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Ratings[rating.DeclarationId] == nil {
		r.Ratings[rating.DeclarationId] = map[string]models.SarConfidenceRating{}
	}
	r.Ratings[rating.DeclarationId][ratingKey(rating.SectionKey, rating.Role)] = rating
	return nil
}

func (r *fakeRepo) UpdateSarDeclarationNarrative(_ context.Context, _ repositories.Executor, id uuid.UUID,
	narrative string, sc models.SarStructuredContext, at time.Time,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.Declarations[id]
	if !ok {
		return models.NotFoundError
	}
	d.NarrativeDraft, d.NarrativeDraftedAt, d.StructuredContext = narrative, &at, &sc
	r.Declarations[id] = d
	return nil
}

func settingsKey(orgId uuid.UUID, family string) string { return orgId.String() + "/" + family }

func (r *fakeRepo) GetSarOrgFormatSettings(_ context.Context, _ repositories.Executor, orgId uuid.UUID, family string) (*models.SarOrgFormatSettings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.Settings[settingsKey(orgId, family)]
	if !ok {
		return nil, nil
	}
	return &s, nil
}

func (r *fakeRepo) UpsertSarOrgFormatSettings(_ context.Context, _ repositories.Executor, s models.SarOrgFormatSettings) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Settings[settingsKey(s.OrganizationId, s.FormatFamily)] = s
	return nil
}

func (r *fakeRepo) CreateSarDeclarationExport(_ context.Context, _ repositories.Executor, e models.SarDeclarationExport) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.FailExportCreate != nil {
		return r.FailExportCreate
	}
	if err := r.FailExportCreateOnce; err != nil {
		r.FailExportCreateOnce = nil
		return err
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	r.Exports[e.Id] = e
	return nil
}

func (r *fakeRepo) GetSarDeclarationExport(_ context.Context, _ repositories.Executor, id uuid.UUID) (models.SarDeclarationExport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.Exports[id]
	if !ok {
		return models.SarDeclarationExport{}, errors.Wrap(models.NotFoundError, "export")
	}
	return e, nil
}

// ListSarDeclarationExports returns newest first.
func (r *fakeRepo) ListSarDeclarationExports(_ context.Context, _ repositories.Executor, declarationId uuid.UUID) ([]models.SarDeclarationExport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []models.SarDeclarationExport{}
	for _, e := range r.Exports {
		if e.DeclarationId == declarationId {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (r *fakeRepo) GetLatestSarDeclarationExportMeta(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) (*models.SarDeclarationExport, error) {
	list, err := r.ListSarDeclarationExports(ctx, exec, declarationId)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	e := list[0]
	return &e, nil
}

func (r *fakeRepo) GetSarDeclarationExportsSummary(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) (int, *time.Time, error) {
	r.mu.Lock()
	r.SummaryReadsInTx = append(r.SummaryReadsInTx, inTx(exec))
	r.mu.Unlock()
	list, _ := r.ListSarDeclarationExports(ctx, exec, declarationId)
	if len(list) == 0 {
		return 0, nil, nil
	}
	last := list[0].CreatedAt
	return len(list), &last, nil
}

// fakeCaseFiles is an in-memory CaseFileReader.
type fakeCaseFiles struct {
	mu    sync.Mutex
	files []models.CaseFile
}

func (c *fakeCaseFiles) Add(cf models.CaseFile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files = append(c.files, cf)
}

func (c *fakeCaseFiles) GetCasesFileByCaseId(_ context.Context, _ repositories.Executor, caseId string) ([]models.CaseFile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []models.CaseFile{}
	for _, cf := range c.files {
		if cf.CaseId == caseId {
			out = append(out, cf)
		}
	}
	return out, nil
}

// fakeBlobs is an in-memory BlobStore keyed by "<bucketUrl>/<key>".
type fakeBlobs struct {
	mu           sync.Mutex
	files        map[string][]byte
	contentTypes map[string]string
}

func (b *fakeBlobs) Put(key string, content []byte, contentType string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.files == nil {
		b.files = map[string][]byte{}
	}
	if b.contentTypes == nil {
		b.contentTypes = map[string]string{}
	}
	b.files[key] = append([]byte(nil), content...)
	if contentType != "" {
		b.contentTypes[key] = contentType
	}
}

func (b *fakeBlobs) GetBlobAttributes(_ context.Context, _ string, key string) (blob.Attributes, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.files[key]
	if !ok {
		return blob.Attributes{}, errors.Wrap(models.NotFoundError, "blob")
	}
	return blob.Attributes{
		Size:        int64(len(c)),
		ContentType: b.contentTypes[key],
	}, nil
}

// Keys returns the stored keys (without bucket url) sorted.
func (b *fakeBlobs) Keys() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []string{}
	for k := range b.files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Content returns the bytes stored under key and whether it exists.
func (b *fakeBlobs) Content(key string) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.files[key]
	return c, ok
}

type memWriter struct {
	bytes.Buffer
	onClose func([]byte)
}

func (w *memWriter) Close() error { w.onClose(w.Bytes()); return nil }

func (b *fakeBlobs) OpenStream(_ context.Context, _ string, key string, _ string) (io.WriteCloser, error) {
	return &memWriter{onClose: func(p []byte) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.files[key] = append([]byte(nil), p...)
	}}, nil
}

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

func (b *fakeBlobs) GetBlob(_ context.Context, _ string, key string, _ ...repositories.GetBlobOption) (models.Blob, error) {
	c, ok := b.Content(key)
	if !ok {
		return models.Blob{}, errors.Wrap(models.NotFoundError, "blob")
	}
	return models.Blob{FileName: key, ReadCloser: nopSeekCloser{bytes.NewReader(c)}}, nil
}

func (b *fakeBlobs) DeleteFile(ctx context.Context, _ string, key string) error {
	// Like a real bucket client, a cancelled context deletes nothing.
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.files, key)
	return nil
}

// Compile-time interface checks.
var (
	_ SarDeclarationRepository = (*fakeRepo)(nil)
	_ BlobStore                = (*fakeBlobs)(nil)
	_ CaseSecurity             = (*fakeSecurity)(nil)

	_ SarSelectionRepository = (*fakeSelectionRepo)(nil)
	_ DecisionReader         = (*fakeDecisions)(nil)
	_ CaseEntityLister       = (*fakeCaseEntities)(nil)
	_ CaseEntityObjectReader = (*fakeCaseEntities)(nil)
	_ IngestedDataReader     = (*fakeIngested)(nil)
	_ DataModelReader        = (*fakeDataModel)(nil)
)
