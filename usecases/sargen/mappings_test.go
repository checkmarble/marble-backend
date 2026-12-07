package sargen

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

type fakeMappingsRepo struct {
	mu       sync.Mutex
	Mappings map[string]models.SarTableMapping
}

func (r *fakeMappingsRepo) ListSarTableMappings(_ context.Context, _ repositories.Executor, _ uuid.UUID) ([]models.SarTableMapping, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []models.SarTableMapping
	for _, m := range r.Mappings {
		out = append(out, m)
	}
	return out, nil
}

func (r *fakeMappingsRepo) ReplaceSarTableMapping(_ context.Context, _ repositories.Executor, _ uuid.UUID, m models.SarTableMapping) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Mappings == nil {
		r.Mappings = map[string]models.SarTableMapping{}
	}
	r.Mappings[m.TableName] = m
	return nil
}

func (r *fakeMappingsRepo) DeleteSarTableMapping(_ context.Context, _ repositories.Executor, _ uuid.UUID, table string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.Mappings, table)
	return nil
}

func mappingsSetup(t *testing.T) (*Usecase, *fakes) {
	t.Helper()
	uc, f := newTestUsecase(t)
	f.DataModel.Model = models.DataModel{Tables: map[string]models.Table{
		"customers": {
			Name: "customers", SemanticType: models.SemanticTypePerson,
			Fields: map[string]models.Field{
				"object_id":  {Name: "object_id", DataType: models.String},
				"first_name": {Name: "first_name", DataType: models.String, SemanticType: models.FieldSemanticTypeFirstName},
				"birth":      {Name: "birth", DataType: models.Timestamp, SemanticType: models.FieldSemanticTypeDateOfBirth},
				"email":      {Name: "email", DataType: models.String, SemanticType: models.FieldSemanticTypeEmail},
				"segment":    {Name: "segment", DataType: models.String},
				"updated_at": {Name: "updated_at", DataType: models.Timestamp},
				"gone":       {Name: "gone", DataType: models.String, SemanticType: models.FieldSemanticTypeTaxId, Archived: true},
			},
		},
		"accounts": {
			Name: "accounts", SemanticType: models.SemanticTypeAccount,
			Fields: map[string]models.Field{
				"object_id": {Name: "object_id", DataType: models.String},
				"iban":      {Name: "iban", DataType: models.String, SemanticType: models.FieldSemanticTypeIban},
			},
		},
	}}
	return uc, f
}

func TestDataModelMappings(t *testing.T) {
	uc, f := mappingsSetup(t)

	got, err := uc.GetDataModelMappings(f.Ctx)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "accounts", got[0].TableName)
	assert.Equal(t, "iban_reference", got[0].ItemKind, "an account table with an IBAN field declares IBAN references")
	assert.False(t, got[0].Customized)
	assert.Equal(t, "natural_person", got[1].ItemKind)
	assert.Equal(t, []models.SarFieldMapping{
		{FieldName: "birth", ItemKind: "natural_person", FactPath: "civil_status.birth_date"},
		{FieldName: "email", ItemKind: "natural_person", FactPath: "contact_details.email"},
		{FieldName: "first_name", ItemKind: "natural_person", FactPath: "civil_status.first_name"},
	}, got[1].Fields)

	// Customize: the segment is the nationality; the table keeps no other mapping.
	got, err = uc.PutDataModelMappings(f.Ctx, []models.SarTableMapping{{
		TableName: "customers", ItemKind: "natural_person",
		Fields: []models.SarFieldMapping{{FieldName: "segment", ItemKind: "natural_person", FactPath: "civil_status.nationality"}},
	}})
	require.NoError(t, err)
	assert.True(t, got[1].Customized)
	assert.Equal(t, []models.SarFieldMapping{{FieldName: "segment", ItemKind: "natural_person", FactPath: "civil_status.nationality"}}, got[1].Fields)
	assert.False(t, got[0].Customized, "the other tables are untouched")

	got, err = uc.DeleteDataModelMapping(f.Ctx, "customers")
	require.NoError(t, err)
	assert.False(t, got[1].Customized)
	assert.Len(t, got[1].Fields, 3)
}

func TestPutDataModelMappings_Refusals(t *testing.T) {
	uc, f := mappingsSetup(t)
	cases := map[string]models.SarTableMapping{
		"unknown table": {TableName: "nope", ItemKind: "natural_person"},
		"unknown kind":  {TableName: "customers", ItemKind: "spaceship"},
		"unknown field": {TableName: "customers", ItemKind: "natural_person", Fields: []models.SarFieldMapping{{FieldName: "nope", ItemKind: "natural_person", FactPath: "civil_status.first_name"}}},
		"archived field": {TableName: "customers", ItemKind: "natural_person", Fields: []models.SarFieldMapping{
			{FieldName: "gone", ItemKind: "natural_person", FactPath: "tax_identification_number"}}},
		"unknown fact":  {TableName: "customers", ItemKind: "natural_person", Fields: []models.SarFieldMapping{{FieldName: "email", ItemKind: "natural_person", FactPath: "no.such.fact"}}},
		"judgment fact": {TableName: "customers", ItemKind: "natural_person", Fields: []models.SarFieldMapping{{FieldName: "email", ItemKind: "natural_person", FactPath: "involvement"}}},
		"two fields, one fact": {TableName: "customers", ItemKind: "natural_person", Fields: []models.SarFieldMapping{
			{FieldName: "email", ItemKind: "natural_person", FactPath: "contact_details.email"},
			{FieldName: "segment", ItemKind: "natural_person", FactPath: "contact_details.email"}}},
		"context table with fields": {TableName: "customers", Fields: []models.SarFieldMapping{{FieldName: "email", ItemKind: "natural_person", FactPath: "contact_details.email"}}},
	}
	for name, m := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := uc.PutDataModelMappings(f.Ctx, []models.SarTableMapping{m})
			assert.ErrorIs(t, err, models.BadParameterError)
			assert.Empty(t, f.Mappings.Mappings)
		})
	}
}
