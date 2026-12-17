package sargen

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"gocloud.dev/blob"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/usecases/sargen/formats"
	"github.com/checkmarble/marble-backend/utils"
)

// SarDeclarationRepository is the subset of the declaration repository used here.
type SarDeclarationRepository interface {
	CreateSarDeclaration(ctx context.Context, exec repositories.Executor, d models.SarDeclaration) error
	GetSarDeclaration(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.SarDeclaration, error)
	GetSarDeclarationForUpdate(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.SarDeclaration, error)
	ListSarDeclarationsByCase(ctx context.Context, exec repositories.Executor, caseId uuid.UUID) ([]models.SarDeclaration, error)
	// UpdateSarDeclarationDocument returns the new version, or models.ErrSarVersionConflict.
	UpdateSarDeclarationDocument(ctx context.Context, exec repositories.Executor, id uuid.UUID,
		expectedVersion int, document []byte, analysis, extraInfo string) (int, error)
	UpdateSarDeclarationStructuredContext(ctx context.Context, exec repositories.Executor, id uuid.UUID,
		expectedVersion int, document []byte, analysis, extraInfo string, sc *models.SarStructuredContext) (int, error)
	BumpSarDeclarationVersion(ctx context.Context, exec repositories.Executor, id uuid.UUID,
		expectedVersion int) (int, error)
	GetSarOrgFormatSettings(ctx context.Context, exec repositories.Executor, orgId uuid.UUID,
		family string) (*models.SarOrgFormatSettings, error)
	UpsertSarOrgFormatSettings(ctx context.Context, exec repositories.Executor, s models.SarOrgFormatSettings) error
	CreateSarDeclarationExport(ctx context.Context, exec repositories.Executor, e models.SarDeclarationExport) error
	GetSarDeclarationExport(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.SarDeclarationExport, error)
	ListSarDeclarationExports(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) ([]models.SarDeclarationExport, error)
	GetLatestSarDeclarationExportMeta(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) (*models.SarDeclarationExport, error)
	GetSarDeclarationExportsSummary(ctx context.Context, exec repositories.Executor,
		declarationId uuid.UUID) (int, *time.Time, error)
	// UpdateSarDeclarationStatus saves the life cycle columns of d and records
	// t; it never changes the version.
	UpdateSarDeclarationStatus(ctx context.Context, exec repositories.Executor,
		d models.SarDeclaration, t models.SarDeclarationTransition) error
	ListSarDeclarationTransitions(ctx context.Context, exec repositories.Executor,
		declarationId uuid.UUID) ([]models.SarDeclarationTransition, error)
	ListSarDeclarationDocuments(ctx context.Context, exec repositories.Executor,
		declarationId uuid.UUID) ([]models.SarDeclarationDocument, error)
	CountSarDeclarationDocuments(ctx context.Context, exec repositories.Executor,
		declarationId uuid.UUID) (int, error)
	UpsertSarDeclarationDocument(ctx context.Context, exec repositories.Executor,
		doc models.SarDeclarationDocument) error
	DeleteSarDeclarationDocument(ctx context.Context, exec repositories.Executor,
		declarationId, caseFileId uuid.UUID) error
	ListSarConfidenceRatings(ctx context.Context, exec repositories.Executor,
		declarationId uuid.UUID) ([]models.SarConfidenceRating, error)
	UpsertSarConfidenceRating(ctx context.Context, exec repositories.Executor,
		r models.SarConfidenceRating) error
}

// CaseReader loads a case (not filtered by organization: callers must check).
type CaseReader interface {
	GetCaseById(ctx context.Context, exec repositories.Executor, caseId string) (models.Case, error)
}

type InboxReader interface {
	ListInboxes(ctx context.Context, exec repositories.Executor, organizationId uuid.UUID,
		withCaseCount bool) ([]models.Inbox, error)
}

// CaseSecurity is satisfied by security.EnforceSecurityCase.
type CaseSecurity interface {
	ReadOrUpdateCase(c models.CaseMetadata, availableInboxIds []uuid.UUID) error
}

// DataModelSecurity is satisfied by security.EnforceSecurityOrganization.
type DataModelSecurity interface {
	WriteDataModel(organizationId uuid.UUID) error
}

// BlobStore is the subset of repositories.BlobRepository used here.
type BlobStore interface {
	OpenStream(ctx context.Context, bucketUrl, key string, fileName string) (io.WriteCloser, error)
	GetBlob(ctx context.Context, bucketUrl, key string, opts ...repositories.GetBlobOption) (models.Blob, error)
	DeleteFile(ctx context.Context, bucketUrl, key string) error
	// GetBlobAttributes reads size and content type without the file bytes.
	GetBlobAttributes(ctx context.Context, bucketUrl, key string) (blob.Attributes, error)
}

// GenerationMaxAttempts is the number of River attempts of a generation job,
// given to the River job when it is inserted (River fixes MaxAttempts then).
// With River's default backoff it covers a provider outage of about a quarter
// of an hour.
const GenerationMaxAttempts = 5

type Usecase struct {
	executorFactory          executor_factory.ExecutorFactory
	transactionFactory       executor_factory.TransactionFactory
	enforceCaseSecurity      CaseSecurity
	enforceDataModelSecurity DataModelSecurity
	repository               SarDeclarationRepository
	caseEvents               CaseEventWriter
	caseReader               CaseReader
	caseFiles                CaseFileReader
	inboxReader              InboxReader
	blobRepository           BlobStore
	selectionRepo            SarSelectionRepository
	mappingsRepo             SarMappingsRepository
	decisionReader           DecisionReader
	caseEntityLister         CaseEntityLister
	caseEntityObjects        CaseEntityObjectReader
	ingestedReader           IngestedDataReader
	dataModelReader          DataModelReader
	generation               SarGenerationRepository
	enqueuer                 GenerationEnqueuer
	aiAccess                 AiAccessChecker
	// jobTimeout is SAR_GENERATION_TIMEOUT: a running job without update for
	// more than 2 x jobTimeout can be resumed.
	jobTimeout time.Duration
	now        func() time.Time
	// bucketUrl is the case manager bucket (caseManagerBucketUrl).
	bucketUrl string
	// formatGetter resolves a format key; defaults to formats.Get. Tests inject
	// deprecated/retired fake formats through it.
	formatGetter func(core.FormatKey) (core.Format, bool)
	// requireConfidenceRatings gates send-for-review (and future filing) on
	// complete section ratings when enabled.
	requireConfidenceRatings bool
}

