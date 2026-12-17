package sargen

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

// storeAgentAnalysis stores an analysis drafted by the Case Agent the way the
// orchestrator does at the end of a narrative task.
func storeAgentAnalysis(t *testing.T, uc *Usecase, f *fakes, id uuid.UUID, text string) {
	t.Helper()
	d := f.Repo.Declarations[id]
	doc, err := decodeDocument(d.Document)
	require.NoError(t, err)
	format, err := uc.formatOf(d)
	require.NoError(t, err)
	sc := core.EffectiveStructuredContext(d, doc, format.Spec())
	at := f.Clock.Now().UTC()
	sc.Analysis = models.SarStructuredContextSection{Text: text, DraftText: &text, Origin: "llm", UpdatedAt: &at}
	require.NoError(t, f.Repo.UpdateSarDeclarationNarrative(f.Ctx, nil, id, text, sc, at))
}

func TestStructuredContext_FallbackAndComposition(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	// Fresh SAR exposes structured_context with TRACFIN 23,000 limit and rewrite_supported=false.
	require.NotNil(t, st.StructuredContext)
	assert.False(t, st.StructuredContext.RewriteSupported)
	require.NotNil(t, st.StructuredContext.ComposedMaxLength)
	assert.Equal(t, 23000, *st.StructuredContext.ComposedMaxLength)
	require.NotNil(t, st.StructuredContext.ComposedLength)
	assert.Equal(t, 0, *st.StructuredContext.ComposedLength)

	// Legacy narrative draft hydrates into Analysis with origin=llm, reviewed=false.
	storeAgentAnalysis(t, uc, f, st.Declaration.Id, "Drafted by agent.")
	st, err := uc.GetDeclaration(f.Ctx, st.Declaration.Id)
	require.NoError(t, err)
	assert.Equal(t, "Drafted by agent.", st.StructuredContext.Analysis.Text)
	require.NotNil(t, st.StructuredContext.Analysis.DraftText)
	assert.Equal(t, "Drafted by agent.", *st.StructuredContext.Analysis.DraftText)
	assert.Equal(t, "llm", st.StructuredContext.Analysis.Origin)
	assert.False(t, st.StructuredContext.Analysis.Reviewed)
	assert.False(t, st.StructuredContext.Analysis.HumanValue)

	// Accept Analysis without editing: keeps origin=llm, sets reviewed=true, human_value=true.
	st, err = uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		models.SarContextSectionAnalysis, nil, utils.Ptr(true))
	require.NoError(t, err)
	assert.Equal(t, "llm", st.StructuredContext.Analysis.Origin)
	assert.True(t, st.StructuredContext.Analysis.Reviewed)
	assert.True(t, st.StructuredContext.Analysis.HumanValue)
	assert.Equal(t, "Drafted by agent.", st.Doc.Values[core.Path("analyse")].Value)
	assert.True(t, st.Doc.Values[core.Path("analyse")].Reviewed)

	// Edit Actions independently: composes both into TRACFIN /ds/analyse.
	st, err = uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		models.SarContextSectionActions, utils.Ptr("Account frozen and KYC requested."), nil)
	require.NoError(t, err)
	assert.Equal(t, "Account frozen and KYC requested.", st.StructuredContext.Actions.Text)
	assert.Equal(t, "manual", st.StructuredContext.Actions.Origin)
	assert.True(t, st.StructuredContext.Actions.Reviewed)
	expectedComposed := "Drafted by agent.\n\nAccount frozen and KYC requested."
	assert.Equal(t, expectedComposed, st.Doc.Values[core.Path("analyse")].Value)
	assert.Equal(t, len([]rune(expectedComposed)), *st.StructuredContext.ComposedLength)

	// Edit Analysis independently: updates Analysis and syncs d.Analysis.
	st, err = uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		models.SarContextSectionAnalysis, utils.Ptr("Suspicious rapid layering."), nil)
	require.NoError(t, err)
	assert.Equal(t, "Suspicious rapid layering.", st.Declaration.Analysis)
	assert.Equal(t, "manual", st.StructuredContext.Analysis.Origin)
	assert.Equal(t, "Suspicious rapid layering.\n\nAccount frozen and KYC requested.",
		st.Doc.Values[core.Path("analyse")].Value)
	assert.Equal(t, "Suspicious rapid layering.\n\nAccount frozen and KYC requested.", st.Declaration.AnalystText())

	// Identical structured save is a no-op and does not bump version.
	stNoop, err := uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		models.SarContextSectionAnalysis, utils.Ptr("Suspicious rapid layering."), nil)
	require.NoError(t, err)
	assert.Equal(t, st.Declaration.Version, stNoop.Declaration.Version)

	// Legacy UpdateAnalysis with extra_info only keeps StructuredContext and Actions intact.
	stExtra, err := uc.UpdateAnalysis(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		"Suspicious rapid layering.", "extra notes")
	require.NoError(t, err)
	assert.Equal(t, "Suspicious rapid layering.\n\nAccount frozen and KYC requested.",
		stExtra.Doc.Values[core.Path("analyse")].Value)

	// Legacy UpdateAnalysis with new analysis recomposes with existing Actions.
	stLegacy, err := uc.UpdateAnalysis(f.Ctx, st.Declaration.Id, stExtra.Declaration.Version,
		"Updated via legacy route.", "extra notes")
	require.NoError(t, err)
	assert.Equal(t, "Updated via legacy route.\n\nAccount frozen and KYC requested.",
		stLegacy.Doc.Values[core.Path("analyse")].Value)
	assert.Equal(t, "Updated via legacy route.", stLegacy.StructuredContext.Analysis.Text)
	assert.Equal(t, "Account frozen and KYC requested.", stLegacy.StructuredContext.Actions.Text)

	// Explicitly clearing Analysis does not resurrect the older NarrativeDraft in AnalystText().
	f.Clock.Advance(time.Minute)
	stCleared, err := uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, stLegacy.Declaration.Version,
		models.SarContextSectionAnalysis, utils.Ptr(""), nil)
	require.NoError(t, err)
	assert.Equal(t, "", stCleared.StructuredContext.Analysis.Text)
	assert.Equal(t, "Account frozen and KYC requested.", stCleared.Declaration.AnalystText())
}

