package usecases

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/guregu/null/v5"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
)

const defaultOfflineLicenseValidityYears = 1

func (usecase *ProtectedLicenseUseCase) ListOfflineLicenses(ctx context.Context, licenseId uuid.UUID) ([]models.OfflineLicense, error) {
	if err := usecase.enforceSecurity.ListLicenses(ctx); err != nil {
		return nil, err
	}

	exec := usecase.executorFactory.NewExecutor()

	if _, err := usecase.licenseRepository.GetLicenseById(ctx, exec, licenseId.String()); err != nil {
		return nil, err
	}

	return usecase.licenseRepository.ListOfflineLicenses(ctx, exec, licenseId)
}

func (usecase *ProtectedLicenseUseCase) CreateOfflineLicense(ctx context.Context, input models.CreateOfflineLicenseInput) (models.OfflineLicense, error) {
	if err := usecase.enforceSecurity.SignOfflineLicense(ctx); err != nil {
		return models.OfflineLicense{}, err
	}
	if err := usecase.offlineLicenseSigner.Available(); err != nil {
		return models.OfflineLicense{}, err
	}

	signedBy, err := uuid.Parse(utils.Or(usecase.enforceSecurity.UserId(), ""))
	if err != nil {
		return models.OfflineLicense{}, errors.Wrap(models.ForbiddenError,
			"offline licenses can only be signed by a user")
	}

	exec := usecase.executorFactory.NewExecutor()

	license, err := usecase.licenseRepository.GetLicenseById(ctx, exec, input.LicenseId.String())
	if err != nil {
		return models.OfflineLicense{}, err
	}

	now := time.Now()

	if err := validateOfflineLicenseParent(license, now); err != nil {
		return models.OfflineLicense{}, err
	}

	expirationDate, err := offlineLicenseExpirationDate(license, input.ExpirationDate, now)
	if err != nil {
		return models.OfflineLicense{}, err
	}

	entitlements := license.LicenseEntitlements
	if input.LicenseEntitlements.Valid {
		entitlements = input.LicenseEntitlements.V
	}

	offlineLicense := models.OfflineLicense{
		Id:                  pure_utils.NewId().String(),
		LicenseId:           license.Id,
		Kid:                 usecase.offlineLicenseSigner.Kid(),
		SignedAt:            now.UTC().Truncate(time.Second),
		ExpirationDate:      expirationDate,
		SignedBy:            signedBy,
		LicenseEntitlements: entitlements,
	}

	claims := infra.NewOfflineLicenseClaims(
		offlineLicense.Id,
		license.Key,
		offlineLicense.SignedAt,
		offlineLicense.ExpirationDate,
		dto.AdaptLicenseEntitlements(offlineLicense.LicenseEntitlements),
	)

	offlineLicense.Token, err = usecase.offlineLicenseSigner.Sign(claims)
	if err != nil {
		return models.OfflineLicense{}, err
	}

	if err := usecase.licenseRepository.CreateOfflineLicense(ctx, exec, offlineLicense); err != nil {
		return models.OfflineLicense{}, err
	}

	return offlineLicense, nil
}

func validateOfflineLicenseParent(license models.License, now time.Time) error {
	switch {
	case license.SuspendedAt.Valid:
		return errors.Wrap(models.BadParameterError, "license is suspended")
	case !license.ExpirationDate.After(now):
		return errors.Wrap(models.BadParameterError, "license is expired")
	}

	return nil
}

// Offline licenses expire at the start of a day, in UTC. Both the requested and the parent's
// expiration are rounded down, so the offline license never outlives its parent.
func offlineLicenseExpirationDate(license models.License, requested null.Time, now time.Time) (time.Time, error) {
	today := truncateToDay(now)
	maxExpirationDate := truncateToDay(license.ExpirationDate)

	if !maxExpirationDate.After(today) {
		return time.Time{}, errors.Wrap(models.BadParameterError,
			"license expires before the end of the day, an offline license cannot be issued")
	}

	if !requested.Valid {
		defaultExpirationDate := today.AddDate(defaultOfflineLicenseValidityYears, 0, 0)
		if defaultExpirationDate.After(maxExpirationDate) {
			return maxExpirationDate, nil
		}

		return defaultExpirationDate, nil
	}

	expirationDate := truncateToDay(requested.Time)

	switch {
	case !expirationDate.After(today):
		return time.Time{}, errors.Wrap(models.BadParameterError, "expiration_date must be after today")
	case expirationDate.After(maxExpirationDate):
		return time.Time{}, errors.Wrapf(models.BadParameterError,
			"expiration_date cannot be after %s", maxExpirationDate.Format(time.RFC3339))
	}

	return expirationDate, nil
}

func truncateToDay(t time.Time) time.Time {
	return t.UTC().Truncate(24 * time.Hour)
}
