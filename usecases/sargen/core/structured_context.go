package core

import (
	"cmp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
)

// StructuredContextSectionView is the API view of one Structured context
// section (Analysis or Actions).
type StructuredContextSectionView struct {
	Text       string
	DraftText  *string
	Origin     string // "llm" | "manual"
	Reviewed   bool
	HumanValue bool
	MaxLength  *int
	UpdatedAt  *time.Time
}

// StructuredContextView is the API view of the Structured context. Actions is
// nil when the format has no Actions section.
type StructuredContextView struct {
	Analysis          StructuredContextSectionView
	Actions           *StructuredContextSectionView
	ComposedMaxLength *int
	ComposedLength    *int
	RewriteSupported  bool
}

// ComposeStructuredContext combines Analysis and Actions into the single
// narrative field required by the regulator's format. When Actions is empty
// the Analysis text is preserved verbatim (aside from outer whitespace).
func ComposeStructuredContext(analysis, actions string) string {
	a := strings.TrimSpace(analysis)
	b := strings.TrimSpace(actions)
	switch {
	case a != "" && b != "":
		return a + "\n\n" + b
	case a != "":
		return a
	default:
		return b
	}
}

// EffectiveStructuredContext returns the stored StructuredContext of d, or a
// fallback derived from legacy Analysis / NarrativeDraft / document analyst
// leaf when d.StructuredContext is nil.
func EffectiveStructuredContext(d models.SarDeclaration, doc *Document, spec *Spec) models.SarStructuredContext {
	if d.StructuredContext != nil {
		sc := *d.StructuredContext
		sc.Analysis.Origin = cmp.Or(sc.Analysis.Origin, string(OriginManual))
		sc.Actions.Origin = cmp.Or(sc.Actions.Origin, string(OriginManual))
		// Hydrate draft text if the Case Agent drafted a narrative after creation.
		if d.NarrativeDraft != "" {
			draft := d.NarrativeDraft
			newerDraft := d.NarrativeDraftedAt != nil && (sc.Analysis.UpdatedAt == nil || d.NarrativeDraftedAt.After(*sc.Analysis.UpdatedAt))
			if sc.Analysis.DraftText == nil || newerDraft {
				sc.Analysis.DraftText = &draft
			}
			if strings.TrimSpace(sc.Analysis.Text) == "" && (!sc.Analysis.Reviewed || newerDraft) {
				sc.Analysis.Text = d.NarrativeDraft
				sc.Analysis.Origin = string(OriginLLM)
				sc.Analysis.Reviewed = false
				sc.Analysis.UpdatedAt = d.NarrativeDraftedAt
			}
		}
		return sc
	}

	var leafVal Value
	var hasLeaf bool
	if spec != nil && doc != nil {
		if path, err := spec.AnalystLeaf(); err == nil && path != "" {
			leafVal, hasLeaf = doc.Values[path]
		}
	}

	analysis := models.SarStructuredContextSection{
		DraftText: pure_utils.NilIfZero(d.NarrativeDraft),
		Origin:    string(OriginManual),
	}
	switch {
	case strings.TrimSpace(d.Analysis) != "":
		analysis.Text = d.Analysis
		analysis.Reviewed = true
	case d.NarrativeDraft != "":
		analysis.Text = d.NarrativeDraft
		analysis.Origin = string(OriginLLM)
		analysis.Reviewed = hasLeaf && leafVal.Reviewed
		analysis.UpdatedAt = d.NarrativeDraftedAt
	case hasLeaf && leafVal.Value != "":
		origin := normalizeContextOrigin(string(leafVal.Origin))
		analysis.Text = leafVal.Value
		analysis.Origin = origin
		analysis.Reviewed = leafVal.Reviewed || origin == string(OriginManual)
	}

	return models.SarStructuredContext{
		Analysis: analysis,
		Actions: models.SarStructuredContextSection{
			Origin: string(OriginManual),
		},
	}
}

// AnalysisHumanWritten tells whether the Analysis section holds text the
// analyst wrote (origin manual): the Case Agent never replaces it. Text the
// Case Agent drafted stays its own, even accepted.
func AnalysisHumanWritten(sc models.SarStructuredContext) bool {
	return strings.TrimSpace(sc.Analysis.Text) != "" && normalizeContextOrigin(sc.Analysis.Origin) == string(OriginManual)
}

// StructuredContextLimits returns the composed max length of the format's
// analyst leaf (nil when the format has no max length).
func StructuredContextLimits(spec *Spec) *int {
	if spec == nil {
		return nil
	}
	path, err := spec.AnalystLeaf()
	if err != nil || path == "" {
		return nil
	}
	node := spec.NodeAt(path.Template())
	if node == nil || node.MaxLength <= 0 {
		return nil
	}
	maxLen := node.MaxLength
	return &maxLen
}

// BuildStructuredContextView constructs the DTO-ready view of a declaration's
// Structured context including composed length and limits.
func BuildStructuredContextView(d models.SarDeclaration, doc *Document, spec *Spec) *StructuredContextView {
	sc := EffectiveStructuredContext(d, doc, spec)
	maxLen := StructuredContextLimits(spec)
	hasActions := spec.HasContextSection(models.SarContextSectionActions)
	actionsText := ""
	if hasActions {
		actionsText = sc.Actions.Text
	}
	composed := ComposeStructuredContext(sc.Analysis.Text, actionsText)
	composedLen := utf8.RuneCountInString(composed)

	toView := func(s models.SarStructuredContextSection) StructuredContextSectionView {
		origin := normalizeContextOrigin(s.Origin)
		return StructuredContextSectionView{
			Text:       s.Text,
			DraftText:  s.DraftText,
			Origin:     origin,
			Reviewed:   s.Reviewed,
			HumanValue: origin == string(OriginManual) || s.Reviewed,
			MaxLength:  maxLen,
			UpdatedAt:  s.UpdatedAt,
		}
	}

	var actions *StructuredContextSectionView
	if hasActions {
		view := toView(sc.Actions)
		actions = &view
	}
	return &StructuredContextView{
		Analysis:          toView(sc.Analysis),
		Actions:           actions,
		ComposedMaxLength: maxLen,
		ComposedLength:    &composedLen,
		RewriteSupported:  false,
	}
}

func normalizeContextOrigin(origin string) string {
	if origin == string(OriginLLM) {
		return string(OriginLLM)
	}
	return string(OriginManual)
}
