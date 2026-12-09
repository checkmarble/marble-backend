package sargen

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// Question is the usecase view of a models.SarQuestion: Options decoded from
// the stored JSON ([]core.QuestionOption; empty for a review finding).
type Question struct {
	Id            uuid.UUID
	DeclarationId uuid.UUID
	TaskId        *uuid.UUID
	Kind          models.SarQuestionKind
	// Severity grades the question or the finding; empty when not graded.
	Severity  models.SarQuestionSeverity
	Paths     []core.Path
	Text      string
	Options   []core.QuestionOption
	Status    models.SarQuestionStatus
	CreatedAt time.Time
	ClosedAt  *time.Time
	// ClosedBy is the analyst who closed it; nil while open or when the
	// system closed it (selection changed, review findings replaced).
	ClosedBy *uuid.UUID
}

// ListQuestions returns every question and review finding of a declaration
// (open, resolved and dismissed), oldest first. Access through the declaration.
func (uc *Usecase) ListQuestions(ctx context.Context, declarationId uuid.UUID) ([]Question, error) {
	exec := uc.executorFactory.NewExecutor()
	if _, err := uc.loadDeclaration(ctx, exec, declarationId); err != nil {
		return nil, err
	}
	rows, err := uc.generation.ListSarQuestions(ctx, exec, declarationId, "")
	if err != nil {
		return nil, err
	}
	out := make([]Question, 0, len(rows))
	for _, r := range rows {
		q, err := questionFromModel(r)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, nil
}

// DismissQuestion closes a question or review finding as dismissed (ignored,
// or handled for a finding). The question is loaded by id, then its
// declaration is authorized (organization + case access). 409 if not open,
// ErrGenerationInProgress while a job is active, like every other write.
func (uc *Usecase) DismissQuestion(ctx context.Context, questionId uuid.UUID) error {
	exec := uc.executorFactory.NewExecutor()
	q, err := uc.generation.GetSarQuestion(ctx, exec, questionId)
	if err != nil {
		return err
	}
	if _, err := uc.loadDeclaration(ctx, exec, q.DeclarationId); err != nil {
		return err
	}
	return uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		if _, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, q.DeclarationId); err != nil {
			return err
		}
		if err := uc.requireNoActiveJob(ctx, tx, q.DeclarationId); err != nil {
			return err
		}
		cur, err := uc.generation.GetSarQuestion(ctx, tx, questionId)
		if err != nil {
			return err
		}
		if cur.Status != models.SarQuestionStatusOpen {
			return models.NewSarError(models.ConflictError, models.SarCodeQuestionClosed, "this question is already closed")
		}
		return uc.generation.CloseSarQuestions(ctx, tx, []uuid.UUID{questionId}, models.SarQuestionStatusDismissed, actorId(ctx))
	})
}

// resolveOpenQuestion re-reads the question in the transaction and closes it
// as resolved: 409 when it was closed meanwhile.
func (uc *Usecase) resolveOpenQuestion(ctx context.Context, tx repositories.Transaction, questionId uuid.UUID) error {
	cur, err := uc.generation.GetSarQuestion(ctx, tx, questionId)
	if err != nil {
		return err
	}
	if cur.Status != models.SarQuestionStatusOpen {
		return models.NewSarError(models.ConflictError, models.SarCodeQuestionClosed, "this question is already closed")
	}
	return uc.generation.CloseSarQuestions(ctx, tx, []uuid.UUID{questionId}, models.SarQuestionStatusResolved, actorId(ctx))
}