// Deps groups the collaborators of Usecase.
type Deps struct {
	ExecutorFactory          executor_factory.ExecutorFactory
	TransactionFactory       executor_factory.TransactionFactory
	EnforceCaseSecurity      CaseSecurity
	EnforceDataModelSecurity DataModelSecurity
	Repository               SarDeclarationRepository
	// CaseEvents records the sar_declaration_* events on the case.
	CaseEvents     CaseEventWriter
	CaseReader     CaseReader
	CaseFiles      CaseFileReader
	InboxReader    InboxReader
	BlobRepository BlobStore
	// BucketUrl is the case manager bucket (caseManagerBucketUrl).
	BucketUrl         string
	SelectionRepo     SarSelectionRepository
	MappingsRepo      SarMappingsRepository
	DecisionReader    DecisionReader
	CaseEntityLister  CaseEntityLister
	CaseEntityObjects CaseEntityObjectReader
	IngestedReader    IngestedDataReader
	DataModelReader   DataModelReader
	// Generation, Enqueuer, AiAccess, JobTimeout serve StartGeneration,
	// GetJob, ResumeJob, StartReview and the questions.
	Generation SarGenerationRepository
	Enqueuer   GenerationEnqueuer
	AiAccess   AiAccessChecker
	// JobTimeout is SAR_GENERATION_TIMEOUT (<=0 -> 30 minutes).
	JobTimeout time.Duration
	// Now is the clock (nil -> time.Now).
	Now func() time.Time
	// RequireConfidenceRatings gates send-for-review on complete analyst
	// confidence ratings when true.
	RequireConfidenceRatings bool
}

