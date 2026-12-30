package engine

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

// backendQuestions returns the questions the backend raises from the document,
// before the final review and again at the end of a job (idempotent): the
// questions of the format (FormatQuestions) and the questions about the required
// coded fields left empty. all is what the declaration already has. Nothing is
// written.
func (r *jobRun) backendQuestions(doc *core.Document, all []models.SarQuestion) []models.SarQuestion {
	out := FormatQuestions(r.format, doc, r.declId, all)
	// skip: every path that already has a question (any status, a replaced one
	// included) or an open finding, for the questions about single fields.
	skip := map[string]bool{}
	for _, q := range slices.Concat(all, out) {
		if q.Kind != models.SarQuestionKindQuestion && q.Status != models.SarQuestionStatusOpen {
			continue
		}
		for _, p := range q.Paths {
			skip[p] = true
		}
	}
	return append(out, missingCodeQuestions(r.format, doc, r.declId, skip)...)
}

// FormatQuestions returns, ready to store, what the format asks about the
// document (core.DocumentQuestioner: a match to confirm, a choice the data do not
// make, a value nothing establishes) and the declaration does not already have
// (existing: its questions and findings, any status). It serves the jobs and the
// edits of the analyst alike. Nothing is written.
func FormatQuestions(format core.Format, doc *core.Document, declarationId uuid.UUID, existing []models.SarQuestion) []models.SarQuestion {
	dq, ok := format.(core.DocumentQuestioner)
	if !ok {
		return nil
	}
	var out []models.SarQuestion
	for _, d := range dq.DocumentQuestions(doc) {
		paths := make([]string, len(d.Paths))
		for i, p := range d.Paths {
			paths[i] = string(p)
		}
		if alreadyAsked(d, paths, existing) || alreadyAsked(d, paths, out) {
			continue
		}
		if q, ok := questionFromDraft(format, doc, declarationId, d, paths); ok {
			out = append(out, q)
		}
	}
	return out
}

// alreadyAsked reports whether a question or finding that covers the paths of a
// draft makes it useless. An open one does. So does one the analyst dismissed,
// or settled by leaving the fields as they are: it is not asked again, even when
// fewer fields are left. Exceptions:
//   - a question or finding of the model without any option does not stand for a
//     draft that has some: the analyst who does not know has nothing to choose
//     there, and the draft takes the place of the question (ReplacedByBackend).
//     Open, only a question: a finding without option is what the review put in
//     the place of the question it contests;
//   - a settled one stands only when it offered to leave the fields as they are
//     (an option that writes nothing): one settled by a value (an option, a free
//     answer) says nothing about the fields that are empty now, which the chosen
//     option did not write or which were cleared since. The option chosen is not
//     stored: one that offered both is taken as left as it is;
//   - a blocking draft is raised only while the document cannot be exported
//     without an answer: only an open question on the same paths, or an open
//     blocking item, stands for it;
//   - a settled question on an item to add (a code to choose) is answered by
//     that item: if the document asks again, it is for another one;
//   - a replaced question stands for nothing: what replaced it does.
func alreadyAsked(d core.QuestionDraft, paths []string, existing []models.SarQuestion) bool {
	adds := slices.ContainsFunc(d.Paths, core.Path.HasProvisionalKey)
	return slices.ContainsFunc(existing, func(q models.SarQuestion) bool {
		if slices.ContainsFunc(paths, func(p string) bool { return !slices.Contains(q.Paths, p) }) {
			return false
		}
		if q.TaskId != nil && len(q.Options) == 0 && len(d.Options) > 0 &&
			(q.Kind == models.SarQuestionKindQuestion || q.Status != models.SarQuestionStatusOpen) {
			return false
		}
		switch q.Status {
		case models.SarQuestionStatusOpen:
			return !d.Blocking || q.Severity == models.SarQuestionSeverityBlocking ||
				(q.Kind == models.SarQuestionKindQuestion && len(q.Paths) == len(paths))
		case models.SarQuestionStatusDismissed:
			return !d.Blocking
		case models.SarQuestionStatusResolved:
			return !d.Blocking && !adds && offersToLeave(q)
		default:
			return false
		}
	})
}

// ReplacedByBackend returns the open questions of the model an open question of
// the backend stands for: same fields (or some of them), without any option while
// the backend one has some. The analyst answers the backend one, which offers
// what to choose when nothing is known; both open would ask the same thing twice.
// A blocking question is replaced only by a blocking one.
func ReplacedByBackend(questions []models.SarQuestion) []uuid.UUID {
	var out []uuid.UUID
	for _, q := range questions {
		if q.Kind != models.SarQuestionKindQuestion || q.Status != models.SarQuestionStatusOpen ||
			q.TaskId == nil || len(q.Options) > 0 || len(q.Paths) == 0 {
			continue
		}
		if slices.ContainsFunc(questions, func(b models.SarQuestion) bool {
			return b.Kind == models.SarQuestionKindQuestion && b.Status == models.SarQuestionStatusOpen &&
				b.TaskId == nil && len(b.Options) > 0 &&
				(q.Severity != models.SarQuestionSeverityBlocking || b.Severity == models.SarQuestionSeverityBlocking) &&
				!slices.ContainsFunc(q.Paths, func(p string) bool { return !slices.Contains(b.Paths, p) })
		}) {
			out = append(out, q.Id)
		}
	}
	return out
}

