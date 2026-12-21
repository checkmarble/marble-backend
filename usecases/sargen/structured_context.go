package sargen

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// UpdateStructuredContext edits or accepts one section (analysis or actions)
// of a declaration's Structured context under an optimistic lock, composes the
// regulator's Format narrative field (e.g. TRACFIN /ds/analyse), and validates
// against the Format length limit.
func (uc *Usecase) UpdateStructuredContext(
	ctx context.Context, id uuid.UUID, version int,
	section models.SarStructuredContextSectionKey, text *string, accept *bool,
) (core.DeclarationState, error) {
	if section != models.SarContextSectionAnalysis && section != models.SarContextSectionActions {
		return core.DeclarationState{}, models.NewSarErrorf(
			models.BadParameterError, models.SarCodeInvalidRequest, "unknown structured context section: %s", section)
	}
	if text == nil && (accept == nil || !*accept) {
		return core.DeclarationState{}, models.NewSarError(
			models.BadParameterError, models.SarCodeInvalidRequest, "either text or accept=true must be provided")
	}

	return uc.editDeclaration(ctx, id, version, func(e *declarationEdit) error {
		spec := e.Format.Spec()
		if !spec.HasContextSection(section) {
			return models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
				"the format %s has no %s section", e.Format.Key(), section)
		}
		sc := e.effectiveContext()
		maxLen := core.StructuredContextLimits(spec)
		now := uc.now().UTC().Truncate(time.Microsecond)

		target := &sc.Analysis
		if section == models.SarContextSectionActions {
			target = &sc.Actions
		}
		sectionChanged := false
		if text != nil {
			if present := utf8.RuneCountInString(*text); maxLen != nil && present > *maxLen {
				return NewIssuesError(models.SarCodeInvalidField, []core.Issue{maxLengthIssue(
					core.Path("structured_context."+string(section)), "must be", *maxLen, present)})
			}
			if target.Text != *text || target.Origin != string(core.OriginManual) || !target.Reviewed {
				target.Text = *text
				target.Origin = string(core.OriginManual)
				target.Reviewed = true
				target.UpdatedAt = &now
				sectionChanged = true
			}
		}
		if accept != nil && *accept && !target.Reviewed {
			target.Reviewed = true
			target.UpdatedAt = &now
			sectionChanged = true
		}

		// Compose into the format's analyst leaf and validate against its limits.
		composed := core.ComposeStructuredContext(sc.Analysis.Text, sc.Actions.Text)
		if present := utf8.RuneCountInString(composed); maxLen != nil && present > *maxLen {
			leafPath, _ := spec.AnalystLeaf()
			return NewIssuesError(models.SarCodeInvalidField, []core.Issue{maxLengthIssue(
				cmp.Or(leafPath, core.Path("structured_context")), "composed context must be", *maxLen, present)})
		}

		beforeDoc, err := json.Marshal(e.Doc)
		if err != nil {
			return errors.Wrap(err, "cannot encode declaration document")
		}
		if err := applyComposedContextToDocument(spec, e.Doc, sc, composed); err != nil {
			return err
		}
		afterDoc, err := json.Marshal(e.Doc)
		if err != nil {
			return errors.Wrap(err, "cannot encode declaration document")
		}

		nextAnalysis := e.Analysis
		if section == models.SarContextSectionAnalysis && text != nil {
			nextAnalysis = sc.Analysis.Text
		}
		// The effective context is stored only along with a change: a no-op
		// edit of a legacy declaration keeps it without a stored context.
		if sectionChanged || nextAnalysis != e.Analysis || !bytes.Equal(afterDoc, beforeDoc) {
			e.Analysis = nextAnalysis
			e.StructuredContext = &sc
		}
		return nil
	})
}

func maxLengthIssue(path core.Path, what string, maxLen, present int) core.Issue {
	return core.Issue{
		Path:     path,
		Code:     core.CodeMaxLength,
		Severity: core.SeverityBlocking,
		Message:  fmt.Sprintf("%s at most %d characters", what, maxLen),
		Params:   core.Params("max", strconv.Itoa(maxLen), "present", strconv.Itoa(present), "unit", "characters"),
	}
}

func applyComposedContextToDocument(
	spec *core.Spec, doc *core.Document, sc models.SarStructuredContext, composed string,
) error {
	path, err := spec.AnalystLeaf()
	if err != nil {
		return err
	}
	if path == "" {
		return nil
	}

	origin := core.OriginManual
	analysisHasText := strings.TrimSpace(sc.Analysis.Text) != ""
	actionsHasText := strings.TrimSpace(sc.Actions.Text) != ""
	if (analysisHasText && sc.Analysis.Origin == string(core.OriginLLM)) ||
		(actionsHasText && sc.Actions.Origin == string(core.OriginLLM)) {
		origin = core.OriginLLM
	}

	res := core.ApplyFills(spec, doc, []core.Fill{{
		Path: path, Value: composed, Origin: core.OriginManual,
	}}, core.ApplyOptions{Overwrite: core.OverwriteAll})
	if len(res.Rejected) > 0 {
		return issuesToError(pure_utils.Map(res.Rejected, func(r core.Rejected) core.Issue { return r.Issue }))
	}

	if v, ok := doc.Values[path]; ok && composed != "" {
		allReviewed := (!analysisHasText || sc.Analysis.Reviewed || sc.Analysis.Origin == string(core.OriginManual)) &&
			(!actionsHasText || sc.Actions.Reviewed || sc.Actions.Origin == string(core.OriginManual))
		v.Origin = origin
		v.Reviewed = allReviewed
		doc.Values[path] = v
	}
	return nil
}