func NewUsecase(d Deps) *Usecase {
	if d.JobTimeout <= 0 {
		d.JobTimeout = 30 * time.Minute
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Usecase{
		generation:               d.Generation,
		enqueuer:                 d.Enqueuer,
		aiAccess:                 d.AiAccess,
		jobTimeout:               d.JobTimeout,
		now:                      d.Now,
		executorFactory:          d.ExecutorFactory,
		transactionFactory:       d.TransactionFactory,
		enforceCaseSecurity:      d.EnforceCaseSecurity,
		enforceDataModelSecurity: d.EnforceDataModelSecurity,
		repository:               d.Repository,
		caseEvents:               d.CaseEvents,
		caseReader:               d.CaseReader,
		caseFiles:                d.CaseFiles,
		inboxReader:              d.InboxReader,
		blobRepository:           d.BlobRepository,
		bucketUrl:                d.BucketUrl,
		selectionRepo:            d.SelectionRepo,
		mappingsRepo:             d.MappingsRepo,
		decisionReader:           d.DecisionReader,
		caseEntityLister:         d.CaseEntityLister,
		caseEntityObjects:        d.CaseEntityObjects,
		ingestedReader:           d.IngestedReader,
		dataModelReader:          d.DataModelReader,
		formatGetter:             formats.Get,
		requireConfidenceRatings: d.RequireConfidenceRatings,
	}
}

// credsOrg returns the organization of the credentials in ctx.
func credsOrg(ctx context.Context) (uuid.UUID, error) {
	creds, ok := utils.CredentialsFromCtx(ctx)
	if !ok || creds.OrganizationId == uuid.Nil {
		return uuid.Nil, models.NewSarError(models.ForbiddenError, models.SarCodeForbidden, "no organization in the caller's credentials")
	}
	return creds.OrganizationId, nil
}

func actorId(ctx context.Context) *uuid.UUID {
	creds, ok := utils.CredentialsFromCtx(ctx)
	if !ok || creds.ActorIdentity.UserId == "" {
		return nil
	}
	id, err := uuid.Parse(string(creds.ActorIdentity.UserId))
	if err != nil {
		return nil
	}
	return &id
}

// checkCaseAccess loads the case, checks it belongs to orgId and that the
// caller can read or update it.
func (uc *Usecase) checkCaseAccess(ctx context.Context, exec repositories.Executor, orgId, caseId uuid.UUID) error {
	c, err := uc.caseReader.GetCaseById(ctx, exec, caseId.String())
	if err != nil {
		return err
	}
	if c.OrganizationId != orgId {
		return models.NewSarError(models.ForbiddenError, models.SarCodeForbidden, "this case does not belong to your organization")
	}
	inboxes, err := uc.inboxReader.ListInboxes(ctx, exec, c.OrganizationId, false)
	if err != nil {
		return errors.Wrap(err, "failed to list available inboxes")
	}
	ids := make([]uuid.UUID, len(inboxes))
	for i, inbox := range inboxes {
		ids[i] = inbox.Id
	}
	return uc.enforceCaseSecurity.ReadOrUpdateCase(c.GetMetadata(), ids)
}

// checkDeclarationAccess verifies a loaded declaration: same organization,
// then access to its case.
func (uc *Usecase) checkDeclarationAccess(ctx context.Context, exec repositories.Executor, d models.SarDeclaration) error {
	orgId, err := credsOrg(ctx)
	if err != nil {
		return err
	}
	if d.OrganizationId != orgId {
		return models.NewSarError(models.ForbiddenError, models.SarCodeForbidden, "this declaration does not belong to your organization")
	}
	return uc.checkCaseAccess(ctx, exec, orgId, d.CaseId)
}

// loadDeclaration loads and authorizes a declaration.
func (uc *Usecase) loadDeclaration(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.SarDeclaration, error) {
	d, err := uc.repository.GetSarDeclaration(ctx, exec, id)
	if err != nil {
		return models.SarDeclaration{}, err
	}
	if err := uc.checkDeclarationAccess(ctx, exec, d); err != nil {
		return models.SarDeclaration{}, err
	}
	return d, nil
}

func (uc *Usecase) formatOf(d models.SarDeclaration) (core.Format, error) {
	key, err := core.ParseFormatKey(d.FormatKey)
	if err != nil {
		return nil, errors.Wrap(err, "stored format key")
	}
	format, ok := uc.formatGetter(key)
	if !ok {
		return nil, errors.Newf("format %s not found", d.FormatKey)
	}
	return format, nil
}

func decodeDocument(raw []byte) (*core.Document, error) {
	doc := core.NewDocument()
	if len(raw) == 0 {
		return doc, nil
	}
	if err := json.Unmarshal(raw, doc); err != nil {
		return nil, errors.Wrap(err, "cannot decode declaration document")
	}
	return doc, nil
}

func (uc *Usecase) buildState(ctx context.Context, exec repositories.Executor, d models.SarDeclaration) (core.DeclarationState, error) {
	format, err := uc.formatOf(d)
	if err != nil {
		return core.DeclarationState{}, err
	}
	doc, err := decodeDocument(d.Document)
	if err != nil {
		return core.DeclarationState{}, err
	}
	issues := format.Validate(doc)
	count, last, err := uc.repository.GetSarDeclarationExportsSummary(ctx, exec, d.Id)
	if err != nil {
		return core.DeclarationState{}, err
	}
	open, err := uc.generation.ListSarQuestions(ctx, exec, d.Id, models.SarQuestionStatusOpen)
	if err != nil {
		return core.DeclarationState{}, err
	}
	jobs, err := uc.generation.ListSarGenerationJobs(ctx, exec, d.Id)
	if err != nil {
		return core.DeclarationState{}, err
	}
	// One clock reading: active_job_id and generation.status agree on a job
	// crossing the stale threshold.
	now := uc.now()
	var activeJobId *uuid.UUID
	for _, j := range jobs {
		// A stale active job reads failed (see lastGeneration): not active.
		if isActiveJob(j.Status) && !uc.isStaleAt(j, now) {
			id := j.Id
			activeJobId = &id
			break
		}
	}
	frozen, err := uc.selectionFrozen(ctx, exec, jobs)
	if err != nil {
		return core.DeclarationState{}, err
	}
	todo, err := withShortAnalysis(buildTodo(format.Spec(), confirmComputedOf(format), issues, doc, open), format.Spec(), d.Analysis)
	if err != nil {
		return core.DeclarationState{}, err
	}
	ratings, err := uc.repository.ListSarConfidenceRatings(ctx, exec, d.Id)
	if err != nil {
		return core.DeclarationState{}, err
	}
	linkedDocsCount, err := uc.repository.CountSarDeclarationDocuments(ctx, exec, d.Id)
	if err != nil {
		return core.DeclarationState{}, err
	}
	actions := allowedActions(d.Status)
	if d.Status == models.SarStatusFiled {
		hasCurrent, err := uc.caseHasCurrentSar(ctx, exec, d.CaseId)
		if err != nil {
			return core.DeclarationState{}, err
		}
		if !hasCurrent {
			actions = append(actions, models.SarActionDraftComplement)
		}
	}
	return core.DeclarationState{
		Declaration:          d,
		Format:               format,
		Doc:                  doc,
		Issues:               issues,
		Todo:                 withComputedNotes(todo, format, doc),
		ExportsCount:         count,
		LastExportAt:         last,
		ActiveJobId:          activeJobId,
		SelectionFrozen:      frozen,
		Generation:           uc.lastGeneration(jobs, now),
		AllowedActions:       actions,
		StructuredContext:    core.BuildStructuredContextView(d, doc, format.Spec()),
		ConfidenceRatings:    ratings,
		RatingSections:       core.RatingSections(format.Spec()),
		LinkedDocumentsCount: linkedDocsCount,
	}, nil
}

// caseHasCurrentSar tells whether the case holds a Pending or In review SAR.
func (uc *Usecase) caseHasCurrentSar(ctx context.Context, exec repositories.Executor, caseId uuid.UUID) (bool, error) {
	siblings, err := uc.repository.ListSarDeclarationsByCase(ctx, exec, caseId)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(siblings, func(s models.SarDeclaration) bool { return s.Status.IsCurrent() }), nil
}

// CreateDeclaration checks case access, the format (unknown -> BadParameterError;
// status other than active -> BadParameterError, sar_format_not_active), creates the empty document, applies Spec.Defaults (OriginComputed; the marker `{case_id}`
// is replaced by the case id), then the org settings (OriginOrgSetting).
func (uc *Usecase) CreateDeclaration(ctx context.Context, caseId uuid.UUID, formatKey string) (core.DeclarationState, error) {
	return uc.CreateDeclarationWithComplement(ctx, caseId, formatKey, nil)
}

// CreateDeclarationWithComplement creates a new Pending declaration, optionally
// pre-filled as a complement of an existing Filed SAR on the same case.
func (uc *Usecase) CreateDeclarationWithComplement(
	ctx context.Context, caseId uuid.UUID, formatKey string, complementOf *uuid.UUID,
) (core.DeclarationState, error) {
	orgId, err := credsOrg(ctx)
	if err != nil {
		return core.DeclarationState{}, err
	}
	exec := uc.executorFactory.NewExecutor()
	if err := uc.checkCaseAccess(ctx, exec, orgId, caseId); err != nil {
		return core.DeclarationState{}, err
	}
	key, err := core.ParseFormatKey(formatKey)
	if err != nil {
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeUnknownFormat, err.Error())
	}
	format, ok := uc.formatGetter(key)
	if !ok {
		return core.DeclarationState{}, models.NewSarErrorf(models.BadParameterError, models.SarCodeUnknownFormat, "unknown format: %s", formatKey)
	}
	if format.Status() != core.VersionActive {
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeFormatNotActive,
			"this format version no longer accepts new declarations")
	}
	spec := format.Spec()

	doc := core.NewDocument()
	paths := make([]string, 0, len(spec.Defaults))
	for p := range spec.Defaults {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	defaults := make([]core.Fill, 0, len(paths))
	for _, p := range paths {
		defaults = append(defaults, core.Fill{
			Path:   core.Path(p),
			Value:  strings.ReplaceAll(spec.Defaults[p], "{case_id}", caseId.String()),
			Origin: core.OriginComputed,
		})
	}
	logger := utils.LoggerFromContext(ctx)
	for _, r := range core.ApplyFills(spec, doc, defaults, core.ApplyOptions{Overwrite: core.OverwriteAll}).Rejected {
		logger.WarnContext(ctx, "sar declaration: format default rejected",
			"path", string(r.Fill.Path), "code", r.Issue.Code)
	}

	settings, err := uc.repository.GetSarOrgFormatSettings(ctx, exec, orgId, key.Family)
	if err != nil {
		return core.DeclarationState{}, err
	}
	if settings != nil {
		spaths := make([]string, 0, len(settings.Values))
		for p := range settings.Values {
			spaths = append(spaths, p)
		}
		slices.Sort(spaths)
		fills := make([]core.Fill, 0, len(spaths))
		for _, p := range spaths {
			fills = append(fills, core.Fill{Path: core.Path(p), Value: settings.Values[p], Origin: core.OriginOrgSetting})
		}
		// Stale or invalid stored settings are skipped (reported by GetOrgSettings).
		for _, r := range core.ApplyFills(spec, doc, fills, core.ApplyOptions{Overwrite: core.OverwriteAll}).Rejected {
			logger.WarnContext(ctx, "sar declaration: org setting rejected",
				"path", string(r.Fill.Path), "code", r.Issue.Code)
		}
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		return core.DeclarationState{}, errors.Wrap(err, "cannot encode declaration document")
	}
	d := models.SarDeclaration{
		Id:             pure_utils.NewId(),
		OrganizationId: orgId,
		CaseId:         caseId,
		FormatKey:      key.String(),
		Document:       raw,
		Version:        1,
		CreatedBy:      actorId(ctx),
		Status:         models.SarStatusPending,
	}
	// Create and read back in one transaction: a failed read-back rolls the
	// creation back, so a retry of the caller never makes a second declaration.
	var state core.DeclarationState
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		decl := d
		var source *models.SarDeclaration
		if complementOf != nil {
			src, err := uc.repository.GetSarDeclaration(ctx, tx, *complementOf)
			if err != nil {
				return err
			}
			if src.OrganizationId != orgId {
				return models.NewSarError(models.ForbiddenError, models.SarCodeForbidden, "this declaration does not belong to your organization")
			}
			if src.CaseId != caseId {
				return models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "the source SAR does not belong to this case")
			}
			if src.Status != models.SarStatusFiled {
				return models.NewSarErrorf(models.ConflictError, models.SarCodeTransitionNotAllowed,
					"only a filed SAR can be complemented (current status: %s)", statusLabel(src.Status))
			}
			source = &src
		}

		// One current SAR per case (backed by a unique index for concurrent
		// creations): a new one waits until the current one is filed or cancelled.
		hasCurrent, err := uc.caseHasCurrentSar(ctx, tx, caseId)
		if err != nil {
			return err
		}
		if hasCurrent {
			return models.ErrSarCurrentExists
		}

		if source != nil {
			srcId := source.Id
			decl.ComplementOf = &srcId
			decl.Analysis = source.Analysis
			decl.ExtraInfo = source.ExtraInfo

			srcDoc, err := decodeDocument(source.Document)
			if err != nil {
				return err
			}
			var srcSpec *core.Spec
			if srcFormat, fmtErr := uc.formatOf(*source); fmtErr == nil {
				srcSpec = srcFormat.Spec()
			}
			effectiveSC := core.EffectiveStructuredContext(*source, srcDoc, srcSpec)
			if source.StructuredContext != nil || strings.TrimSpace(effectiveSC.Analysis.Text) != "" ||
				strings.TrimSpace(effectiveSC.Actions.Text) != "" {
				scCopy := effectiveSC
				decl.StructuredContext = &scCopy
			}

			if source.FormatKey == key.String() && len(source.Document) > 0 {
				decl.Document = append([]byte(nil), source.Document...)
			} else if decl.StructuredContext != nil {
				// Complementing onto a different format version starts from fresh
				// defaults/org settings; compose the copied StructuredContext into
				// the new format's analyst leaf so document and UI stay in sync.
				newDoc, err := decodeDocument(decl.Document)
				if err != nil {
					return err
				}
				composed := core.ComposeStructuredContext(decl.StructuredContext.Analysis.Text, decl.StructuredContext.Actions.Text)
				if composed != "" {
					if err := applyComposedContextToDocument(spec, newDoc, *decl.StructuredContext, composed); err != nil {
						return err
					}
					updatedRaw, err := json.Marshal(newDoc)
					if err != nil {
						return errors.Wrap(err, "cannot encode declaration document")
					}
					decl.Document = updatedRaw
				}
			}

			// Snapshot the receipt reference from the source SAR's file transition
			// note (until the filing switch adds a dedicated receipt_reference column).
			ts, err := uc.repository.ListSarDeclarationTransitions(ctx, tx, source.Id)
			if err != nil {
				return err
			}
			for i := len(ts) - 1; i >= 0; i-- {
				if ts[i].Action == models.SarActionFile && strings.TrimSpace(ts[i].Note) != "" {
					ref := strings.TrimSpace(ts[i].Note)
					decl.ComplementOfReceiptReference = &ref
					break
				}
			}
		}

		if err := uc.repository.CreateSarDeclaration(ctx, tx, decl); err != nil {
			return err
		}
		if source != nil {
			if uc.selectionRepo != nil {
				srcSelection, err := uc.selectionRepo.ListSarSelection(ctx, tx, source.Id)
				if err != nil {
					return err
				}
				if len(srcSelection) > 0 {
					copied := make([]models.SarSelectedObject, 0, len(srcSelection))
					for _, obj := range srcSelection {
						obj.Id = pure_utils.NewId()
						obj.DeclarationId = decl.Id
						copied = append(copied, obj)
					}
					if err := uc.selectionRepo.AddSarSelection(ctx, tx, copied); err != nil {
						return err
					}
				}
				srcExclusions, err := uc.selectionRepo.ListSarSelectionExclusions(ctx, tx, source.Id)
				if err != nil {
					return err
				}
				if len(srcExclusions) > 0 {
					if err := uc.selectionRepo.AddSarSelectionExclusions(ctx, tx, decl.Id, srcExclusions); err != nil {
						return err
					}
				}
			}
			srcDocs, err := uc.repository.ListSarDeclarationDocuments(ctx, tx, source.Id)
			if err != nil {
				return err
			}
			for _, docRow := range srcDocs {
				docRow.DeclarationId = decl.Id
				if err := uc.repository.UpsertSarDeclarationDocument(ctx, tx, docRow); err != nil {
					return err
				}
			}
		}
		if err := uc.recordCaseEvent(ctx, tx, decl, models.SarDeclarationCreated, decl.FormatKey); err != nil {
			return err
		}
		created, err := uc.repository.GetSarDeclaration(ctx, tx, decl.Id)
		if err != nil {
			return err
		}
		state, err = uc.buildState(ctx, tx, created)
		return err
	})
	if err != nil {
		return core.DeclarationState{}, err
	}
	return state, nil
}