func TestStructuredContext_ExtraInfoSavePreservesHydratedNarrativeDraft(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	// Save Actions first, leaving Analysis empty.
	st, err := uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		models.SarContextSectionActions, utils.Ptr("Account frozen."), nil)
	require.NoError(t, err)

	// Simulate Case Agent drafting a narrative afterward.
	f.Clock.Advance(time.Minute)
	now := f.Clock.Now()
	d := f.Repo.Declarations[st.Declaration.Id]
	d.NarrativeDraft, d.NarrativeDraftedAt = "Drafted analysis.", &now
	f.Repo.Declarations[st.Declaration.Id] = d

	// Saving extra_info alone via legacy UpdateAnalysis preserves both draft and Actions.
	stExtra, err := uc.UpdateAnalysis(f.Ctx, st.Declaration.Id, st.Declaration.Version, "", "more context")
	require.NoError(t, err)
	assert.Equal(t, "Drafted analysis.\n\nAccount frozen.", stExtra.Doc.Values[core.Path("analyse")].Value)
}

func TestStructuredContext_MixedProvenanceAndMarkReviewedSync(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	// Unreviewed LLM draft + manual Actions must keep LLM provenance (not human-confirmed yet).
	storeAgentAnalysis(t, uc, f, st.Declaration.Id, "Drafted by agent.")
	st, err := uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		models.SarContextSectionActions, utils.Ptr("Account frozen."), nil)
	require.NoError(t, err)
	leaf := st.Doc.Values[core.Path("analyse")]
	assert.Equal(t, core.OriginLLM, leaf.Origin)
	assert.False(t, leaf.Reviewed)
	assert.False(t, st.StructuredContext.Analysis.Reviewed)
	assert.False(t, st.StructuredContext.Analysis.HumanValue)

	// MarkReviewed on the analyst leaf syncs StructuredContext.Analysis.Reviewed.
	st, err = uc.MarkReviewed(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.Path{"analyse"})
	require.NoError(t, err)
	assert.True(t, st.Doc.Values[core.Path("analyse")].Reviewed)
	assert.True(t, st.StructuredContext.Analysis.Reviewed)
	assert.True(t, st.StructuredContext.Analysis.HumanValue)

	// A later edit to Actions preserves the review of the unchanged Analysis.
	st, err = uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		models.SarContextSectionActions, utils.Ptr("Account frozen and SAR prepared."), nil)
	require.NoError(t, err)
	assert.True(t, st.Doc.Values[core.Path("analyse")].Reviewed)
	assert.True(t, st.StructuredContext.Analysis.Reviewed)
}

func TestStructuredContext_ValidationAndGuards(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	t.Run("rejects unknown section", func(t *testing.T) {
		_, err := uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
			"other", utils.Ptr("hi"), nil)
		requireSarCode(t, err, models.SarCodeInvalidRequest)
	})

	t.Run("rejects empty update without text or accept=true", func(t *testing.T) {
		_, err := uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
			models.SarContextSectionAnalysis, nil, nil)
		requireSarCode(t, err, models.SarCodeInvalidRequest)

		_, err = uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
			models.SarContextSectionAnalysis, nil, utils.Ptr(false))
		requireSarCode(t, err, models.SarCodeInvalidRequest)
	})

	t.Run("rejects composed text exceeding format limit", func(t *testing.T) {
		st2, err := uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
			models.SarContextSectionAnalysis, utils.Ptr(strings.Repeat("a", 20000)), nil)
		require.NoError(t, err)

		_, err = uc.UpdateStructuredContext(f.Ctx, st2.Declaration.Id, st2.Declaration.Version,
			models.SarContextSectionActions, utils.Ptr(strings.Repeat("b", 3001)), nil)
		requireSarCode(t, err, models.SarCodeInvalidField)
		st = st2
	})

	t.Run("rejects stale version", func(t *testing.T) {
		_, err := uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version-1,
			models.SarContextSectionActions, utils.Ptr("action"), nil)
		require.ErrorIs(t, err, models.ErrSarVersionConflict)
	})

	t.Run("rejects outside pending with sar_locked", func(t *testing.T) {
		_, err := uc.Transition(f.Ctx, st.Declaration.Id, st.Declaration.Version, models.SarActionSendForReview, "")
		require.NoError(t, err)

		_, err = uc.UpdateStructuredContext(f.Ctx, st.Declaration.Id, st.Declaration.Version,
			models.SarContextSectionActions, utils.Ptr("action"), nil)
		requireSarCode(t, err, models.SarCodeLocked)
	})
}
