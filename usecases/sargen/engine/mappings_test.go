package engine

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

type fakeMappings struct{ mappings []models.SarTableMapping }

func (f fakeMappings) ListSarTableMappings(context.Context, repositories.Executor, uuid.UUID) ([]models.SarTableMapping, error) {
	return f.mappings, nil
}

func TestRunJob_PlacementIsFollowedByTheMappedValues(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	o.mappings = fakeMappings{}
	f.Repo.dataModel = models.DataModel{Tables: map[string]models.Table{"persons": {
		Name: "persons", SemanticType: models.SemanticTypePerson,
		Fields: map[string]models.Field{
			"first": {Name: "first", DataType: models.String, SemanticType: models.FieldSemanticTypeFirstName},
			"email": {Name: "email", DataType: models.String, SemanticType: models.FieldSemanticTypeEmail},
		},
	}}}
	f.Format.Waves = [][]core.TaskSpec{{Spec("place", "")}}
	f.Format.StructuredFn = structuredAdding(core.ObjectRef{Table: "persons", ObjectID: "p1"})
	f.Runner.On("place", "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"x":1}`)}})
	f.Repo.selection = []models.SarSelectedObject{{TableName: "persons", ObjectId: "p1", Snapshot: map[string]any{"first": "Jeanne"}}}

	require.NoError(t, o.RunJob(ctx, f.JobId))

	doc := f.Repo.Doc(t)
	pp := doc.ItemKeys("personnes.pp")
	require.Len(t, pp, 1)
	item := "personnes.pp[" + pp[0] + "]"

	assert.NotContains(t, doc.Values, core.Path(item+".coordonnees.courriel"), "the object holds no email")

	keys := doc.ItemKeys(core.Path(item + ".etatCivil.prenom"))
	require.Len(t, keys, 1)
	first := doc.Values[core.Path(item+".etatCivil.prenom["+keys[0]+"]")]
	assert.Equal(t, "Jeanne", first.Value)
	assert.Equal(t, core.OriginMapping, first.Origin)
	assert.False(t, first.Reviewed, "a mapped value still has to be reviewed")
	require.Len(t, first.Sources, 1)
	assert.Equal(t, "first", first.Sources[0].Field)
}

func TestRunJob_WithoutMappingsTheDocumentHoldsOnlyThePlacement(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec("place", "")}}
	f.Format.StructuredFn = structuredAdding(core.ObjectRef{Table: "persons", ObjectID: "p1"})
	f.Runner.On("place", "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"x":1}`)}})
	f.Repo.selection = []models.SarSelectedObject{{TableName: "persons", ObjectId: "p1", Snapshot: map[string]any{"first": "Jeanne"}}}

	require.NoError(t, o.RunJob(ctx, f.JobId))
	assert.Empty(t, f.Repo.Doc(t).Values)
}