func (uc *Usecase) GetDeclaration(ctx context.Context, id uuid.UUID) (core.DeclarationState, error) {
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, id)
	if err != nil {
		return core.DeclarationState{}, err
	}
	return uc.buildState(ctx, exec, d)
}

func (uc *Usecase) ListDeclarations(ctx context.Context, caseId uuid.UUID) ([]models.SarDeclaration, error) {
	orgId, err := credsOrg(ctx)
	if err != nil {
		return nil, err
	}
	exec := uc.executorFactory.NewExecutor()
	if err := uc.checkCaseAccess(ctx, exec, orgId, caseId); err != nil {
		return nil, err
	}
	list, err := uc.repository.ListSarDeclarationsByCase(ctx, exec, caseId)
	if err != nil {
		return nil, err
	}
	out := make([]models.SarDeclaration, 0, len(list))
	for _, d := range list {
		if d.OrganizationId == orgId {
			out = append(out, d)
		}
	}
	return out, nil
}

// declarationEdit is what an edit may change on one declaration row: the
// document (its values) and the analysis and extra info columns. Format is
// read only. AfterSave, when the edit sets it, runs in the same transaction
// once the row is saved, or left as is when nothing changed (closing the
// questions a value answers, for example).
type declarationEdit struct {
	Format            core.Format
	Doc               *core.Document
	Analysis          string
	ExtraInfo         string
	StructuredContext *models.SarStructuredContext
	// NarrativeDraft and NarrativeDraftedAt are the stored draft of the Case
	// Agent (read-only here).
	NarrativeDraft     string
	NarrativeDraftedAt *time.Time
	AfterSave          func(tx repositories.Transaction) error
}

