package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen"
)

func TestHandleDataModelMappings(t *testing.T) {
	kind := "natural_person"
	f := &fakeSarGenerationUsecase{Mappings: []sargen.MappingTable{
		{Table: "customers", ItemKind: kind, Customized: true, Fields: []sargen.MappingField{{Field: "email", ItemKind: kind, FactPath: "contact_details.email"}}},
		{Table: "events"},
	}}
	r := newSarTestRouter(t, f)

	w := doSarRequest(r, http.MethodGet, "/sar-data-model-mappings", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	tables := sarHTTPDecode(t, w)["tables"].([]any)
	require.Len(t, tables, 2)
	customers := tables[0].(map[string]any)
	assert.Equal(t, "natural_person", customers["item_kind"])
	assert.Equal(t, true, customers["customized"])
	assert.Equal(t, "contact_details.email", customers["fields"].([]any)[0].(map[string]any)["fact_path"])
	events := tables[1].(map[string]any)
	assert.Nil(t, events["item_kind"])
	assert.Equal(t, []any{}, events["fields"])

	w = doSarRequest(r, http.MethodPut, "/sar-data-model-mappings", map[string]any{"tables": []map[string]any{{
		"table": "customers", "item_kind": "natural_person",
		"fields": []map[string]any{{"field": "email", "item_kind": "natural_person", "fact_path": "contact_details.email"}},
	}, {"table": "events", "item_kind": nil, "fields": []any{}}}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	put := f.Called("PutDataModelMappings")
	require.Len(t, put, 1)
	sent := put[0].Args[0].([]sargen.MappingTable)
	require.Len(t, sent, 2)
	assert.Equal(t, "natural_person", sent[0].ItemKind)
	assert.Equal(t, []sargen.MappingField{{Field: "email", ItemKind: "natural_person", FactPath: "contact_details.email"}}, sent[0].Fields)
	assert.Empty(t, sent[1].ItemKind)

	w = doSarRequest(r, http.MethodDelete, "/sar-data-model-mappings/customers", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "customers", f.Called("DeleteDataModelMapping")[0].Args[0])

	f.Fail("PutDataModelMappings", models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "unknown table x"))
	w = doSarRequest(r, http.MethodPut, "/sar-data-model-mappings", map[string]any{"tables": []map[string]any{{"table": "x", "fields": []any{}}}})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}
