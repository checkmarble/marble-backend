package integration

import (
	"context"
	"testing"

	"github.com/segmentio/analytics-go/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

func dataModelTableIdsForCacheTest(dm models.DataModel) []string {
	ids := make([]string, 0, len(dm.Tables))
	for _, table := range dm.Tables {
		ids = append(ids, table.ID)
	}
	return ids
}

// Two organizations with identical table names must never see each other's data model, even when the calls are
// made from a context without credentials (as background jobs and these tests do).
func TestDataModelCacheIsScopedByOrganization(t *testing.T) {
	ctx := context.Background()
	ctx = utils.StoreLoggerInContext(ctx, utils.NewLogger("text"))
	ctx = utils.StoreSegmentClientInContext(ctx, analytics.New("dummy key"))

	credsA, dataModelA, _ := setupOrgAndCreds(ctx, t, "data model cache org A")
	credsB, dataModelB, _ := setupOrgAndCreds(ctx, t, "data model cache org B")

	usecasesA := generateUsecaseWithCreds(testUsecases, credsA)
	usecasesB := generateUsecaseWithCreds(testUsecases, credsB)
	readA := usecasesA.NewDataModelUseCase()
	readB := usecasesB.NewDataModelUseCase()
	opts := models.DataModelReadOptions{}

	// A fresh read of organization B: its model is the last one written to the shared cache.
	freshB, err := readB.GetDataModel(ctx, credsB.OrganizationId, opts, false)
	require.NoError(t, err)
	assert.ElementsMatch(t, dataModelTableIdsForCacheTest(dataModelB), dataModelTableIdsForCacheTest(freshB))

	// A cached read of organization A must not be served organization B's model.
	cachedA, err := readA.GetDataModel(ctx, credsA.OrganizationId, opts, true)
	require.NoError(t, err)
	assert.ElementsMatch(t, dataModelTableIdsForCacheTest(dataModelA), dataModelTableIdsForCacheTest(cachedA),
		"organization A read another organization's cached data model")
}
