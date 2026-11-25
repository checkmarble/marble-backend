package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// sarTestIssuesErr stands for a refused write as the usecase returns it: a
// BadParameterError exposing its issues.
type sarTestIssuesErr struct{ issues []core.Issue }

func (e sarTestIssuesErr) Error() string                { return "le champ est trop long" }
func (e sarTestIssuesErr) Unwrap() error                { return models.BadParameterError }
func (e sarTestIssuesErr) SarIssues() []core.Issue      { return e.issues }
func (e sarTestIssuesErr) SarCode() models.SarErrorCode { return models.SarCodeInvalidField }

// a refused write is a 400 with details.issues, the same
// shape as PUT /sar-format-settings, and a clean English message.
func TestHandleRefusedWrites_ReturnStructuredIssues(t *testing.T) {
	issue := core.Issue{
		Path: "declarant.coordonnees.nom", Code: "max_length", Severity: core.SeverityBlocking,
		Message: "50 caractères au maximum (5000 saisis)",
	}

	t.Run("field write", func(t *testing.T) {
		id := uuid.New()
		f := &fakeSarGenerationUsecase{}
		f.Fail("UpdateFields", sarTestIssuesErr{issues: []core.Issue{issue}})
		r := newSarTestRouter(t, f)

		w := doSarRequest(r, http.MethodPatch, "/sar-declarations/"+id.String()+"/fields",
			map[string]any{"version": 3, "fields": []map[string]string{{"path": "declarant.coordonnees.nom", "value": "x"}}})

		assertSarStructuredRefusal(t, w, issue)
	})

	t.Run("analysis write", func(t *testing.T) {
		id := uuid.New()
		f := &fakeSarGenerationUsecase{}
		f.Fail("UpdateAnalysis", sarTestIssuesErr{issues: []core.Issue{issue}})
		r := newSarTestRouter(t, f)

		w := doSarRequest(r, http.MethodPut, "/sar-declarations/"+id.String()+"/analysis",
			map[string]any{"version": 3, "analysis": "x"})

		assertSarStructuredRefusal(t, w, issue)
	})
}

// assertSarStructuredRefusal checks a 400 carrying details.issues and a clean
// message (no transaction wrapper).
func assertSarStructuredRefusal(t *testing.T, w *httptest.ResponseRecorder, issue core.Issue) {
	t.Helper()
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	body := sarHTTPDecode(t, w)
	msg, _ := body["message"].(string)
	assert.NotEmpty(t, msg)
	assert.NotContains(t, msg, "Error executing transaction")

	details, ok := body["details"].(map[string]any)
	require.True(t, ok, "a refused write must carry details, body: %s", w.Body.String())
	raw, ok := details["issues"].([]any)
	require.True(t, ok, "details.issues must be an array, body: %s", w.Body.String())
	require.Len(t, raw, 1)
	got, ok := raw[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, string(issue.Path), got["path"])
	assert.Equal(t, issue.Code, got["code"])
	assert.Equal(t, issue.Message, got["message"])
}

// extra_info is bounded at 10000 characters: above is a
// 400 that never reaches the usecase, at the limit it is accepted.
func TestHandleUpdateSarAnalysis_ExtraInfoBounded(t *testing.T) {
	id := uuid.New()
	caseId := uuid.New()

	t.Run("above the limit refused", func(t *testing.T) {
		f := &fakeSarGenerationUsecase{State: sarHTTPState(id, caseId)}
		r := newSarTestRouter(t, f)

		w := doSarRequest(r, http.MethodPut, "/sar-declarations/"+id.String()+"/analysis",
			map[string]any{"version": 3, "analysis": "analyse", "extra_info": strings.Repeat("x", 10001)})

		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Empty(t, f.Called("UpdateAnalysis"), "the usecase must not be reached")
	})

	t.Run("at the limit accepted", func(t *testing.T) {
		f := &fakeSarGenerationUsecase{State: sarHTTPState(id, caseId)}
		r := newSarTestRouter(t, f)

		w := doSarRequest(r, http.MethodPut, "/sar-declarations/"+id.String()+"/analysis",
			map[string]any{"version": 3, "analysis": "analyse", "extra_info": strings.Repeat("x", 10000)})

		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Len(t, f.Called("UpdateAnalysis"), 1)
	})
}