// effectiveContext is the structured context of the declaration as edited so
// far (core.EffectiveStructuredContext).
func (e *declarationEdit) effectiveContext() models.SarStructuredContext {
	return core.EffectiveStructuredContext(models.SarDeclaration{
		Analysis:           e.Analysis,
		NarrativeDraft:     e.NarrativeDraft,
		NarrativeDraftedAt: e.NarrativeDraftedAt,
		StructuredContext:  e.StructuredContext,
	}, e.Doc, e.Format.Spec())
}

// editDeclaration loads the declaration, checks access, locks the row, refuses
// the edit of a SAR that is not Pending (sar_locked), refuses it while a
// generation job is active (ErrGenerationInProgress, checked
// under the row lock) and checks the version (a stale one returns
// models.ErrSarVersionConflict), then lets fn change the document and/or the
// texts. fn returns an error to abort: nothing is written. A change is saved
// with version+1; an edit that changes nothing writes nothing and keeps the
// version. AfterSave runs in both cases, then the questions of the format are
// brought in line with the document (refreshFormatQuestions).
func (uc *Usecase) editDeclaration(ctx context.Context, id uuid.UUID, version int,
	fn func(e *declarationEdit) error,
) (core.DeclarationState, error) {
	exec := uc.executorFactory.NewExecutor()
	// Fail early (404 / 403) before taking the row lock.
	if _, err := uc.loadDeclaration(ctx, exec, id); err != nil {
		return core.DeclarationState{}, err
	}
	var state core.DeclarationState
	err := uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		d, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, d); err != nil {
			return err
		}
		if err := requirePending(d); err != nil {
			return err
		}
		if err := uc.requireNoActiveJob(ctx, tx, id); err != nil {
			return err
		}
		if d.Version != version {
			return models.ErrSarVersionConflict
		}
		format, err := uc.formatOf(d)
		if err != nil {
			return err
		}
		doc, err := decodeDocument(d.Document)
		if err != nil {
			return err
		}
		before, err := json.Marshal(doc)
		if err != nil {
			return errors.Wrap(err, "cannot encode declaration document")
		}
		raised := documentQuestions(format, doc)
		var beforeSC []byte
		if d.StructuredContext != nil {
			beforeSC, err = json.Marshal(d.StructuredContext)
			if err != nil {
				return errors.Wrap(err, "cannot encode structured context")
			}
		}
		var scCopy *models.SarStructuredContext
		if d.StructuredContext != nil {
			c := *d.StructuredContext
			scCopy = &c
		}
		e := declarationEdit{
			Format: format, Doc: doc, Analysis: d.Analysis, ExtraInfo: d.ExtraInfo,
			StructuredContext: scCopy, NarrativeDraft: d.NarrativeDraft,
			NarrativeDraftedAt: d.NarrativeDraftedAt,
		}
		if err := fn(&e); err != nil {
			return err
		}
		raw, err := json.Marshal(e.Doc)
		if err != nil {
			return errors.Wrap(err, "cannot encode declaration document")
		}
		var afterSC []byte
		if e.StructuredContext != nil {
			afterSC, err = json.Marshal(e.StructuredContext)
			if err != nil {
				return errors.Wrap(err, "cannot encode structured context")
			}
		}
		scChanged := !bytes.Equal(afterSC, beforeSC)
		if !bytes.Equal(raw, before) || e.Analysis != d.Analysis || e.ExtraInfo != d.ExtraInfo || scChanged {
			// Something changed (otherwise no write and no version bump: a bump
			// would make a colleague's next write fail with a version conflict).
			var newVersion int
			if scChanged {
				newVersion, err = uc.repository.UpdateSarDeclarationStructuredContext(
					ctx, tx, id, version, raw, e.Analysis, e.ExtraInfo, e.StructuredContext)
			} else {
				newVersion, err = uc.repository.UpdateSarDeclarationDocument(ctx, tx, id, version, raw, e.Analysis, e.ExtraInfo)
			}
			if err != nil {
				return err
			}
			d.Document, d.Analysis, d.ExtraInfo, d.StructuredContext, d.Version = raw, e.Analysis, e.ExtraInfo, e.StructuredContext, newVersion
		}
		if e.AfterSave != nil {
			if err := e.AfterSave(tx); err != nil {
				return err
			}
		}
		if err := uc.refreshFormatQuestions(ctx, tx, format, e.Doc, id, raised, documentQuestions(format, e.Doc)); err != nil {
			return err
		}
		// Read back in the transaction: once committed, the call succeeds.
		state, err = uc.buildState(ctx, tx, d)
		return err
	})
	if err != nil {
		return core.DeclarationState{}, err
	}
	return state, nil
}

