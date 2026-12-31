package sargen

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/usecases/sargen/engine"
)

// ListQuestions returns every question and review finding of a declaration
// (open, resolved and dismissed), oldest first. Access through the declaration.
func (uc *Usecase) ListQuestions(ctx context.Context, declarationId uuid.UUID) ([]core.Question, error) {
	exec := uc.executorFactory.NewExecutor()
	if _, err := uc.loadDeclaration(ctx, exec, declarationId); err != nil {
		return nil, err
	}
	rows, err := uc.generation.ListSarQuestions(ctx, exec, declarationId, "")
	if err != nil {
		return nil, err
	}
	out := make([]core.Question, 0, len(rows))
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
// declaration is authorized (organization + case access, checked again under
// the row lock). 409 if not open, ErrGenerationInProgress while a job is active,
// like every other write.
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
		locked, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, q.DeclarationId)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, locked); err != nil {
			return err
		}
		if err := requirePending(locked, "changed"); err != nil {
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
		if cur.Severity == models.SarQuestionSeverityBlocking {
			// A blocking question keeps the export closed until it is answered: it is
			// never ignored, one of its options must be chosen.
			return models.NewSarError(models.ConflictError, models.SarCodeQuestionBlocking,
				"this question must be settled by one of its options")
		}
		return uc.generation.CloseSarQuestions(ctx, tx, []uuid.UUID{questionId}, models.SarQuestionStatusDismissed, actorId(ctx))
	})
}

// resolveOpenQuestion re-reads the question in the transaction and closes it
// as resolved: 409 when it was closed meanwhile.
func (uc *Usecase) resolveOpenQuestion(ctx context.Context, tx repositories.Transaction, questionId uuid.UUID) error {
	if err := uc.requireOpenQuestion(ctx, tx, questionId); err != nil {
		return err
	}
	return uc.generation.CloseSarQuestions(ctx, tx, []uuid.UUID{questionId}, models.SarQuestionStatusResolved, actorId(ctx))
}

