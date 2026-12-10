package repositories

import (
	"context"

	"github.com/Masterminds/squirrel"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
)

func selectOfflineLicenses() squirrel.SelectBuilder {
	return NewQueryBuilder().
		Select(dbmodels.OfflineLicenseFields...).
		From(dbmodels.TABLE_OFFLINE_LICENSES)
}

func (repo *MarbleDbRepository) ListOfflineLicenses(ctx context.Context, exec Executor, licenseId uuid.UUID) ([]models.OfflineLicense, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	return SqlToListOfModels(
		ctx,
		exec,
		selectOfflineLicenses().
			Where(squirrel.Eq{"license_id": licenseId}).
			OrderBy("signed_at desc"),
		dbmodels.AdaptOfflineLicense,
	)
}

func (repo *MarbleDbRepository) CreateOfflineLicense(ctx context.Context, exec Executor, license models.OfflineLicense) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	return ExecBuilder(
		ctx,
		exec,
		NewQueryBuilder().
			Insert(dbmodels.TABLE_OFFLINE_LICENSES).
			Columns("id", "license_id", "kid", "signed_at", "expiration_date", "entitlements", "signed_by", "token").
			Values(
				license.Id,
				license.LicenseId,
				license.Kid,
				license.SignedAt,
				license.ExpirationDate,
				dto.AdaptLicenseEntitlements(license.LicenseEntitlements),
				license.SignedBy,
				license.Token,
			),
	)
}
