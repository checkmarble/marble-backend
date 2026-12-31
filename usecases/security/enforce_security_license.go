package security

import (
	"context"

	"github.com/cockroachdb/errors"

	"github.com/checkmarble/marble-backend/models"
)

func (e *EnforceSecurityImpl) ListLicenses(ctx context.Context) error {
	return errors.Join(
		e.Permission(models.LICENSE_LIST),
	)
}

func (e *EnforceSecurityImpl) CreateLicense(ctx context.Context) error {
	return errors.Join(
		e.Permission(models.LICENSE_CREATE),
	)
}

func (e *EnforceSecurityImpl) SignOfflineLicense(ctx context.Context) error {
	return e.Permission(models.LICENSE_CREATE)
}

func (e *EnforceSecurityImpl) UpdateLicense(ctx context.Context) error {
	return errors.Join(
		e.Permission(models.LICENSE_UPDATE),
	)
}
