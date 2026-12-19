package usecases

import (
	"context"
	"testing"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type seedTenantOIDCRepository struct {
	repositories.TenantOIDCRepository

	saved     *models.TenantOIDCConfiguration
	existing  []models.TenantDomain
	created   []models.TenantDomain
	createErr error
}

func (r *seedTenantOIDCRepository) UpsertTenantOIDCConfiguration(_ context.Context, _ repositories.Executor, config models.TenantOIDCConfiguration) error {
	r.saved = &config
	return nil
}

func (r *seedTenantOIDCRepository) ListTenantDomains(context.Context, repositories.Executor, uuid.UUID) ([]models.TenantDomain, error) {
	return r.existing, nil
}

func (r *seedTenantOIDCRepository) CreateTenantDomain(_ context.Context, _ repositories.Executor, domain models.TenantDomain) error {
	if r.createErr != nil {
		return r.createErr
	}

	r.created = append(r.created, domain)

	return nil
}

func newSeedOIDCUsecase(tenantId uuid.UUID, repo *seedTenantOIDCRepository, ssoEnabled bool) SeedUseCase {
	tx := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
	tx.On("Transaction", mock.Anything, mock.Anything).Return(nil)

	tenants := &mocks.TenantRepository{}
	tenants.On("LockAndValidateUpdate", mock.Anything, mock.Anything, tenantId).Return(nil)

	return SeedUseCase{
		transactionFactory:   tx,
		tenantRepository:     tenants,
		tenantOIDCRepository: repo,
		ssoEnabled:           ssoEnabled,
	}
}

func TestSeedEnsureTenantOIDC(t *testing.T) {
	secret := "secret"
	tenantId := uuid.New()

	input := TenantOIDCConfigurationInput{
		Issuer:       " https://id.example.com ",
		ClientId:     "client",
		ClientSecret: &secret,
		SsoEnabled:   true,
	}

	t.Run("saves configuration and attaches new domains only", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{existing: []models.TenantDomain{{TenantId: tenantId, Domain: "example.com"}}}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, []string{"Example.COM", "other.example", "other.example"})
		require.NoError(t, err)

		require.NotNil(t, repo.saved)
		require.Equal(t, tenantId, repo.saved.TenantId)
		require.Equal(t, "https://id.example.com", repo.saved.Issuer)
		require.Equal(t, "secret", repo.saved.ClientSecret)
		require.Equal(t, []string{"openid", "profile", "email"}, repo.saved.Scopes)
		require.True(t, repo.saved.SsoEnabled)

		require.Len(t, repo.created, 1)
		require.Equal(t, "other.example", repo.created[0].Domain)
		require.Equal(t, tenantId, repo.created[0].TenantId)
		require.False(t, repo.created[0].VerifiedAt.IsZero())
	})

	t.Run("attaches domains without touching the stored configuration", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, nil, []string{"example.com"})
		require.NoError(t, err)

		require.Nil(t, repo.saved)
		require.Len(t, repo.created, 1)
		require.Equal(t, "example.com", repo.created[0].Domain)
	})

	t.Run("requires SSO license", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, false)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, nil)
		require.ErrorIs(t, err, models.ForbiddenError)
		require.Nil(t, repo.saved)
	})

	t.Run("requires client secret", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		noSecret := input
		noSecret.ClientSecret = nil

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &noSecret, nil)
		require.ErrorIs(t, err, models.BadParameterError)
		require.Nil(t, repo.saved)
	})

	t.Run("rejects invalid domain before writing", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, []string{"admin@example.com"})
		require.ErrorIs(t, err, models.BadParameterError)
		require.Nil(t, repo.saved)
	})

	t.Run("reports domain owned by another tenant", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{createErr: models.ConflictError}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, []string{"example.com"})
		require.ErrorIs(t, err, models.ConflictError)
		require.ErrorContains(t, err, "already attached to another tenant")
	})
}
