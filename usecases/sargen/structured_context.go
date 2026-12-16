package sargen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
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

	exec := uc.executorFactory.NewExecutor()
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
		beforeDoc, err := json.Marshal(doc)
		if err != nil {
			return errors.Wrap(err, "cannot encode declaration document")
		}
		spec := format.Spec()
		sc := core.EffectiveStructuredContext(d, doc, spec)
		maxLen := core.StructuredContextLimits(spec)
		now := uc.now().UTC().Truncate(time.Microsecond)

		target := &sc.Analysis
		if section == models.SarContextSectionActions {
			target = &sc.Actions
		}
		sectionChanged := false
		if text != nil {
			if present := utf8.RuneCountInString(*text); maxLen != nil && present > *maxLen {
				return NewIssuesError(models.SarCodeInvalidField, []core.Issue{{
					Path:     core.Path("structured_context." + string(section)),
					Code:     "max_length",
					Severity: core.SeverityBlocking,
					Message:  fmt.Sprintf("must be at most %d characters", *maxLen),
					Params:   core.Params("max", fmt.Sprintf("%d", *maxLen), "present", fmt.Sprintf("%d", present), "unit", "characters"),
				}})
			}
			if target.Text != *text || target.Origin != string(core.OriginManual) || !target.Reviewed {
				target.Text = *text
				target.Origin = string(core.OriginManual)
				target.Reviewed = true
				target.UpdatedAt = &now
				sectionChanged = true
			}
		}
		if accept != nil && *accept {
			if !target.Reviewed {
				target.Reviewed = true
				target.UpdatedAt = &now
				sectionChanged = true
			}
		}

		// Compose into the format's analyst leaf and validate against its limits.
		composed := core.ComposeStructuredContext(sc.Analysis.Text, sc.Actions.Text)
		if present := utf8.RuneCountInString(composed); maxLen != nil && present > *maxLen {
			leafPath, _ := spec.AnalystLeaf()
			if leafPath == "" {
				leafPath = "structured_context"
			}
			return NewIssuesError(models.SarCodeInvalidField, []core.Issue{{
				Path:     leafPath,
				Code:     "max_length",
				Severity: core.SeverityBlocking,
				Message:  fmt.Sprintf("composed context must be at most %d characters", *maxLen),
				Params:   core.Params("max", fmt.Sprintf("%d", *maxLen), "present", fmt.Sprintf("%d", present), "unit", "characters"),
			}})
		}

		if err := applyComposedContextToDocument(spec, doc, sc, composed); err != nil {
			return err
		}

		nextAnalysis := d.Analysis
		if section == models.SarContextSectionAnalysis && text != nil {
			nextAnalysis = sc.Analysis.Text
		}

		afterDoc, err := json.Marshal(doc)
		if err != nil {
			return errors.Wrap(err, "cannot encode declaration document")
		}
		docChanged := !bytes.Equal(afterDoc, beforeDoc)
		if docChanged || sectionChanged || nextAnalysis != d.Analysis {
			newVersion, err := uc.repository.UpdateSarDeclarationStructuredContext(
				ctx, tx, id, version, afterDoc, nextAnalysis, d.ExtraInfo, &sc)
			if err != nil {
				return err
			}
			d.Document = afterDoc
			d.Analysis = nextAnalysis
			d.StructuredContext = &sc
			d.Version = newVersion
		}

		state, err = uc.buildState(ctx, tx, d)
		return err
	})
	if err != nil {
		return core.DeclarationState{}, err
	}
	return state, nil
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
	if (analysisHasText || actionsHasText) &&
		(!analysisHasText || sc.Analysis.Origin == string(core.OriginLLM)) &&
		(!actionsHasText || sc.Actions.Origin == string(core.OriginLLM)) {
		origin = core.OriginLLM
	}

	res := core.ApplyFills(spec, doc, []core.Fill{{
		Path: path, Value: composed, Origin: core.OriginManual,
	}}, core.ApplyOptions{Overwrite: core.OverwriteAll})
	if len(res.Rejected) > 0 {
		issues := make([]core.Issue, 0, len(res.Rejected))
		for _, r := range res.Rejected {
			issues = append(issues, r.Issue)
		}
		return issuesToError(issues)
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