// ChooseQuestionOption applies option optionIndex of an open question without
// LLM or job: its fills with core.OverwriteAll and core.OriginManual (the
// click is the proof: no source or justification required, no task, no LLM
// confidence; the sources of the option are kept). Answering is not reviewing:
// the value is not marked reviewed, like a manual edit. Then it closes the
// question (resolved) and the other open questions
// whose paths are now all filled (resolveAnsweredQuestions, like a manual
// edit; a question that adds a list item is never closed that way). Checks: declaration version (models.ErrSarVersionConflict),
// optionIndex in range (400), the option has fills (400), no active job
// (ErrGenerationInProgress). An option without fills is accepted only when a
// sibling option creates a new list item (provisional key): it closes the
// question without writing or bumping the version. A fill outside the
// question's paths -> 400 and nothing is applied, as is a fill on a setting or
// computed field. Returns the new declaration state.
func (uc *Usecase) ChooseQuestionOption(ctx context.Context, questionId uuid.UUID, version int, optionIndex int) (DeclarationState, error) {
	exec := uc.executorFactory.NewExecutor()
	row, err := uc.generation.GetSarQuestion(ctx, exec, questionId)
	if err != nil {
		return DeclarationState{}, err
	}
	if _, err := uc.loadDeclaration(ctx, exec, row.DeclarationId); err != nil {
		return DeclarationState{}, err
	}
	q, err := questionFromModel(row)
	if err != nil {
		return DeclarationState{}, err
	}
	if q.Status != models.SarQuestionStatusOpen {
		return DeclarationState{}, models.NewSarError(models.ConflictError, models.SarCodeQuestionClosed, "this question is already closed")
	}
	if optionIndex < 0 || optionIndex >= len(q.Options) {
		return DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "unknown option")
	}
	opt := q.Options[optionIndex]
	if len(opt.Fills) == 0 {
		if questionCreatesItem(q) {
			// "Do not add": the option declines the addition proposed by a
			// sibling option. It closes the question and writes nothing.
			return uc.declineQuestion(ctx, q, version)
		}
		return DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "this option offers no value")
	}
	if len(q.Paths) == 0 {
		// No paths means no restriction in ApplyFills: refuse rather than write anywhere.
		return DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
			"this question targets no field: its options cannot write anything")
	}
	var written []core.Path
	st, err := uc.editDeclaration(ctx, q.DeclarationId, version,
		func(e *declarationEdit) error {
			e.AfterSave = func(tx repositories.Transaction) error {
				if err := uc.resolveOpenQuestion(ctx, tx, questionId); err != nil {
					return err
				}
				// The other open questions on the paths just written are answered too.
				return uc.resolveAnsweredQuestions(ctx, tx, q.DeclarationId, e.Doc, written)
			}
			spec := e.Format.Spec()
			// The analyst's click is the proof: the fill takes the analyst
			// origin (no source or justification required, no task), writes
			// are restricted to the question's own paths, and the choice may
			// replace a manual value (OverwriteAll). Settings and computed
			// fields are never writable through an option.
			fills := make([]core.Fill, len(opt.Fills))
			for i, f := range opt.Fills {
				if node := spec.NodeAt(f.Path.Template()); node != nil {
					switch node.EffectiveNature() {
					case core.NatureSetting, core.NatureComputed:
						return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
							"field %s is a setting or a computed field: an option cannot fill it", f.Path)
					}
				}
				// Raw paths against the question's paths, both with their
				// provisional keys: every fill sharing `[+a]` stays within the
				// question once the first one has created the item.
				if !core.PathAllowed(f.Path, q.Paths) {
					return issuesToError([]core.Issue{{
						Path: f.Path, Code: core.CodeOutOfScope, Severity: core.SeverityBlocking,
						Message: "path outside the question's fields",
					}})
				}
				f.Origin, f.TaskID, f.Confidence = core.OriginManual, nil, ""
				fills[i] = f
			}
			if optionAlreadyPresent(e.Doc, fills) {
				return errOptionAlreadyApplied
			}
			res := core.ApplyFills(spec, e.Doc, fills, core.ApplyOptions{
				// A provisional item segment is cut to its container so that the
				// item created by the first fill is allowed for the next ones.
				AllowedPrefixes: containerPrefixes(q.Paths), Overwrite: core.OverwriteAll,
			})
			var issues []core.Issue
			for _, r := range res.Rejected {
				issues = append(issues, r.Issue)
			}
			if len(issues) > 0 {
				return issuesToError(issues)
			}
			var paths []core.Path
			for _, f := range fills {
				if f.Value != "" { // an empty fill clears the value: it answers nothing
					// A provisional item key was resolved to the created item.
					paths = append(paths, res.Rewrite(f.Path))
				}
			}
			written = paths
			return nil
		})
	if errors.Is(err, errOptionAlreadyApplied) {
		// The analyst already added what the option adds: the question is
		// answered, nothing is written and the version is kept.
		return uc.declineQuestion(ctx, q, version)
	}
	return st, err
}