// IssuesError is a BadParameterError that carries the structured issues of a
// refused write and the stable code of the refusal, so the API can return them
// as error_code and details.issues. Its message is the clean English text the
// analyst reads (no code, no sentinel suffix).
type IssuesError struct {
	code   models.SarErrorCode
	issues []core.Issue
	// prefix, when set, introduces the message (e.g. why the operation is refused).
	prefix string
	// message, when set, is the whole message (the issues are then only in
	// details.issues, with their technical paths).
	message string
}

func (e *IssuesError) Error() string {
	if e.message != "" {
		return e.message
	}
	if e.prefix != "" {
		return e.prefix + ": " + e.issuesText()
	}
	return e.issuesText()
}

func (e *IssuesError) issuesText() string {
	msgs := make([]string, 0, len(e.issues))
	for _, i := range e.issues {
		msgs = append(msgs, string(i.Path)+": "+i.Message)
	}
	return strings.Join(msgs, "; ")
}

func (e *IssuesError) Unwrap() error { return models.BadParameterError }

// SarIssues returns the issues of the refused write.
func (e *IssuesError) SarIssues() []core.Issue { return e.issues }

// SarCode returns the stable code of the refusal.
func (e *IssuesError) SarCode() models.SarErrorCode { return e.code }

// NewIssuesError builds the refusal, with the given code, of a write rejected
// with issues.
func NewIssuesError(code models.SarErrorCode, issues []core.Issue) *IssuesError {
	return &IssuesError{code: code, issues: issues}
}

// NewIssuesErrorWithMessage is NewIssuesError with an English sentence introducing
// the issues in the message.
func NewIssuesErrorWithMessage(code models.SarErrorCode, prefix string, issues []core.Issue) *IssuesError {
	return &IssuesError{code: code, issues: issues, prefix: prefix}
}

// issuesToError is the refusal of a write to a field of the document.
func issuesToError(issues []core.Issue) error {
	return NewIssuesError(models.SarCodeInvalidField, issues)
}

// UpdateFields applies fills with OriginManual and OverwriteAll, all-or-nothing.
// Computed fields inside a repeatable item are rejected (computed_line).
func (uc *Usecase) UpdateFields(ctx context.Context, id uuid.UUID, version int, fills []core.Fill) (core.DeclarationState, error) {
	filled := make([]core.Path, 0, len(fills))
	for _, f := range fills {
		filled = append(filled, f.Path)
	}
	var resolved map[core.Path]core.Path
	st, err := uc.editDeclaration(ctx, id, version, func(e *declarationEdit) error {
		e.AfterSave = func(tx repositories.Transaction) error {
			return uc.resolveAnsweredQuestions(ctx, tx, id, e.Format.Spec(), e.Doc, filled)
		}
		var err error
		resolved, err = uc.applyManualFills(ctx, e.Format, e.Doc, fills)
		return err
	})
	if err != nil {
		return core.DeclarationState{}, err
	}
	st.Resolved = resolved
	return st, nil
}

