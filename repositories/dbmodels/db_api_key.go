package dbmodels

import (
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"

	"github.com/jackc/pgx/v5/pgtype"
)

type DBApiKey struct {
	Id             uuid.UUID          `db:"id"`
	CreatedAt      time.Time          `db:"created_at"`
	DeletedAt      pgtype.Timestamptz `db:"deleted_at"`
	Description    string             `db:"description"`
	Hash           []byte             `db:"key_hash"`
	Prefix         string             `db:"prefix"`
	OrganizationId uuid.UUID          `db:"org_id"`
	Role           int                `db:"role"`
	UserId         *uuid.UUID         `db:"user_id"`
	Permissions    []string           `db:"permissions"`
}

const TABLE_APIKEYS = "api_keys"

var ApiKeyFields = utils.ColumnList[DBApiKey]()

func AdaptApikey(db DBApiKey) (models.ApiKey, error) {
	out := models.ApiKey{
		Id:             db.Id.String(),
		CreatedAt:      db.CreatedAt,
		Description:    db.Description,
		Hash:           db.Hash,
		OrganizationId: db.OrganizationId,
		Prefix:         db.Prefix,
		Permissions: pure_utils.Map(db.Permissions, func(permission string) models.Permission {
			return models.Permission(permission)
		}),
	}
	if db.UserId != nil {
		userId := models.UserId(db.UserId.String())
		out.UserId = &userId
	}

	return out, nil
}