// The real IssuesError of the usecase goes through the handler.
func TestHandleRefusedWrites_RealIssuesError(t *testing.T) {
	id := uuid.New()
	f := &fakeSarGenerationUsecase{}
	f.Fail("UpdateFields", errors.Wrap(sargen.NewIssuesError(models.SarCodeInvalidField, []core.Issue{{
		Path: "declarant.coordonnees.nom", Code: "max_length", Severity: core.SeverityBlocking, Message: "trop long",
	}}), "Error executing transaction"))
	r := newSarTestRouter(t, f)

	w := doSarRequest(r, http.MethodPatch, "/sar-declarations/"+id.String()+"/fields",
		map[string]any{"version": 3, "fields": []map[string]string{{"path": "declarant.coordonnees.nom", "value": "x"}}})

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	body := sarHTTPDecode(t, w)
	assert.Equal(t, "declarant.coordonnees.nom: trop long", body["message"])
	details := body["details"].(map[string]any)
	assert.Len(t, details["issues"], 1)
}

func TestHandleAddSarItem_RefusalWithIssues(t *testing.T) {
	id := uuid.New()
	f := &fakeSarGenerationUsecase{}
	f.Fail("AddItem", sarTestIssuesErr{issues: []core.Issue{{Path: "a", Code: "c", Message: "m"}}})
	r := newSarTestRouter(t, f)

	w := doSarRequest(r, http.MethodPost, "/sar-declarations/"+id.String()+"/items",
		map[string]any{"version": 3, "container": "operations.operation"})

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, sarHTTPDecode(t, w), "details")
}

// The export refusal is a clean English message (no transaction prefix) with the
// blocking issues in details.issues.
func TestHandleExport_RefusalMessageLocked(t *testing.T) {
	id := uuid.New()
	f := &fakeSarGenerationUsecase{}
	f.Fail("Export", errors.Wrap(sargen.NewIssuesErrorWithMessage(models.SarCodeExportBlocked,
		"export is impossible: blocking issues remain",
		[]core.Issue{{Path: "a.b", Code: "c", Severity: core.SeverityBlocking, Message: "m"}}),
		"Error executing transaction"))
	r := newSarTestRouter(t, f)

	w := doSarRequest(r, http.MethodPost, "/sar-declarations/"+id.String()+"/exports", map[string]any{"version": 3})

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	body := sarHTTPDecode(t, w)
	assert.Equal(t, "export is impossible: blocking issues remain: a.b: m", body["message"])
	assert.NotContains(t, body["message"], "Error executing transaction")
	issues := body["details"].(map[string]any)["issues"].([]any)
	require.Len(t, issues, 1)
	issue := issues[0].(map[string]any)
	assert.Equal(t, "a.b", issue["path"])
	assert.Equal(t, "c", issue["code"])
	assert.Equal(t, "m", issue["message"])
	assert.Contains(t, issue, "severity")
}

func TestHandleUpdateSarAnalysis_ExtraInfoCountsCharacters(t *testing.T) {
	id := uuid.New()
	f := &fakeSarGenerationUsecase{State: sarHTTPState(id, uuid.New())}
	r := newSarTestRouter(t, f)

	// 10000 multi-byte characters (20000 bytes) are accepted.
	w := doSarRequest(r, http.MethodPut, "/sar-declarations/"+id.String()+"/analysis",
		map[string]any{"version": 3, "analysis": "a", "extra_info": strings.Repeat("é", 10000)})
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = doSarRequest(r, http.MethodPut, "/sar-declarations/"+id.String()+"/analysis",
		map[string]any{"version": 3, "analysis": "a", "extra_info": strings.Repeat("é", 10001)})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}
