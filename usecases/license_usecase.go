package usecases

import (
	"context"
	"strings"
	"time"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/metrics_collection"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type protectedLicenseRepository interface {
	GetLicenseById(ctx context.Context, exec repositories.Executor, licenseId string) (models.License, error)
	ListLicenses(ctx context.Context, exec repositories.Executor) ([]models.License, error)
	CreateLicense(ctx context.Context, exec repositories.Executor, license models.License) error
	UpdateLicense(ctx context.Context, exec repositories.Executor,
		updateLicenseInput models.UpdateLicenseInput) error

	ListOfflineLicenses(ctx context.Context, exec repositories.Executor, licenseId uuid.UUID) ([]models.OfflineLicense, error)
	CreateOfflineLicense(ctx context.Context, exec repositories.Executor, license models.OfflineLicense) error
}

type enforceSecurityLicense interface {
	ListLicenses(ctx context.Context) error
	CreateLicense(ctx context.Context) error
	UpdateLicense(ctx context.Context) error
	SignOfflineLicense(ctx context.Context) error
	UserId() *string
}

type offlineLicenseSigner interface {
	Available() error
	Kid() string
	Sign(claims infra.OfflineLicenseClaims) (string, error)
}

type ProtectedLicenseUseCase struct {
	executorFactory      executor_factory.ExecutorFactory
	transactionFactory   executor_factory.TransactionFactory
	enforceSecurity      enforceSecurityLicense
	licenseRepository    protectedLicenseRepository
	offlineLicenseSigner offlineLicenseSigner
}

func (usecase *ProtectedLicenseUseCase) ListLicenses(ctx context.Context) ([]models.License, error) {
	if err := usecase.enforceSecurity.ListLicenses(ctx); err != nil {
		return []models.License{}, err
	}

	exec := usecase.executorFactory.NewExecutor()
	licenses, err := usecase.licenseRepository.ListLicenses(ctx, exec)
	if err != nil {
		return []models.License{}, err
	}
	return licenses, nil
}

func (usecase *ProtectedLicenseUseCase) GetLicenseById(ctx context.Context, licenseId string) (models.License, error) {
	if err := usecase.enforceSecurity.ListLicenses(ctx); err != nil {
		return models.License{}, err
	}

	exec := usecase.executorFactory.NewExecutor()
	license, err := usecase.licenseRepository.GetLicenseById(ctx, exec, licenseId)
	if err != nil {
		return models.License{}, err
	}
	return license, nil
}

func (usecase *ProtectedLicenseUseCase) CreateLicense(ctx context.Context, input models.CreateLicenseInput) (models.License, error) {
	if err := usecase.enforceSecurity.CreateLicense(ctx); err != nil {
		return models.License{}, err
	}
	return executor_factory.TransactionReturnValue(ctx, usecase.transactionFactory, func(
		tx repositories.Transaction,
	) (models.License, error) {
		licenseId := pure_utils.NewId().String()
		err := usecase.licenseRepository.CreateLicense(
			ctx,
			tx,
			models.License{
				Id:                  licenseId,
				Key:                 generateLicense(),
				ExpirationDate:      input.ExpirationDate,
				OrganizationName:    input.OrganizationName,
				Description:         input.Description,
				LicenseEntitlements: input.LicenseEntitlements,
			},
		)
		if err != nil {
			return models.License{}, err
		}
		return usecase.licenseRepository.GetLicenseById(ctx, tx, licenseId)
	})
}

func generateLicense() string {
	return strings.ReplaceAll(uuid.New().String(), "-", "")
}

func (usecase *ProtectedLicenseUseCase) UpdateLicense(ctx context.Context, input models.UpdateLicenseInput) (models.License, error) {
	if err := usecase.enforceSecurity.UpdateLicense(ctx); err != nil {
		return models.License{}, err
	}

	if err := input.Validate(); err != nil {
		return models.License{}, err
	}

	return executor_factory.TransactionReturnValue(ctx, usecase.transactionFactory, func(
		tx repositories.Transaction,
	) (models.License, error) {
		err := usecase.licenseRepository.UpdateLicense(ctx, tx, input)
		if err != nil {
			return models.License{}, err
		}
		return usecase.licenseRepository.GetLicenseById(ctx, tx, input.Id)
	})
}

type publicLicenseRepository interface {
	GetLicenseByKey(ctx context.Context, exec repositories.Executor, licenseKey string) (models.License, error)
}

type PublicLicenseUseCase struct {
	executorFactory   executor_factory.ExecutorFactory
	metricsRepository MetricsIngestionRepository
	licenseRepository publicLicenseRepository
	license           models.LicenseValidation
}

func NewPublicLicenseUsecase(
	executorFactory executor_factory.ExecutorFactory,
	metricsRepository MetricsIngestionRepository,
	publicLicenseRepository publicLicenseRepository,
	license models.LicenseValidation,
) PublicLicenseUseCase {
	return PublicLicenseUseCase{
		executorFactory:   executorFactory,
		metricsRepository: metricsRepository,
		licenseRepository: publicLicenseRepository,
		license:           license,
	}
}

func (usecase *PublicLicenseUseCase) ValidateLicense(ctx context.Context, licenseKey string, deploymentId uuid.UUID) (models.LicenseValidation, error) {
	exec := usecase.executorFactory.NewExecutor()
	license, err := usecase.licenseRepository.GetLicenseByKey(ctx, exec, licenseKey)
	if err != nil {
		if !errors.Is(err, models.NotFoundError) {
			utils.LogAndReportSentryError(ctx, err)
		}

		return models.LicenseValidation{
			LicenseValidationCode: models.NOT_FOUND,
		}, nil
	}
	if license.SuspendedAt.Valid {
		return models.LicenseValidation{
			LicenseValidationCode: models.SUSPENDED,
		}, nil
	}
	if license.ExpirationDate.Before(time.Now()) {
		return models.LicenseValidation{
			LicenseValidationCode: models.EXPIRED,
		}, nil
	}

	// License is valid, send the deployment id and license key to the metrics repository
	if deploymentId != uuid.Nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			err := usecase.metricsRepository.SendMetrics(ctx, models.MetricsCollection{
				CollectionID: pure_utils.NewId(),
				DeploymentID: deploymentId,
				LicenseKey:   &license.Key,
				LicenseName:  &license.OrganizationName,
				Metrics: []models.MetricData{
					models.NewGlobalMetric(
						metrics_collection.CheckLicenseMetricName,
						utils.Ptr(float64(1)),
						nil,
						time.Now(),
						time.Now(),
					),
				},
			})
			if err != nil {
				utils.LogAndReportSentryError(ctx, err)
				return
			}
		}()
	}

	return models.LicenseValidation{
		LicenseValidationCode: models.VALID,
		LicenseEntitlements:   license.LicenseEntitlements,
	}, nil
}

func (usecase *PublicLicenseUseCase) HasSsoEnabled() bool {
	return usecase.license.Sso
}

func (usecase *PublicLicenseUseCase) IsManagedMarble() bool {
	return usecase.license.IsManagedMarble
}
