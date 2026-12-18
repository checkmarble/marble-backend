package repositories

import (
	"context"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/pashagolub/pgxmock/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateApiKeyPermissions(t *testing.T) {
	permissions := []models.Permission{models.MCP_ACCESS}

	for name, test := range map[string]struct {
		affected int64
		err      error
	}{
		"updated":                          {affected: 1},
		"deleted, or not a personal token": {affected: 0, err: models.NotFoundError},
	} {
		t.Run(name, func(t *testing.T) {
			exec := newGraphBuilderExecutor(t)
			exec.schemaType = models.DATABASE_SCHEMA_TYPE_MARBLE

			exec.pool.ExpectExec(".*").
				WithArgs(pgxmock.AnyArg(), "key").
				WillReturnResult(pgxmock.NewResult("UPDATE", test.affected))

			err := (&MarbleDbRepository{}).UpdateApiKeyPermissions(context.Background(), exec, "key", permissions)

			if test.err != nil {
				assert.ErrorIs(t, err, test.err)
			} else {
				assert.NoError(t, err)
			}
			require.NoError(t, exec.pool.ExpectationsWereMet())
			require.Len(t, exec.statements, 1)
			assert.Contains(t, exec.statements[0], "user_id IS NOT NULL", "organization API keys must not be touched")
		})
	}
}
