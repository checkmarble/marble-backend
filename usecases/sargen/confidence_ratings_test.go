package sargen

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

func TestConfidenceRatings_AnalystAndValidatorWithoutVersionBump(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	exp, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err)

	st, err := uc.GetDeclaration(f.Ctx, d.Id)
	require.NoError(t, err)
	require.NotEmpty(t, st.RatingSections)
	firstSection := st.RatingSections[0].Key

	// Analyst rates in Pending: does not bump version.
	st, err = uc.PutConfidenceRating(f.Ctx, d.Id, firstSection, models.SarConfidenceHigh, nil)
	require.NoError(t, err)
	assert.Equal(t, d.Version, st.Declaration.Version, "ratings never bump version")
	require.Len(t, st.ConfidenceRatings, 1)
	assert.Equal(t, models.SarRatingRoleAnalyst, st.ConfidenceRatings[0].Role)
	assert.Equal(t, models.SarConfidenceHigh, st.ConfidenceRatings[0].Rating)

	// Send for review; validator rates in In review without unlocking content or bumping version.
	st, err = uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionSendForReview, "")
	require.NoError(t, err)
	assert.Equal(t, models.SarStatusInReview, st.Declaration.Status)

	st, err = uc.PutConfidenceRating(f.Ctx, d.Id, firstSection, models.SarConfidenceLow, utils.Ptr("Needs source invoice"))
	require.NoError(t, err)
	assert.Equal(t, exp.DeclarationVersion, st.Declaration.Version, "validator rating never bumps version so existing export stays valid")
	docsState, err := uc.ListDocuments(f.Ctx, d.Id)
	require.NoError(t, err)
	assert.False(t, docsState.ExportInvalidated)
	require.Len(t, st.ConfidenceRatings, 2)
	assert.Equal(t, models.SarRatingRoleAnalyst, st.ConfidenceRatings[0].Role)
	assert.Equal(t, models.SarRatingRoleValidator, st.ConfidenceRatings[1].Role)
	assert.Equal(t, models.SarConfidenceLow, st.ConfidenceRatings[1].Rating)
	require.NotNil(t, st.ConfidenceRatings[1].Note)
	assert.Equal(t, "Needs source invoice", *st.ConfidenceRatings[1].Note)
}

func TestConfidenceRatings_ValidationAndLockedStates(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	firstSection := st.RatingSections[0].Key

	invalidCases := []struct {
		name    string
		section string
		rating  models.SarConfidenceLevel
		note    *string
		code    models.SarErrorCode
	}{
		{"low rating without note", firstSection, models.SarConfidenceLow, nil, models.SarCodeRatingsIncomplete},
		{"low rating with blank note", firstSection, models.SarConfidenceLow, utils.Ptr("   "), models.SarCodeRatingsIncomplete},
		{"unknown section", "nonexistent", models.SarConfidenceHigh, nil, models.SarCodeInvalidRequest},
		{"invalid rating value", firstSection, "extreme", nil, models.SarCodeInvalidRequest},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := uc.PutConfidenceRating(f.Ctx, st.Declaration.Id, tc.section, tc.rating, tc.note)
			requireSarCode(t, err, tc.code)
		})
	}

	t.Run("cancelled and filed SARs refuse ratings with sar_locked", func(t *testing.T) {
		_, err := uc.Transition(f.Ctx, st.Declaration.Id, st.Declaration.Version, models.SarActionCancel, "wrong case")
		require.NoError(t, err)

		_, err = uc.PutConfidenceRating(f.Ctx, st.Declaration.Id, firstSection, models.SarConfidenceHigh, nil)
		requireSarCode(t, err, models.SarCodeLocked)

		filedSar, err := uc.CreateDeclaration(f.Ctx, f.CaseId, tracfinFormatKey)
		require.NoError(t, err)
		markDeclarationFiled(t, f, filedSar.Declaration.Id, "REF-FILED")

		_, err = uc.PutConfidenceRating(f.Ctx, filedSar.Declaration.Id, firstSection, models.SarConfidenceHigh, nil)
		requireSarCode(t, err, models.SarCodeLocked)
	})
}

func TestConfidenceRatings_SendForReviewGateWhenEnabled(t *testing.T) {
	uc, f := newTestUsecase(t)
	uc.requireConfidenceRatings = true
	st := createFresh(t, uc, f)

	// Missing ratings -> refused with 409 sar_ratings_incomplete.
	_, err := uc.Transition(f.Ctx, st.Declaration.Id, st.Declaration.Version, models.SarActionSendForReview, "")
	require.ErrorIs(t, err, models.ConflictError)
	requireSarCode(t, err, models.SarCodeRatingsIncomplete)

	// Rate all sections except the last one -> still refused.
	for i := 0; i < len(st.RatingSections)-1; i++ {
		_, err = uc.PutConfidenceRating(f.Ctx, st.Declaration.Id, st.RatingSections[i].Key, models.SarConfidenceHigh, nil)
		require.NoError(t, err)
	}
	_, err = uc.Transition(f.Ctx, st.Declaration.Id, st.Declaration.Version, models.SarActionSendForReview, "")
	requireSarCode(t, err, models.SarCodeRatingsIncomplete)

	// Rate the last section with Low + note -> send-for-review succeeds.
	last := st.RatingSections[len(st.RatingSections)-1]
	_, err = uc.PutConfidenceRating(f.Ctx, st.Declaration.Id, last.Key, models.SarConfidenceLow, utils.Ptr("Pending bank reply"))
	require.NoError(t, err)

	sent, err := uc.Transition(f.Ctx, st.Declaration.Id, st.Declaration.Version, models.SarActionSendForReview, "ready")
	require.NoError(t, err)
	assert.Equal(t, models.SarStatusInReview, sent.Declaration.Status)
}

// Editing a rated section makes its rating outdated: it no longer counts until
// the section is rated again. The other sections keep their rating.
func TestConfidenceRatings_EditedSectionIsOutdated(t *testing.T) {
	uc, f := newTestUsecase(t)
	uc.requireConfidenceRatings = true
	st := createFresh(t, uc, f)
	for _, s := range st.RatingSections {
		_, err := uc.PutConfidenceRating(f.Ctx, st.Declaration.Id, s.Key, models.SarConfidenceHigh, nil)
		require.NoError(t, err)
	}

	st, err := uc.UpdateFields(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		[]core.Fill{{Path: "declarant.coordonnees.nom", Value: "Martin"}})
	require.NoError(t, err)
	var outdated []string
	for _, r := range st.ConfidenceRatings {
		if r.Outdated {
			outdated = append(outdated, r.SectionKey)
		}
	}
	require.Len(t, outdated, 1, "only the edited section")
	_, err = uc.Transition(f.Ctx, st.Declaration.Id, st.Declaration.Version, models.SarActionSendForReview, "")
	requireSarCode(t, err, models.SarCodeRatingsIncomplete)

	st, err = uc.PutConfidenceRating(f.Ctx, st.Declaration.Id, outdated[0], models.SarConfidenceHigh, nil)
	require.NoError(t, err)
	for _, r := range st.ConfidenceRatings {
		assert.False(t, r.Outdated, r.SectionKey)
	}
	_, err = uc.Transition(f.Ctx, st.Declaration.Id, st.Declaration.Version, models.SarActionSendForReview, "")
	require.NoError(t, err)
}
