package dbmodels

import (
	"time"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
)

type DBOfflineLicense struct {
	Id             string                  `db:"id"`
	LicenseId      string                  `db:"license_id"`
	Kid            string                  `db:"kid"`
	SignedAt       time.Time               `db:"signed_at"`
	ExpirationDate time.Time               `db:"expiration_date"`
	Entitlements   dto.LicenseEntitlements `db:"entitlements"`
	SignedBy       uuid.UUID               `db:"signed_by"`
	Token          string                  `db:"token"`
}

const TABLE_OFFLINE_LICENSES = "offline_licenses"

var OfflineLicenseFields = utils.ColumnList[DBOfflineLicense]()

func AdaptOfflineLicense(db DBOfflineLicense) (models.OfflineLicense, error) {
	return models.OfflineLicense{
		Id:                  db.Id,
		LicenseId:           db.LicenseId,
		Kid:                 db.Kid,
		SignedAt:            db.SignedAt,
		ExpirationDate:      db.ExpirationDate,
		SignedBy:            db.SignedBy,
		Token:               db.Token,
		LicenseEntitlements: models.LicenseEntitlements(db.Entitlements),
	}, nil
}