// offersToLeave reports whether q has an option that writes nothing (leave as it
// is, keep, do not add).
func offersToLeave(q models.SarQuestion) bool {
	var opts []core.QuestionOption
	if len(q.Options) == 0 || json.Unmarshal(q.Options, &opts) != nil {
		return false
	}
	return slices.ContainsFunc(opts, func(o core.QuestionOption) bool {
		return len(o.Fills) == 0 && len(o.Clear) == 0 && o.RemoveItem == ""
	})
}

// questionFromDraft turns a question of the format into a stored one. Each
// option that writes is checked like a fill: its paths within the question's,
// never a setting or a computed field, and applied on a copy of the document. An
// option that does not pass is dropped; the options that write nothing (leave as
// it is) stay only when a writing option stays. A draft whose writing options all
// failed is dropped.
func questionFromDraft(format core.Format, doc *core.Document, declarationId uuid.UUID, d core.QuestionDraft, paths []string) (models.SarQuestion, bool) {
	var opts []core.QuestionOption
	wrote, hadWriting := false, false
	for _, op := range d.Options {
		op.RemoveItem = ""
		if len(op.Fills) == 0 && len(op.Clear) == 0 {
			opts = append(opts, op)
			continue
		}
		hadWriting = true
		if optionWritesCleanly(format, doc, op, d.Paths) {
			opts = append(opts, op)
			wrote = true
		}
	}
	if hadWriting && !wrote {
		return models.SarQuestion{}, false
	}
	if !wrote {
		opts = nil // only « leave as it is » options: nothing to choose
	}
	if d.Blocking && len(opts) == 0 && !slices.ContainsFunc(d.Paths, func(p core.Path) bool { return core.FieldAnswerable(format, p) }) {
		// A blocking question nobody can answer would close the export for good.
		return models.SarQuestion{}, false
	}
	q := models.SarQuestion{
		Id: pure_utils.NewId(), DeclarationId: declarationId, Kind: models.SarQuestionKindQuestion,
		Paths: paths, Text: d.Text, Status: models.SarQuestionStatusOpen,
	}
	if d.Blocking {
		q.Severity = models.SarQuestionSeverityBlocking
	}
	if len(opts) > 0 {
		raw, err := marshalOptions(opts)
		if err != nil {
			return models.SarQuestion{}, false
		}
		q.Options = raw
	}
	return q, true
}

// optionWritesCleanly dry-runs an option on a copy of the document, the way
// choosing it will write it: clears deleted, fills with the manual origin over
// any value, within the paths of the question, never on a setting or a computed
// field.
func optionWritesCleanly(format core.Format, doc *core.Document, op core.QuestionOption, paths []core.Path) bool {
	spec := format.Spec()
	writable := func(p core.Path) bool {
		if !core.PathAllowed(p, paths) {
			return false
		}
		if node := spec.NodeAt(p.Template()); node != nil {
			switch node.EffectiveNature() {
			case core.NatureSetting, core.NatureComputed:
				return false
			}
		}
		return true
	}
	clone := doc.Clone()
	for _, p := range op.Clear {
		if !writable(p) {
			return false
		}
		delete(clone.Values, p)
	}
	fills := make([]core.Fill, len(op.Fills))
	for i, f := range op.Fills {
		if !writable(f.Path) {
			return false
		}
		f.Origin, f.TaskID = core.OriginManual, nil
		fills[i] = f
	}
	res := core.ApplyFills(spec, clone, fills, core.ApplyOptions{
		AllowedPrefixes: paths, Overwrite: core.OverwriteAll,
	})
	return len(res.Rejected) == 0
}

// askBackendQuestions creates the backend questions before the final review (a
// generation job also recomputes first, so that the questions and the review see
// the computed values up to date). It writes the computed values only for a
// generation job: a review job never writes the document.
func (r *jobRun) askBackendQuestions(ctx context.Context) error {
	o := r.o
	r.applyMu.Lock()
	defer r.applyMu.Unlock()
	return o.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		decl, err := o.declarations.GetSarDeclarationForUpdate(ctx, tx, r.declId)
		if err != nil {
			return errors.Wrap(err, "cannot lock declaration")
		}
		if running, err := r.stillRunning(ctx, tx); err != nil {
			return err
		} else if !running {
			return nil
		}
		doc, err := decodeDocument(decl.Document)
		if err != nil {
			return err
		}
		changed := false
		if r.job.Kind != models.SarJobKindReview {
			var res core.ApplyResult
			res, changed = r.computeInto(doc)
			if len(res.Rejected) > 0 || len(res.Conflicts) > 0 {
				utils.LoggerFromContext(ctx).WarnContext(ctx, "sar generation: computed fills not applied",
					"job_id", r.job.Id, "rejected", len(res.Rejected), "conflicts", len(res.Conflicts),
					"first_rejected", firstRejected(res))
			}
		}
		all, err := o.generation.ListSarQuestions(ctx, tx, r.declId, "")
		if err != nil {
			return errors.Wrap(err, "cannot list questions")
		}
		qs := r.backendQuestions(doc, all)
		if len(qs) > 0 {
			if err := o.generation.CreateSarQuestions(ctx, tx, qs); err != nil {
				return errors.Wrap(err, "cannot create questions")
			}
		}
		if err := o.generation.CloseSarQuestions(ctx, tx, ReplacedByBackend(slices.Concat(all, qs)),
			models.SarQuestionStatusReplaced, nil); err != nil {
			return errors.Wrap(err, "cannot close replaced questions")
		}
		if changed {
			return r.saveDocument(ctx, tx, decl, doc)
		}
		return nil
	})
}
