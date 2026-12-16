package continuous_screening

import (
	"encoding/json"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/stretchr/testify/assert"
)

func TestCheckQueriesFromSearchInput(t *testing.T) {
	person := models.OpenSanctionsCheckQuery{
		Type:    "Person",
		Filters: models.OpenSanctionsFilter{"name": {"Jane Doe", "J. Doe"}, "birthDate": {"1980-01-01"}},
	}
	company := models.OpenSanctionsCheckQuery{
		Type:    "Company",
		Filters: models.OpenSanctionsFilter{"name": {"Jane Doe", "J. Doe"}, "birthDate": {"1980-01-01"}},
	}

	tests := []struct {
		name        string
		searchInput string
		expected    []models.OpenSanctionsCheckQuery
		wantErr     string
	}{
		{
			// LexisNexis sends the same search once per topic, then once for the custom datasets.
			name: "merges queries that only differ by their filters and params",
			searchInput: `{"queries": {
				"a": {"schema": "Person", "properties": {"name": ["Jane Doe", "J. Doe"], "birthDate": ["1980-01-01"]},
					"filters": {"topics": [["sanctions"]]}, "params": {"include_datasets": ["lexisnexis"]}},
				"b": {"schema": "Person", "properties": {"birthDate": ["1980-01-01"], "name": ["Jane Doe", "J. Doe"]},
					"filters": {"topics": [["pep"]]}, "params": {"include_datasets": ["lexisnexis"]}},
				"c": {"schema": "Person", "properties": {"name": ["Jane Doe", "J. Doe"], "birthDate": ["1980-01-01"]},
					"filters": null, "params": {"include_datasets": ["custom_list"]}}
			}}`,
			expected: []models.OpenSanctionsCheckQuery{person},
		},
		{
			name: "keeps queries with a different schema",
			searchInput: `{"queries": {
				"a": {"schema": "Person", "properties": {"name": ["Jane Doe", "J. Doe"], "birthDate": ["1980-01-01"]}},
				"b": {"schema": "Company", "properties": {"name": ["Jane Doe", "J. Doe"], "birthDate": ["1980-01-01"]}}
			}}`,
			expected: []models.OpenSanctionsCheckQuery{person, company},
		},
		{name: "empty", searchInput: "", wantErr: "search input is empty"},
		{name: "without query", searchInput: `{"queries": {}}`, wantErr: "search input holds no query"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queries, err := checkQueriesFromSearchInput(json.RawMessage(tt.searchInput))

			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.expected, queries)
		})
	}
}
