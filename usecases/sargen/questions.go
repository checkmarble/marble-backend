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
			return errors.Wrap(models.ConflictError, "this question is already closed")
		}
		return uc.generation.CloseSarQuestions(ctx, tx, []uuid.UUID{questionId}, models.SarQuestionStatusDismissed, actorId(ctx))
	})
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
		return DeclarationState{}, errors.Wrap(models.ConflictError, "this question is already closed")
	}
	if optionIndex < 0 || optionIndex >= len(q.Options) {
		return DeclarationState{}, errors.Wrap(models.BadParameterError, "unknown option")
	}
	opt := q.Options[optionIndex]
	if opt.RemoveItem != "" {
		return uc.chooseRemoval(ctx, q, opt, version)
	}
	if len(opt.Fills) == 0 {
		if questionCreatesItem(q) || questionRemovesItem(q) {
			// « Do not add » / « keep »: the option declines the addition proposed by
			// a sibling option, or keeps the item a sibling option removes. It
			// closes the question and writes nothing.
			return uc.declineQuestion(ctx, q, version)
		}
		return DeclarationState{}, errors.Wrap(models.BadParameterError, "this option offers no value")
	}
	if len(q.Paths) == 0 {
		// No paths means no restriction in ApplyFills: refuse rather than write anywhere.
		return DeclarationState{}, errors.Wrap(models.BadParameterError,
			"this question targets no field: its options cannot write anything")
	}
	var written []core.Path
	st, err := uc.editDeclaration(ctx, q.DeclarationId, version,
		func(e *declarationEdit) error {
			e.AfterSave = func(tx repositories.Transaction) error {
				cur, err := uc.generation.GetSarQuestion(ctx, tx, questionId)
				if err != nil {
					return err
				}
				if cur.Status != models.SarQuestionStatusOpen {
					return errors.Wrap(models.ConflictError, "this question is already closed")
				}
				if err := uc.generation.CloseSarQuestions(ctx, tx, []uuid.UUID{questionId}, models.SarQuestionStatusResolved, actorId(ctx)); err != nil {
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
						return errors.Wrapf(models.BadParameterError,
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
			// Computed values follow the chosen option, in the same write.
			uc.recompute(ctx, e.Format, e.Doc)
			return nil
		})
	if errors.Is(err, errOptionAlreadyApplied) {
		// The analyst already added what the option adds: the question is
		// answered, nothing is written and the version is kept.
		return uc.declineQuestion(ctx, q, version)
	}
	return st, err
}

// chooseRemoval applies an option that removes an item of the question. In one
// write: the fills the format gives for the item about to be removed
// (core.ItemRemovalRewriter, computed now from the current document), applied
// with the manual origin over any value, then the item removed with everything
// below it, then the computed values recomputed. The question is closed as
// resolved, and so are the other open questions about the removed item. An
// item that is already gone only closes the question. A stale version is a
// conflict like any write. The rewrite and the removal are the sequence shared
// with RemoveItem (removeItemRewritingReferences).
func (uc *Usecase) chooseRemoval(ctx context.Context, q Question, opt core.QuestionOption, version int) (DeclarationState, error) {
	item := opt.RemoveItem
	if !core.PathAllowed(item, q.Paths) {
		return DeclarationState{}, errors.Wrap(models.BadParameterError, "the item to remove is not part of the question's fields")
	}
	st, err := uc.editDeclaration(ctx, q.DeclarationId, version,
		func(e *declarationEdit) error {
			e.AfterSave = func(tx repositories.Transaction) error {
				cur, err := uc.generation.GetSarQuestion(ctx, tx, q.Id)
				if err != nil {
					return err
				}
				if cur.Status != models.SarQuestionStatusOpen {
					return errors.Wrap(models.ConflictError, "this question is already closed")
				}
				if err := uc.generation.CloseSarQuestions(ctx, tx, []uuid.UUID{q.Id}, models.SarQuestionStatusResolved, actorId(ctx)); err != nil {
					return err
				}
				return uc.dismissQuestionsOfItem(ctx, tx, q.DeclarationId, item)
			}
			if !e.Doc.HasItem(item) {
				return errOptionAlreadyApplied
			}
			return uc.removeItemRewritingReferences(ctx, e.Format, e.Doc, item)
		})
	if errors.Is(err, errOptionAlreadyApplied) {
		return uc.declineQuestion(ctx, q, version)
	}
	return st, err
}

// dismissQuestionsOfItem closes (dismissed) the open questions that have a path
// in the removed item: there is nothing left to answer. The analyst removed
// the item, so the analyst closes them.
func (uc *Usecase) dismissQuestionsOfItem(ctx context.Context, tx repositories.Transaction,
	declarationId uuid.UUID, item core.Path,
) error {
	open, err := uc.generation.ListSarQuestions(ctx, tx, declarationId, models.SarQuestionStatusOpen)
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for _, oq := range open {
		if oq.Kind != models.SarQuestionKindQuestion {
			continue
		}
		if slices.ContainsFunc(oq.Paths, func(p string) bool { return core.Path(p).HasPrefix(item) }) {
			ids = append(ids, oq.Id)
		}
	}
	return uc.generation.CloseSarQuestions(ctx, tx, ids, models.SarQuestionStatusDismissed, actorId(ctx))
}

// questionRemovesItem reports whether an option of q removes an item.
func questionRemovesItem(q Question) bool {
	return slices.ContainsFunc(q.Options, func(o core.QuestionOption) bool { return o.RemoveItem != "" })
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
		cur, err := uc.generation.GetSarQuestion(ctx, tx, q.Id)
		if err != nil {
			return err
		}
		if cur.Status != models.SarQuestionStatusOpen {
			return errors.Wrap(models.ConflictError, "this question is already closed")
		}
		saved = d
		return uc.generation.CloseSarQuestions(ctx, tx, []uuid.UUID{q.Id}, models.SarQuestionStatusResolved, actorId(ctx))
	})
	if err != nil {
		return DeclarationState{}, err
	}
	return uc.buildState(ctx, exec, saved)
}

// resolveAnsweredQuestions closes (resolved) the open questions of the
// declaration whose paths all have a non-empty value in doc, among those
// touching one of the paths just filled (origin does not matter).
func (uc *Usecase) resolveAnsweredQuestions(ctx context.Context, tx repositories.Transaction,
	declarationId uuid.UUID, doc *core.Document, filled []core.Path,
) error {
	open, err := uc.generation.ListSarQuestions(ctx, tx, declarationId, models.SarQuestionStatusOpen)
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for _, q := range open {
		if q.Kind != models.SarQuestionKindQuestion || len(q.Paths) == 0 {
			continue
		}
		touched, all := false, true
		for _, p := range q.Paths {
			if v, ok := doc.Values[core.Path(p)]; !ok || v.Value == "" {
				all = false
			}
			if slices.Contains(filled, core.Path(p)) {
				touched = true
			}
		}
		if touched && all {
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
