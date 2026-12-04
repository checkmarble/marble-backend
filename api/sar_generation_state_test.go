package api

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen"
)

// The generation state of a declaration and the readiness of the settings, as
// the API exposes them.

// sarJSONStrings returns the JSON array under key as strings; the key must exist.
func sarJSONStrings(t *testing.T, body map[string]any, key string) []string {
	t.Helper()
	raw, ok := body[key]
	require.True(t, ok, "response must expose %q", key)
	list, ok := raw.([]any)
	require.True(t, ok, "%q must be an array, got %T", key, raw)
	out := make([]string, 0, len(list))
	for _, v := range list {
		s, ok := v.(string)
		require.True(t, ok, "%q items must be strings, got %T", key, v)
		out = append(out, s)
	}
	return out
}

// sarCompleteSettingsValues fills every required TRACFIN setting.
func sarCompleteSettingsValues() map[string]string {
	return map[string]string{
		"organisme.libelle":              "Banque Exemple SA",
		"organisme.numIdPro":             "123456789",
		"organisme.profession":           "TPI1",
		"organisme.adresse.codePostal":   "75002",
		"organisme.adresse.nomVoie":      "Rue de la Paix",
		"organisme.adresse.pays":         "FR",
		"organisme.adresse.tel":          "+33 1 40 00 00 00",
		"organisme.adresse.ville":        "Paris",
		"declarant.coordonnees.nom":      "Dupont",
		"declarant.coordonnees.prenom":   "Jean",
		"declarant.coordonnees.tel":      "+33 1 23 45 67 89",
		"declarant.coordonnees.courriel": "jean.dupont@banque.fr",
	}
}

// ---- P1: generation on the declaration state ----

// A never generated declaration exposes generation: null.
func TestHandleGetSarDeclaration_GenerationNullWhenNeverGenerated(t *testing.T) {
	id := uuid.New()
	f := &fakeSarGenerationUsecase{State: sarHTTPState(id, uuid.New())}
	r := newSarTestRouter(t, f)

	w := doSarRequest(r, http.MethodGet, "/sar-declarations/"+id.String(), nil)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := sarHTTPDecode(t, w)
	require.Contains(t, body, "generation", "the state must expose generation")
	assert.Nil(t, body["generation"])
}

// ---- P2: completeness of the organization settings ----

// GET exposes the missing required paths and complete.
func TestHandleGetSarOrgSettings_ExposesMissingAndComplete(t *testing.T) {
	t.Run("empty settings are incomplete", func(t *testing.T) {
		f := &fakeSarGenerationUsecase{}
		r := newSarTestRouter(t, f)

		w := doSarRequest(r, http.MethodGet, "/sar-format-settings/tracfin", nil)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		body := sarHTTPDecode(t, w)
		assert.Equal(t, false, body["complete"])
		missing := sarJSONStrings(t, body, "missing")
		assert.Contains(t, missing, "organisme.libelle")
		assert.Contains(t, missing, "declarant.coordonnees.tel")
	})

	t.Run("all required settings set is complete", func(t *testing.T) {
		f := &fakeSarGenerationUsecase{Settings: models.SarOrgFormatSettings{
			FormatFamily: "tracfin", Values: sarCompleteSettingsValues(),
		}}
		r := newSarTestRouter(t, f)

		w := doSarRequest(r, http.MethodGet, "/sar-format-settings/tracfin", nil)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		body := sarHTTPDecode(t, w)
		assert.Equal(t, true, body["complete"])
		assert.Empty(t, sarJSONStrings(t, body, "missing"))
	})
}

// PUT returns the same completeness of the values it stores.
func TestHandlePutSarOrgSettings_ExposesMissingAndComplete(t *testing.T) {
	t.Run("partial values are incomplete", func(t *testing.T) {
		partial := map[string]string{"declarant.coordonnees.nom": "Dupont"}
		f := &fakeSarGenerationUsecase{Settings: models.SarOrgFormatSettings{
			FormatFamily: "tracfin", Values: partial,
		}}
		r := newSarTestRouter(t, f)

		w := doSarRequest(r, http.MethodPut, "/sar-format-settings/tracfin", map[string]any{"values": partial})

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		body := sarHTTPDecode(t, w)
		assert.Equal(t, false, body["complete"])
		assert.Contains(t, sarJSONStrings(t, body, "missing"), "organisme.libelle")
	})

	t.Run("complete values are complete", func(t *testing.T) {
		full := sarCompleteSettingsValues()
		f := &fakeSarGenerationUsecase{Settings: models.SarOrgFormatSettings{
			FormatFamily: "tracfin", Values: full,
		}}
		r := newSarTestRouter(t, f)

		w := doSarRequest(r, http.MethodPut, "/sar-format-settings/tracfin", map[string]any{"values": full})

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		body := sarHTTPDecode(t, w)
		assert.Equal(t, true, body["complete"])
		assert.Empty(t, sarJSONStrings(t, body, "missing"))
	})
}

func TestHandleGetSarDeclaration_GenerationExposed(t *testing.T) {
	id := uuid.New()
	jobId := uuid.New()
	t.Run("failed with public error", func(t *testing.T) {
		st := sarHTTPState(id, uuid.New())
		st.Generation = &sargen.GenerationState{Status: models.SarJobStatusFailed, JobId: jobId, Error: "the generation stopped responding"}
		r := newSarTestRouter(t, &fakeSarGenerationUsecase{State: st})

		body := sarHTTPDecode(t, doSarRequest(r, http.MethodGet, "/sar-declarations/"+id.String(), nil))

		gen, ok := body["generation"].(map[string]any)
		require.True(t, ok, "generation must be an object")
		assert.Equal(t, "failed", gen["status"])
		assert.Equal(t, jobId.String(), gen["job_id"])
		assert.Equal(t, "the generation stopped responding", gen["error"])
		assert.Nil(t, body["active_job_id"])
		assert.Equal(t, false, body["selection_frozen"])
	})
	t.Run("no error is null", func(t *testing.T) {
		st := sarHTTPState(id, uuid.New())
		st.Generation = &sargen.GenerationState{Status: models.SarJobStatusDone, JobId: jobId}
		r := newSarTestRouter(t, &fakeSarGenerationUsecase{State: st})

		body := sarHTTPDecode(t, doSarRequest(r, http.MethodGet, "/sar-declarations/"+id.String(), nil))

		gen := body["generation"].(map[string]any)
		assert.Contains(t, gen, "error")
		assert.Nil(t, gen["error"])
	})
}

func TestHandleGetSarDeclaration_SelectionFrozenExposed(t *testing.T) {
	id := uuid.New()
	st := sarHTTPState(id, uuid.New())
	st.Generation = &sargen.GenerationState{Status: models.SarJobStatusDone, JobId: uuid.New()}
	st.SelectionFrozen = true
	r := newSarTestRouter(t, &fakeSarGenerationUsecase{State: st})

	body := sarHTTPDecode(t, doSarRequest(r, http.MethodGet, "/sar-declarations/"+id.String(), nil))

	assert.Equal(t, true, body["selection_frozen"])
}
