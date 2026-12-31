package dbmodels

import (
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

type DBUserResult struct {
	Id              string             `db:"id"`
	Email           string             `db:"email"`
	Role            int                `db:"role"`
	OrganizationId  *uuid.UUID         `db:"organization_id"`
	FirstName       pgtype.Text        `db:"first_name"`
	LastName        pgtype.Text        `db:"last_name"`
	DeletedAt       pgtype.Timestamptz `db:"deleted_at"`
	AiAssistEnabled bool               `db:"ai_assist_enabled"`
	Picture         string             `db:"picture"`
}

const TABLE_USERS = "users"

var UserFields = utils.ColumnList[DBUserResult]()

func AdaptUser(db DBUserResult) (models.User, error) {
	user := models.User{
		UserId:          models.UserId(db.Id),
		Email:           db.Email,
		AiAssistEnabled: db.AiAssistEnabled,
		Picture:         db.Picture,
	}
	if db.OrganizationId != nil {
		user.OrganizationId = *db.OrganizationId
	}
	if db.FirstName.Valid {
		user.FirstName = db.FirstName.String
	}
	if db.LastName.Valid {
		user.LastName = db.LastName.String
	}
	if db.DeletedAt.Valid {
		user.DeletedAt = &db.DeletedAt.Time
	}
	return user, nil
}

// AdaptUserRef builds a reference to the user who performed an action. Returns nil when no user
// performed it.
func AdaptUserRef(db *DBUserResult) (*models.UserRef, error) {
	if db == nil {
		return nil, nil
	}
	user, err := AdaptUser(*db)
	if err != nil {
		return nil, err
	}
	return &models.UserRef{UserId: user.UserId, Name: user.DisplayName()}, nil
}
