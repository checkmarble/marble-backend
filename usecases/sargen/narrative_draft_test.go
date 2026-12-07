package sargen

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The drafted narrative stays in the analyst field while the analysis is empty,
// and the analyst's own text replaces it as soon as there is one.
func TestUpdateAnalysis_KeepsTheDraftedNarrative(t *testing.T) {
	uc, f := newTestUsecase(t)
	declId := createFresh(t, uc, f).Declaration.Id

	d := f.Repo.Declarations[declId]
	now := time.Now()
	d.NarrativeDraft, d.NarrativeDraftedAt = "Récit rédigé.", &now
	f.Repo.Declarations[declId] = d
	st, err := uc.UpdateAnalysis(f.Ctx, declId, d.Version, "", "info")
	require.NoError(t, err)
	leaf, err := analystLeaf(st.Format.Spec())
	require.NoError(t, err)
	assert.Equal(t, "Récit rédigé.", st.Doc.Values[leaf].Value, "saving the extra info keeps the draft")
	assert.Equal(t, "Récit rédigé.", st.Declaration.NarrativeDraft)

	st, err = uc.UpdateAnalysis(f.Ctx, declId, st.Declaration.Version, "Mon analyse.", "info")
	require.NoError(t, err)
	assert.Equal(t, "Mon analyse.", st.Doc.Values[leaf].Value)
	assert.Equal(t, "Récit rédigé.", st.Declaration.NarrativeDraft, "the draft is kept on the declaration")

	st, err = uc.UpdateAnalysis(f.Ctx, declId, st.Declaration.Version, "", "info")
	require.NoError(t, err)
	assert.Equal(t, "Récit rédigé.", st.Doc.Values[leaf].Value, "clearing the analysis gives the draft back")
}