// AnswerQuestion answers an open question with a free value, for the questions
// that have no option (or none that fits). The value is written exactly like a
// manual edit (origin manual, same validation: a refused value is an
// sar_invalid_field with its issues), and not marked reviewed: answering is not
// reviewing. path must be one of the question's
// paths; it may be empty when the question has a single path. The target must
// be a plain field the analyst may edit: not a list item or a group, not a
// setting, not a computed field, not an analyst text. The question is closed
// (resolved), and so are the other open questions whose paths are now all
// filled. Checks: question open, declaration version
// (models.ErrSarVersionConflict), no active job. Blocking questions and review
// findings can be answered. Returns the new declaration state.
func (uc *Usecase) AnswerQuestion(ctx context.Context, questionId uuid.UUID, version int, value string, path core.Path) (DeclarationState, error) {
	exec := uc.executorFactory.NewExecutor()
	row, err := uc.generation.GetSarQuestion(ctx, exec, questionId)
	if err != nil {
		return DeclarationState{}, err
	}
	if _, err := uc.loadDeclaration(ctx, exec, row.DeclarationId); err != nil {
		return DeclarationState{}, err
	}
	q, err := questionFromModel(row)
	if err != nil {
		return DeclarationState{}, err
	}
	if q.Status != models.SarQuestionStatusOpen {
		return DeclarationState{}, models.NewSarError(models.ConflictError, models.SarCodeQuestionClosed, "this question is already closed")
	}
	target, err := answerTarget(q, path)
	if err != nil {
		return DeclarationState{}, err
	}
	return uc.editDeclaration(ctx, q.DeclarationId, version,
		func(e *declarationEdit) error {
			e.AfterSave = func(tx repositories.Transaction) error {
				if err := uc.resolveOpenQuestion(ctx, tx, questionId); err != nil {
					return err
				}
				return uc.resolveAnsweredQuestions(ctx, tx, q.DeclarationId, e.Doc, []core.Path{target})
			}
			n := e.Format.Spec().NodeAt(target.Template())
			if n == nil || n.Kind != core.NodeField || n.IsRepeatable() {
				return models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
					"this question is settled by one of its options")
			}
			if !core.FieldAnswerable(e.Format, target) {
				return models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
					"this field is a setting, a computed field or an analysis text: it is not filled by answering a question")
			}
			_, err := uc.applyManualFills(ctx, e.Format, e.Doc, []core.Fill{{Path: target, Value: value}})
			return err
		})
}

// answerTarget picks the field a free answer writes: path when given (it must
// be one of the question's paths), the only path of the question otherwise.
func answerTarget(q Question, path core.Path) (core.Path, error) {
	if path == "" {
		switch len(q.Paths) {
		case 1:
			return q.Paths[0], nil
		case 0:
			return "", models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
				"this question targets no field: it cannot take a free answer")
		default:
			return "", models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
				"this question covers several fields: specify the one to answer")
		}
	}
	if !slices.Contains(q.Paths, path) {
		return "", models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
			"this field is not one of the question's fields")
	}
	return path, nil
}

// errOptionAlreadyApplied tells that the chosen option would add an item the
// list already holds.
var errOptionAlreadyApplied = errors.New("option already applied")

// containerPrefixes cuts each provisional item segment of the paths to its
// container (`a.b[+x].c` -> `a.b`).
func containerPrefixes(paths []core.Path) []core.Path {
	out := make([]core.Path, len(paths))
	for i, p := range paths {
		out[i] = p
		if j := strings.Index(string(p), "[+"); j >= 0 {
			out[i] = core.Path(string(p)[:j])
		}
	}
	return out
}