// applyManualFills is the write path of a manual edit, shared by the PATCH of
// fields and the free answer to a question: the fills keep only a path and a
// value, take OriginManual, and overwrite any stored value. Analyst-text
// fields and computed lines of a list item are refused. All-or-nothing:
// any issue returns an IssuesError and the document is to be discarded. The
// computed values are recomputed on success. It returns the provisional keys
// resolved to real item paths.
func (uc *Usecase) applyManualFills(ctx context.Context, format core.Format, doc *core.Document, fills []core.Fill) (map[core.Path]core.Path, error) {
	spec := format.Spec()
	var issues []core.Issue
	prepared := make([]core.Fill, 0, len(fills))
	for _, in := range fills {
		// A manual edit carries only a path and a value: caller-supplied
		// metadata (reviewed, confidence, sources, task) is dropped.
		f := core.Fill{Path: in.Path, Value: in.Value, Origin: core.OriginManual}
		n := spec.NodeAt(f.Path.Template())
		if n != nil && n.EffectiveNature() == core.NatureAnalyst {
			issues = append(issues, core.Issue{
				Path: f.Path, Code: "analyst_field", Severity: core.SeverityBlocking,
				Message: "analysis field: use the analysis update",
			})
			continue
		}
		if n != nil && n.EffectiveNature() == core.NatureComputed &&
			strings.Contains(f.Path.Template(), "[]") {
			issues = append(issues, core.Issue{
				Path: f.Path, Code: "computed_line", Severity: core.SeverityBlocking,
				Message: "computed field: edit the corresponding transaction",
			})
			continue
		}
		prepared = append(prepared, f)
	}
	res := core.ApplyFills(spec, doc, prepared, core.ApplyOptions{Overwrite: core.OverwriteAll})
	for _, r := range res.Rejected {
		issues = append(issues, r.Issue)
	}
	if len(issues) > 0 {
		return nil, issuesToError(issues)
	}
	// Computed values follow the edit, in the same write.
	uc.recompute(ctx, format, doc)
	return res.Resolved, nil
}

func (uc *Usecase) AddItem(ctx context.Context, id uuid.UUID, version int, container core.Path) (core.Path, core.DeclarationState, error) {
	var item core.Path
	st, err := uc.editDeclaration(ctx, id, version, func(e *declarationEdit) error {
		n := e.Format.Spec().NodeAt(container.Template() + "[]")
		if n == nil || !n.IsRepeatable() {
			return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "%s is not a list", container)
		}
		if n.OnlyComputed() {
			return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
				"%s is computed: items cannot be added by hand", container)
		}
		for _, anc := range keyedAncestors(container) {
			if !e.Doc.HasItem(anc) {
				return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "parent item %s does not exist", anc)
			}
		}
		if n.Max > 0 && core.CountItems(e.Doc, n, container) >= n.Max {
			return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "maximum number of items reached for %s", container)
		}
		prefix := n.Name
		if prefix == "" {
			prefix = "item"
		}
		item = e.Doc.AddItem(container, prefix)
		uc.recompute(ctx, e.Format, e.Doc)
		return nil
	})
	if err != nil {
		return "", core.DeclarationState{}, err
	}
	return item, st, nil
}

// RemoveItem removes a list item by hand. What refers to the item is rewritten
// like for a removal option (removeItemRewritingReferences).
func (uc *Usecase) RemoveItem(ctx context.Context, id uuid.UUID, version int, item core.Path) (core.DeclarationState, error) {
	return uc.editDeclaration(ctx, id, version, func(e *declarationEdit) error {
		e.AfterSave = func(tx repositories.Transaction) error {
			// An item removed by hand leaves nothing to answer about it.
			return uc.dismissQuestionsOfItem(ctx, tx, e.Format, id, item)
		}
		if !strings.HasSuffix(string(item), "]") {
			return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "%s is not a list item", item)
		}
		n := e.Format.Spec().NodeAt(item.Template())
		if n == nil || !n.IsRepeatable() {
			return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "%s is not a list item", item)
		}
		if n.OnlyComputed() {
			return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
				"%s is computed: items cannot be removed by hand", item)
		}
		if !e.Doc.HasItem(item) {
			return models.NewSarErrorf(models.NotFoundError, models.SarCodeNotFound, "item %s does not exist", item)
		}
		return uc.removeItemRewritingReferences(ctx, e.Format, e.Doc, item)
	})
}

func (uc *Usecase) MarkReviewed(ctx context.Context, id uuid.UUID, version int, paths []core.Path) (core.DeclarationState, error) {
	return uc.editDeclaration(ctx, id, version, func(e *declarationEdit) error {
		if issues := core.MarkReviewed(e.Format.Spec(), e.Doc, paths); len(issues) > 0 {
			return issuesToError(issues)
		}
		if e.StructuredContext != nil {
			if leaf, err := e.Format.Spec().AnalystLeaf(); err == nil && leaf != "" && slices.Contains(paths, leaf) {
				sc := e.effectiveContext()
				now := uc.now().UTC().Truncate(time.Microsecond)
				if strings.TrimSpace(sc.Analysis.Text) != "" && !sc.Analysis.Reviewed {
					sc.Analysis.Reviewed = true
					sc.Analysis.UpdatedAt = &now
				}
				if strings.TrimSpace(sc.Actions.Text) != "" && !sc.Actions.Reviewed {
					sc.Actions.Reviewed = true
					sc.Actions.UpdatedAt = &now
				}
				e.StructuredContext = &sc
			}
		}
		return nil
	})
}