// requireOpenQuestion re-reads the question in the transaction: 409 when it was
// closed meanwhile.
func (uc *Usecase) requireOpenQuestion(ctx context.Context, tx repositories.Transaction, questionId uuid.UUID) error {
	cur, err := uc.generation.GetSarQuestion(ctx, tx, questionId)
	if err != nil {
		return err
	}
	if cur.Status != models.SarQuestionStatusOpen {
		return models.NewSarError(models.ConflictError, models.SarCodeQuestionClosed, "this question is already closed")
	}
	return nil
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
func (uc *Usecase) ChooseQuestionOption(ctx context.Context, questionId uuid.UUID, version int, optionIndex int) (core.DeclarationState, error) {
	exec := uc.executorFactory.NewExecutor()
	row, err := uc.generation.GetSarQuestion(ctx, exec, questionId)
	if err != nil {
		return core.DeclarationState{}, err
	}
	if _, err := uc.loadDeclaration(ctx, exec, row.DeclarationId); err != nil {
		return core.DeclarationState{}, err
	}
	q, err := questionFromModel(row)
	if err != nil {
		return core.DeclarationState{}, err
	}
	if q.Status != models.SarQuestionStatusOpen {
		return core.DeclarationState{}, models.NewSarError(models.ConflictError, models.SarCodeQuestionClosed, "this question is already closed")
	}
	if optionIndex < 0 || optionIndex >= len(q.Options) {
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "unknown option")
	}
	opt := q.Options[optionIndex]
	if opt.RemoveItem != "" {
		return uc.chooseRemoval(ctx, q, opt, version)
	}
	if len(opt.Fills) == 0 && len(opt.Clear) == 0 {
		if questionCreatesItem(q) || questionRemovesItem(q) || questionWrites(q) {
			// « Do not add » / « keep » / « leave as it is »: the option declines
			// what a sibling option proposes (a new list item, the removal of an
			// item, values or clears). It closes the question and writes nothing.
			return uc.declineQuestion(ctx, q, version)
		}
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "this option offers no value")
	}
	if len(q.Paths) == 0 {
		// No paths means no restriction in ApplyFills: refuse rather than write anywhere.
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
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
				return uc.resolveAnsweredQuestions(ctx, tx, q.DeclarationId, e.Format.Spec(), e.Doc, written)
			}
			spec := e.Format.Spec()
			// The analyst's click is the proof: the fill takes the analyst
			// origin (no source or justification required, no task), writes
			// are restricted to the question's own paths, and the choice may
			// replace a manual value (OverwriteAll). Settings, computed and
			// analyst fields are never writable through an option (the
			// analysis is written by UpdateStructuredContext only, which keeps
			// the structured context and the field in step).
			for _, p := range opt.Clear {
				if node := spec.NodeAt(p.Template()); node != nil {
					switch node.EffectiveNature() {
					case core.NatureSetting, core.NatureComputed, core.NatureAnalyst:
						return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
							"field %s is a setting, a computed field or the analysis: an option cannot clear it", p)
					}
				}
				if !core.PathAllowed(p, q.Paths) {
					return issuesToError([]core.Issue{{
						Path: p, Code: core.CodeOutOfScope, Severity: core.SeverityBlocking,
						Message: "path outside the question's fields",
					}})
				}
			}
			fills := make([]core.Fill, len(opt.Fills))
			for i, f := range opt.Fills {
				if node := spec.NodeAt(f.Path.Template()); node != nil {
					switch node.EffectiveNature() {
					case core.NatureSetting, core.NatureComputed, core.NatureAnalyst:
						return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
							"field %s is a setting, a computed field or the analysis: an option cannot fill it", f.Path)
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
			if len(opt.Clear) == 0 && optionAlreadyPresent(e.Doc, fills) {
				return errOptionAlreadyApplied
			}
			// The cleared values are deleted first (no value is left stored there),
			// then the fills are written.
			for _, p := range opt.Clear {
				delete(e.Doc.Values, p)
			}
			// A provisional item of the question's paths stays allowed once the
			// first fill has created it.
			res := core.ApplyFills(spec, e.Doc, fills, core.ApplyOptions{
				AllowedPrefixes: q.Paths, Overwrite: core.OverwriteAll,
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

// AnswerQuestion answers an open question with a free value, for the questions
// that have no option (or none that fits). The value is written exactly like a
// manual edit (origin manual, same validation: a refused value is an
// sar_invalid_field with its issues), and not marked reviewed: answering is not
// reviewing. path must be one of the question's
// paths. It may be empty when the question has a single path, or asks for the
// same field of several items (the currency of five transactions): the value is
// then written on each of them that is still empty. The target must
// be a plain field the analyst may edit: not a list item or a group, not a
// setting, not a computed field, not an analyst text. The question is closed
// (resolved) once all its fields are filled (answerSettles), and so are the other
// open questions whose paths are now all filled. Checks: question open, declaration version
// (models.ErrSarVersionConflict), no active job. Blocking questions and review
// findings can be answered. Returns the new declaration state.
func (uc *Usecase) AnswerQuestion(ctx context.Context, questionId uuid.UUID, version int, value string, path core.Path) (core.DeclarationState, error) {
	exec := uc.executorFactory.NewExecutor()
	row, err := uc.generation.GetSarQuestion(ctx, exec, questionId)
	if err != nil {
		return core.DeclarationState{}, err
	}
	if _, err := uc.loadDeclaration(ctx, exec, row.DeclarationId); err != nil {
		return core.DeclarationState{}, err
	}
	q, err := questionFromModel(row)
	if err != nil {
		return core.DeclarationState{}, err
	}
	if q.Status != models.SarQuestionStatusOpen {
		return core.DeclarationState{}, models.NewSarError(models.ConflictError, models.SarCodeQuestionClosed, "this question is already closed")
	}
	return uc.editDeclaration(ctx, q.DeclarationId, version,
		func(e *declarationEdit) error {
			targets, err := answerTargets(q, path, e.Doc)
			if err != nil {
				return err
			}
			e.AfterSave = func(tx repositories.Transaction) error {
				settle := uc.resolveOpenQuestion
				if !answerSettles(q, e.Format, e.Doc) {
					settle = uc.requireOpenQuestion
				}
				if err := settle(ctx, tx, questionId); err != nil {
					return err
				}
				return uc.resolveAnsweredQuestions(ctx, tx, q.DeclarationId, e.Format.Spec(), e.Doc, targets)
			}
			target := targets[0] // the others are the same field of another item
			n := e.Format.Spec().NodeAt(target.Template())
			if n == nil || n.Kind != core.NodeField || n.IsRepeatable() {
				return models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
					"this question targets an element, not a field: choose one of its options, edit the element or dismiss the question")
			}
			if !core.FieldAnswerable(e.Format, target) {
				return models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
					"this field is a setting, a computed field or an analysis text: it is not filled by answering a question")
			}
			fills := make([]core.Fill, len(targets))
			for i, t := range targets {
				fills[i] = core.Fill{Path: t, Value: value}
			}
			_, err = uc.applyManualFills(ctx, e.Format, e.Doc, fills)
			return err
		})
}

// answerSettles reports whether a free answer, once written in doc, leaves
// nothing of the question to answer: every field it asks about has a value. A
// question on one field is settled by any answer. So is a blocking one, which
// nobody could dismiss: left open, it would keep the export closed.
func answerSettles(q core.Question, format core.Format, doc *core.Document) bool {
	if len(q.Paths) == 1 || q.Severity == models.SarQuestionSeverityBlocking {
		return true
	}
	return !slices.ContainsFunc(q.Paths, func(p core.Path) bool {
		return doc.Values[p].Value == "" && core.FieldAnswerable(format, p)
	})
}

// answerTargets picks the fields a free answer writes: path when given (it must
// be one of the question's paths), otherwise the only path of the question, or,
// when its paths are the same field of several items, those still empty in doc (all
// of them when none is).
func answerTargets(q core.Question, path core.Path, doc *core.Document) ([]core.Path, error) {
	if path == "" {
		switch {
		case len(q.Paths) == 1:
			return q.Paths, nil
		case len(q.Paths) == 0:
			return nil, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
				"this question targets no field: it cannot take a free answer")
		case slices.ContainsFunc(q.Paths, func(p core.Path) bool { return p.Template() != q.Paths[0].Template() }):
			return nil, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
				"this question covers several fields: specify the one to answer")
		}
		var empty []core.Path
		for _, p := range q.Paths {
			if doc.Values[p].Value == "" {
				empty = append(empty, p)
			}
		}
		if len(empty) == 0 {
			return q.Paths, nil
		}
		return empty, nil
	}
	if !slices.Contains(q.Paths, path) {
		return nil, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
			"this field is not one of the question's fields")
	}
	return []core.Path{path}, nil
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
func (uc *Usecase) chooseRemoval(ctx context.Context, q core.Question, opt core.QuestionOption, version int) (core.DeclarationState, error) {
	item := opt.RemoveItem
	if !core.PathAllowed(item, q.Paths) {
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "the item to remove is not part of the question's fields")
	}
	st, err := uc.editDeclaration(ctx, q.DeclarationId, version,
		func(e *declarationEdit) error {
			e.AfterSave = func(tx repositories.Transaction) error {
				if err := uc.resolveOpenQuestion(ctx, tx, q.Id); err != nil {
					return err
				}
				return uc.dismissQuestionsOfItem(ctx, tx, e.Format, q.DeclarationId, item)
			}
			spec := e.Format.Spec()
			// Same checks as the removal of an item by hand: a list item, not of a
			// container the backend computes.
			n := spec.NodeAt(item.Template())
			if !strings.HasSuffix(string(item), "]") || n == nil || !n.IsRepeatable() {
				return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "%s is not a list item", item)
			}
			if n.OnlyComputed() {
				return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
					"%s is computed: items cannot be removed by hand", item)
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

// dismissQuestionsOfItem settles the open questions and findings (every kind,
// blocking ones included) that have a path inside the removed item, or an option
// that writes a reference to it. One whose
// paths are all inside it has nothing left to answer: it is closed (dismissed).
// One with only some of its paths inside keeps the others: the old row is closed
// (replaced) and a new open one carries the paths that are left and the options
// that still write something there; if what is left cannot be answered (no
// option, no path a free answer can write), it is closed (dismissed) as well.
// The analyst removed the item, so the analyst closes them.
func (uc *Usecase) dismissQuestionsOfItem(ctx context.Context, tx repositories.Transaction,
	format core.Format, declarationId uuid.UUID, item core.Path,
) error {
	open, err := uc.generation.ListSarQuestions(ctx, tx, declarationId, models.SarQuestionStatusOpen)
	if err != nil {
		return err
	}
	var dismissed, replaced []uuid.UUID
	var rewritten []models.SarQuestion
	for _, oq := range open {
		var kept []string
		inside := false
		for _, p := range oq.Paths {
			if core.Path(p).HasPrefix(item) {
				inside = true
			} else {
				kept = append(kept, p)
			}
		}
		if inside && len(kept) == 0 {
			dismissed = append(dismissed, oq.Id)
			continue
		}
		q, err := questionFromModel(oq)
		if err != nil {
			return err
		}
		if !inside && !slices.ContainsFunc(q.Options, func(o core.QuestionOption) bool { return optionRefersTo(o, item) }) {
			continue
		}
		var keptPaths []core.Path
		for _, p := range kept {
			keptPaths = append(keptPaths, core.Path(p))
		}
		opts := optionsWithoutItem(q.Options, item)
		if len(opts) == 0 && !slices.ContainsFunc(keptPaths, func(p core.Path) bool { return core.FieldAnswerable(format, p) }) {
			dismissed = append(dismissed, oq.Id)
			continue
		}
		nq := oq
		nq.Id, nq.Paths, nq.Options, nq.Status, nq.ClosedAt, nq.ClosedBy = pure_utils.NewId(), kept, nil, models.SarQuestionStatusOpen, nil, nil
		if len(opts) > 0 {
			if nq.Options, err = json.Marshal(opts); err != nil {
				return errors.Wrap(err, "cannot encode question options")
			}
		}
		replaced = append(replaced, oq.Id)
		rewritten = append(rewritten, nq)
	}
	if err := uc.generation.CloseSarQuestions(ctx, tx, dismissed, models.SarQuestionStatusDismissed, actorId(ctx)); err != nil {
		return err
	}
	if err := uc.generation.CloseSarQuestions(ctx, tx, replaced, models.SarQuestionStatusReplaced, actorId(ctx)); err != nil {
		return err
	}
	if len(rewritten) == 0 {
		return nil
	}
	return uc.generation.CreateSarQuestions(ctx, tx, rewritten)
}

// optionsWithoutItem prunes the options of a question once an item is gone: the
// fills and clears inside the item are dropped, an option that wrote only there
// (or removed that item, or writes a reference to it) disappears, and the options
// that write nothing (leave as it is) stay only when a writing option stays.
func optionsWithoutItem(opts []core.QuestionOption, item core.Path) []core.QuestionOption {
	var out []core.QuestionOption
	writes := false
	for _, o := range opts {
		wrote := len(o.Fills) > 0 || len(o.Clear) > 0 || o.RemoveItem != ""
		if (o.RemoveItem != "" && o.RemoveItem.HasPrefix(item)) || optionRefersTo(o, item) {
			continue
		}
		var fills []core.Fill
		for _, f := range o.Fills {
			if !f.Path.HasPrefix(item) {
				fills = append(fills, f)
			}
		}
		var clear []core.Path
		for _, p := range o.Clear {
			if !p.HasPrefix(item) {
				clear = append(clear, p)
			}
		}
		if wrote && len(fills) == 0 && len(clear) == 0 && o.RemoveItem == "" {
			continue
		}
		o.Fills, o.Clear = fills, clear
		out = append(out, o)
		writes = writes || wrote
	}
	if !writes {
		return nil
	}
	return out
}

// optionRefersTo reports whether an option writes, outside item, a reference to
// item or to something inside it (the value of a reference is a path).
func optionRefersTo(o core.QuestionOption, item core.Path) bool {
	return slices.ContainsFunc(o.Fills, func(f core.Fill) bool {
		return !f.Path.HasPrefix(item) && core.Path(f.Value).HasPrefix(item)
	})
}

// questionRemovesItem reports whether an option of q removes an item.
func questionRemovesItem(q core.Question) bool {
	return slices.ContainsFunc(q.Options, func(o core.QuestionOption) bool { return o.RemoveItem != "" })
}

// errOptionAlreadyApplied tells that the chosen option would add an item the
// list already holds.
var errOptionAlreadyApplied = errors.New("option already applied")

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

// questionWrites reports whether an option of q writes something (values or
// clears), so that an option that writes nothing is a choice to leave as it is.
func questionWrites(q core.Question) bool {
	return slices.ContainsFunc(q.Options, func(o core.QuestionOption) bool {
		return len(o.Fills) > 0 || len(o.Clear) > 0
	})
}

// questionCreatesItem reports whether an option of q fills a path holding a
// provisional key, i.e. choosing it creates a new list item.
func questionCreatesItem(q core.Question) bool {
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
func (uc *Usecase) declineQuestion(ctx context.Context, q core.Question, version int) (core.DeclarationState, error) {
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
		if err := requirePending(d, "changed"); err != nil {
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
		return core.DeclarationState{}, err
	}
	return uc.buildState(ctx, exec, saved)
}

// resolveAnsweredQuestions closes (resolved) the open questions of the
// declaration (questions and review findings of any severity) whose paths all
// have a non-empty value in doc, among those touching one of the paths just
// filled (origin does not matter). Only the field paths of a finding count
// (an instance of a repeated field included): a group, an item or a list has
// no value of its own. A finding without field path is never closed here.
func (uc *Usecase) resolveAnsweredQuestions(ctx context.Context, tx repositories.Transaction,
	declarationId uuid.UUID, spec *core.Spec, doc *core.Document, filled []core.Path,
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
			if finding {
				// A finding is answered by its fields: a group, an item or a list cannot be filled.
				if n := spec.NodeAt(core.Path(p).Template()); n == nil || n.Kind != core.NodeField {
					continue
				}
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

// documentQuestions lists what the format asks about the document as it is
// (core.DocumentQuestioner); nil for a format that asks nothing.
func documentQuestions(format core.Format, doc *core.Document) []core.QuestionDraft {
	if dq, ok := format.(core.DocumentQuestioner); ok {
		return dq.DocumentQuestions(doc)
	}
	return nil
}

// refreshFormatQuestions brings the questions of the format in line with the
// document after an edit: before and after are what the document raised and
// raises now. The open ones left without object are closed (mootQuestions),
// those whose fields changed are replaced, and what the edit made necessary is
// asked, as at the end of a generation. Nothing is asked before a first
// generation is done: the document is not filled yet.
func (uc *Usecase) refreshFormatQuestions(ctx context.Context, tx repositories.Transaction,
	format core.Format, doc *core.Document, declarationId uuid.UUID, before, after []core.QuestionDraft,
) error {
	if len(before) == 0 && len(after) == 0 {
		return nil
	}
	all, err := uc.generation.ListSarQuestions(ctx, tx, declarationId, "")
	if err != nil {
		return err
	}
	jobs, err := uc.generation.ListSarGenerationJobs(ctx, tx, declarationId)
	if err != nil {
		return err
	}
	generated := slices.ContainsFunc(jobs, func(j models.SarGenerationJob) bool {
		return j.Kind == models.SarJobKindGenerate && j.Status == models.SarJobStatusDone
	})
	moot, outdated := mootQuestions(all, before, after, engine.FormatQuestions(format, doc, declarationId, nil))
	if err := uc.generation.CloseSarQuestions(ctx, tx, moot, models.SarQuestionStatusResolved, actorId(ctx)); err != nil {
		return err
	}
	if !generated {
		return nil
	}
	if err := uc.generation.CloseSarQuestions(ctx, tx, outdated, models.SarQuestionStatusReplaced, actorId(ctx)); err != nil {
		return err
	}
	// What was just closed stands for nothing any more.
	rest := slices.DeleteFunc(all, func(q models.SarQuestion) bool {
		return slices.Contains(moot, q.Id) || slices.Contains(outdated, q.Id)
	})
	qs := engine.FormatQuestions(format, doc, declarationId, rest)
	if len(qs) > 0 {
		if err := uc.generation.CreateSarQuestions(ctx, tx, qs); err != nil {
			return err
		}
	}
	return uc.generation.CloseSarQuestions(ctx, tx, engine.ReplacedByBackend(slices.Concat(rest, qs)),
		models.SarQuestionStatusReplaced, actorId(ctx))
}

// mootQuestions returns the open questions of the format that an edit left
// without object (moot): the document raised them before the edit and no longer
// does, whatever the analyst changed to get there. A blocking one would otherwise
// keep the export closed with nothing left to answer. A question is matched by its
// paths, which must cover those of the draft; it is not moot while a draft still
// raised is about one of its paths. It is outdated when the document now asks
// about other fields, some of them the same: its options would write over what
// the analyst just filled; or when it asks something else about the same fields
// (now, the questions as they would be stored: another person to link to, other
// amounts to choose from): its options are no longer right. Only the questions of
// the backend are concerned (no task), and, as moot, the blocking findings, which
// stand for a question the review replaced.
func mootQuestions(questions []models.SarQuestion, before, after []core.QuestionDraft, now []models.SarQuestion) (moot, outdated []uuid.UUID) {
	raised := map[string]bool{}
	for _, d := range after {
		for _, p := range d.Paths {
			raised[string(p)] = true
		}
	}
	isRaised := func(p core.Path) bool { return raised[string(p)] }
	covers := func(q models.SarQuestion, d core.QuestionDraft) bool {
		return !slices.ContainsFunc(d.Paths, func(p core.Path) bool { return !slices.Contains(q.Paths, string(p)) })
	}
	samePaths := func(q models.SarQuestion, drafts []core.QuestionDraft) bool {
		return slices.ContainsFunc(drafts, func(d core.QuestionDraft) bool { return len(q.Paths) == len(d.Paths) && covers(q, d) })
	}
	for _, q := range questions {
		fromBackend := q.Kind == models.SarQuestionKindQuestion && q.TaskId == nil
		standsForOne := q.Kind == models.SarQuestionKindReviewFinding && q.Severity == models.SarQuestionSeverityBlocking
		if q.Status != models.SarQuestionStatusOpen || (!fromBackend && !standsForOne) {
			continue
		}
		if slices.ContainsFunc(q.Paths, func(p string) bool { return raised[p] }) {
			if fromBackend && samePaths(q, before) && (!samePaths(q, after) || asksSomethingElse(q, now)) {
				outdated = append(outdated, q.Id)
			}
			continue
		}
		if slices.ContainsFunc(before, func(d core.QuestionDraft) bool {
			return covers(q, d) && !slices.ContainsFunc(d.Paths, isRaised)
		}) {
			moot = append(moot, q.Id)
		}
	}
	return moot, outdated
}

// asksSomethingElse reports whether now has a question on the same paths as q with
// another text or other options.
func asksSomethingElse(q models.SarQuestion, now []models.SarQuestion) bool {
	old, err := questionFromModel(q)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(now, func(n models.SarQuestion) bool {
		if len(n.Paths) != len(q.Paths) || slices.ContainsFunc(n.Paths, func(p string) bool { return !slices.Contains(q.Paths, p) }) {
			return false
		}
		cur, err := questionFromModel(n)
		return err == nil && (cur.Text != old.Text || !reflect.DeepEqual(cur.Options, old.Options))
	})
}

// questionFromModel decodes the stored options JSON.
func questionFromModel(q models.SarQuestion) (core.Question, error) {
	out := core.Question{
		Id: q.Id, DeclarationId: q.DeclarationId, TaskId: q.TaskId, Kind: q.Kind,
		Severity: q.Severity, Text: q.Text, Status: q.Status, CreatedAt: q.CreatedAt, ClosedAt: q.ClosedAt, ClosedBy: q.ClosedBy,
	}
	for _, p := range q.Paths {
		out.Paths = append(out.Paths, core.Path(p))
	}
	if len(q.Options) > 0 {
		if err := json.Unmarshal(q.Options, &out.Options); err != nil {
			return core.Question{}, errors.Wrap(err, "cannot decode question options")
		}
	}
	return out, nil
}