// optionAlreadyPresent reports whether every fill creates, under a provisional
// item key, an item whose values equal those of an existing item of its
// container (e.g. the same code already in a list). Fills nested under a
// second provisional key are not comparable: the option is then applied.
func optionAlreadyPresent(doc *core.Document, fills []core.Fill) bool {
	type group struct {
		container core.Path
		suffixes  map[string]string // path below the item -> value
	}
	groups := map[string]*group{}
	var order []string
	for _, f := range fills {
		s := string(f.Path)
		j := strings.Index(s, "[+")
		if j < 0 || f.Value == "" {
			return false
		}
		end := strings.Index(s[j:], "]")
		if end < 0 {
			return false
		}
		literal, suffix := s[:j+end+1], s[j+end+1:]
		if strings.Contains(suffix, "[+") {
			return false
		}
		g := groups[literal]
		if g == nil {
			g = &group{container: core.Path(s[:j]), suffixes: map[string]string{}}
			groups[literal] = g
			order = append(order, literal)
		}
		g.suffixes[suffix] = f.Value
	}
	if len(order) == 0 {
		return false
	}
	for _, lit := range order {
		g := groups[lit]
		found := false
		for _, k := range doc.ItemKeys(g.container) {
			item := string(g.container) + "[" + k + "]"
			match := true
			for suf, val := range g.suffixes {
				if v, ok := doc.Values[core.Path(item+suf)]; !ok || v.Value != val {
					match = false
					break
				}
			}
			if match {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// questionCreatesItem reports whether an option of q fills a path holding a
// provisional key, i.e. choosing it creates a new list item.
func questionCreatesItem(q Question) bool {
	for _, o := range q.Options {
		for _, f := range o.Fills {
			if f.Path.HasProvisionalKey() {
				return true
			}
		}
	}
	return false
}

// declineQuestion closes an open question as resolved (answered, not
// dismissed) without writing to the document: the version is not bumped. The
// declaration version is still checked, and no job may be active, like any
// choice of an option.
func (uc *Usecase) declineQuestion(ctx context.Context, q Question, version int) (DeclarationState, error) {
	exec := uc.executorFactory.NewExecutor()
	var saved models.SarDeclaration
	err := uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		d, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, q.DeclarationId)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, d); err != nil {
			return err
		}
		if err := uc.requireNoActiveJob(ctx, tx, q.DeclarationId); err != nil {
			return err
		}
		if d.Version != version {
			return models.ErrSarVersionConflict
		}
		saved = d
		return uc.resolveOpenQuestion(ctx, tx, q.Id)
	})
	if err != nil {
		return DeclarationState{}, err
	}
	return uc.buildState(ctx, exec, saved)
}

// resolveAnsweredQuestions closes (resolved) the open questions of the
// declaration (questions and review findings of any severity) whose paths all
// have a non-empty value in doc, among those touching one of the paths just
// filled (origin does not matter). The element paths of a finding are not
// fields: they do not count. A finding without paths is never closed here.
func (uc *Usecase) resolveAnsweredQuestions(ctx context.Context, tx repositories.Transaction,
	declarationId uuid.UUID, doc *core.Document, filled []core.Path,
) error {
	open, err := uc.generation.ListSarQuestions(ctx, tx, declarationId, models.SarQuestionStatusOpen)
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for _, q := range open {
		finding := q.Kind == models.SarQuestionKindReviewFinding
		if (q.Kind != models.SarQuestionKindQuestion && !finding) || len(q.Paths) == 0 {
			continue
		}
		touched, all, fields := false, true, 0
		for _, p := range q.Paths {
			if finding && strings.HasSuffix(p, "]") {
				continue // a finding is answered by its fields, an element path cannot be filled
			}
			fields++
			if v, ok := doc.Values[core.Path(p)]; !ok || v.Value == "" {
				all = false
			}
			if slices.Contains(filled, core.Path(p)) {
				touched = true
			}
		}
		if fields > 0 && touched && all {
			ids = append(ids, q.Id)
		}
	}
	return uc.generation.CloseSarQuestions(ctx, tx, ids, models.SarQuestionStatusResolved, actorId(ctx))
}

// questionFromModel decodes the stored options JSON.
func questionFromModel(q models.SarQuestion) (Question, error) {
	out := Question{
		Id: q.Id, DeclarationId: q.DeclarationId, TaskId: q.TaskId, Kind: q.Kind,
		Severity: q.Severity, Text: q.Text, Status: q.Status, CreatedAt: q.CreatedAt, ClosedAt: q.ClosedAt, ClosedBy: q.ClosedBy,
	}
	for _, p := range q.Paths {
		out.Paths = append(out.Paths, core.Path(p))
	}
	if len(q.Options) > 0 {
		if err := json.Unmarshal(q.Options, &out.Options); err != nil {
			return Question{}, errors.Wrap(err, "cannot decode question options")
		}
	}
	return out, nil
}