// UpdateAnalysis stores the analyst's analysis and extra info and writes the
// `analyse` field (OriginManual, OverwriteAll). An empty analysis leaves the
// drafted narrative, if any, in the field.
func (uc *Usecase) UpdateAnalysis(ctx context.Context, id uuid.UUID, version int,
	analysis, extraInfo string,
) (core.DeclarationState, error) {
	return uc.editDeclaration(ctx, id, version, func(e *declarationEdit) error {
		previous := e.Analysis
		e.Analysis, e.ExtraInfo = analysis, extraInfo

		// When StructuredContext already exists, keep Analysis synced (only when
		// analysis actually changed so extra_info-only saves don't touch it) and
		// always recompose effective Analysis + Actions into the format's analyst leaf.
		if e.StructuredContext != nil {
			if analysis != previous {
				now := uc.now().UTC().Truncate(time.Microsecond)
				if strings.TrimSpace(analysis) == "" && e.NarrativeDraft != "" {
					e.StructuredContext.Analysis.Text = e.NarrativeDraft
					e.StructuredContext.Analysis.Origin = string(core.OriginLLM)
					e.StructuredContext.Analysis.Reviewed = false
					e.StructuredContext.Analysis.UpdatedAt = e.NarrativeDraftedAt
				} else if e.StructuredContext.Analysis.Text != analysis ||
					e.StructuredContext.Analysis.Origin != string(core.OriginManual) ||
					!e.StructuredContext.Analysis.Reviewed {
					e.StructuredContext.Analysis.Text = analysis
					e.StructuredContext.Analysis.Origin = string(core.OriginManual)
					e.StructuredContext.Analysis.Reviewed = true
					e.StructuredContext.Analysis.UpdatedAt = &now
				}
			}
			effectiveSC := e.effectiveContext()
			composed := core.ComposeStructuredContext(effectiveSC.Analysis.Text, effectiveSC.Actions.Text)
			return applyComposedContextToDocument(e.Format.Spec(), e.Doc, effectiveSC, composed)
		}

		path, err := e.Format.Spec().AnalystLeaf()
		if err != nil {
			return err
		}
		if path == "" {
			return nil // the format has no analyst field: texts only
		}
		// Without an analysis the field holds the drafted narrative: saving the
		// extra info must not wipe it, and clearing the analysis gives it back.
		if strings.TrimSpace(analysis) == "" && e.NarrativeDraft != "" {
			if strings.TrimSpace(previous) != "" || e.Doc.Values[path].Value == "" {
				e.Doc.Values[path] = core.Value{Value: e.NarrativeDraft, Origin: core.OriginLLM}
			}
			return nil
		}
		// An empty analysis clears the field (overwrite with an empty value).
		res := core.ApplyFills(e.Format.Spec(), e.Doc, []core.Fill{{
			Path: path, Value: analysis, Origin: core.OriginManual,
		}}, core.ApplyOptions{Overwrite: core.OverwriteAll})
		var issues []core.Issue
		for _, r := range res.Rejected {
			issues = append(issues, r.Issue)
		}
		if len(issues) > 0 {
			return issuesToError(issues)
		}
		return nil
	})
}

// keyedAncestors lists every keyed item prefix of a path, outermost first:
// `a[x].b[y].c` -> `a[x]`, `a[x].b[y]`.
func keyedAncestors(p core.Path) []core.Path {
	str := string(p)
	var out []core.Path
	for i, r := range str {
		if r == ']' {
			out = append(out, core.Path(str[:i+1]))
		}
	}
	// The path itself is not its own ancestor.
	if len(out) > 0 && string(out[len(out)-1]) == str {
		out = out[:len(out)-1]
	}
	return out
}

// ListExports returns the exports of a declaration, newest first. The stored
// document copy is included (no lighter query exists).
func (uc *Usecase) ListExports(ctx context.Context, declarationId uuid.UUID) ([]models.SarDeclarationExport, error) {
	exec := uc.executorFactory.NewExecutor()
	if _, err := uc.loadDeclaration(ctx, exec, declarationId); err != nil {
		return nil, err
	}
	return uc.repository.ListSarDeclarationExports(ctx, exec, declarationId)
}

// GetSelection returns the frozen selection of a declaration.
func (uc *Usecase) GetSelection(ctx context.Context, declarationId uuid.UUID) ([]models.SarSelectedObject, error) {
	exec := uc.executorFactory.NewExecutor()
	if _, err := uc.loadDeclaration(ctx, exec, declarationId); err != nil {
		return nil, err
	}
	return uc.selectionRepo.ListSarSelection(ctx, exec, declarationId)
}

// recompute derives the computed values after a manual edit (same write) and
// logs the computed fills that could not be applied (the edit itself is kept).
func (uc *Usecase) recompute(ctx context.Context, format core.Format, doc *core.Document) {
	res, _ := core.ComputeInto(format, doc)
	if len(res.Rejected) > 0 || len(res.Conflicts) > 0 {
		first := ""
		if len(res.Rejected) > 0 {
			first = string(res.Rejected[0].Fill.Path) + ": " + res.Rejected[0].Issue.Message
		}
		utils.LoggerFromContext(ctx).WarnContext(ctx, "sar declaration: computed fills not applied",
			"rejected", len(res.Rejected), "conflicts", len(res.Conflicts), "first_rejected", first)
	}
}

// lastGeneration returns the state of the most recent generate job (jobs are
// newest first), nil when there is none.
func (uc *Usecase) lastGeneration(jobs []models.SarGenerationJob, now time.Time) *core.GenerationState {
	for _, j := range jobs {
		if j.Kind != models.SarJobKindGenerate {
			continue
		}
		g := &core.GenerationState{Status: j.Status, JobId: j.Id, Error: j.Error}
		if uc.isStaleAt(j, now) {
			g.Status = models.SarJobStatusFailed
			if g.Error == "" {
				g.Error = "the generation stopped responding"
			}
		}
		return g
	}
	return nil
}
