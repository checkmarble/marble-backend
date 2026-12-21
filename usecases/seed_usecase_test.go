package usecases

import (
	"context"
	"testing"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type seedTenantOIDCRepository struct {
	repositories.TenantOIDCRepository

	stored    *models.TenantOIDCConfiguration
	saved     *models.TenantOIDCConfiguration
	existing  []models.TenantDomain
	created   []models.TenantDomain
	createErr error
	getErr    error
}

func (r *seedTenantOIDCRepository) GetTenantOIDCConfiguration(context.Context, repositories.Executor, uuid.UUID) (models.TenantOIDCConfiguration, error) {
	switch {
	case r.getErr != nil:
		return models.TenantOIDCConfiguration{}, r.getErr
	case r.saved != nil:
		return *r.saved, nil
	case r.stored != nil:
		return *r.stored, nil
	}

	return models.TenantOIDCConfiguration{}, models.NotFoundError
}

func (r *seedTenantOIDCRepository) UpsertTenantOIDCConfiguration(_ context.Context, _ repositories.Executor, config models.TenantOIDCConfiguration) error {
	r.saved = &config
	return nil
}

func (r *seedTenantOIDCRepository) ListTenantDomains(context.Context, repositories.Executor, uuid.UUID) ([]models.TenantDomain, error) {
	return append(append([]models.TenantDomain{}, r.existing...), r.created...), nil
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

	executors := &mocks.ExecutorFactory{}
	executors.On("NewExecutor").Return(&mocks.Executor{})

	return SeedUseCase{
		transactionFactory:   tx,
		executorFactory:      executors,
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

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, []string{"Example.COM", "other.example", "other.example"}, TenantOIDCRequirements{})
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

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, nil, []string{"example.com"}, TenantOIDCRequirements{})
		require.NoError(t, err)

		require.Nil(t, repo.saved)
		require.Len(t, repo.created, 1)
		require.Equal(t, "example.com", repo.created[0].Domain)
	})

	t.Run("requires SSO license", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, false)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, nil, TenantOIDCRequirements{})
		require.ErrorIs(t, err, models.ForbiddenError)
		require.Nil(t, repo.saved)
	})

	t.Run("requires client secret", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		noSecret := input
		noSecret.ClientSecret = nil

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &noSecret, nil, TenantOIDCRequirements{})
		require.ErrorIs(t, err, models.BadParameterError)
		require.Nil(t, repo.saved)
	})

	t.Run("rejects invalid domain before writing", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, []string{"admin@example.com"}, TenantOIDCRequirements{})
		require.ErrorIs(t, err, models.BadParameterError)
		require.Nil(t, repo.saved)
	})

	t.Run("reports domain owned by another tenant", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{createErr: models.ConflictError}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, []string{"example.com"}, TenantOIDCRequirements{})
		require.ErrorIs(t, err, models.ConflictError)
		require.ErrorContains(t, err, "already attached to another tenant")
	})

	t.Run("fails when the result is not usable", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, nil, TenantOIDCRequirements{Usable: true})
		require.ErrorIs(t, err, models.BadParameterError)
		require.ErrorContains(t, err, "no domain attached")
	})

	t.Run("fails when the admin domain is not attached", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, []string{"example.com"},
			TenantOIDCRequirements{Usable: true, AdminEmail: "admin@other.example"})
		require.ErrorIs(t, err, models.BadParameterError)
		require.ErrorContains(t, err, "is not attached to the tenant")
	})

	t.Run("meets requirements", func(t *testing.T) {
		repo := &seedTenantOIDCRepository{}
		uc := newSeedOIDCUsecase(tenantId, repo, true)

		err := uc.EnsureTenantOIDC(t.Context(), tenantId, &input, []string{"example.com"},
			TenantOIDCRequirements{Usable: true, AdminEmail: "admin@example.com"})
		require.NoError(t, err)
	})
}

func TestSeedCheckTenantOIDCRequirements(t *testing.T) {
	tenantId := uuid.New()
	enabled := &models.TenantOIDCConfiguration{TenantId: tenantId, SsoEnabled: true}
	disabled := &models.TenantOIDCConfiguration{TenantId: tenantId}
	domains := []models.TenantDomain{{TenantId: tenantId, Domain: "example.com"}}
	usable := TenantOIDCRequirements{Usable: true}

	tests := []struct {
		name         string
		repo         *seedTenantOIDCRepository
		requirements TenantOIDCRequirements
		wantErr      string
	}{
		{name: "no requirements", repo: &seedTenantOIDCRepository{}},
		{name: "usable", repo: &seedTenantOIDCRepository{stored: enabled, existing: domains}, requirements: usable},
		{name: "no configuration", repo: &seedTenantOIDCRepository{existing: domains}, requirements: usable, wantErr: "no OIDC configuration"},
		{name: "SSO disabled", repo: &seedTenantOIDCRepository{stored: disabled, existing: domains}, requirements: usable, wantErr: "SSO is disabled"},
		{name: "no domain", repo: &seedTenantOIDCRepository{stored: enabled}, requirements: usable, wantErr: "no domain attached"},
		{
			name:         "admin domain is normalized",
			repo:         &seedTenantOIDCRepository{stored: enabled, existing: domains},
			requirements: TenantOIDCRequirements{Usable: true, AdminEmail: "Admin@EXAMPLE.com"},
		},
		{
			name:         "admin subdomain is not attached",
			repo:         &seedTenantOIDCRepository{stored: enabled, existing: domains},
			requirements: TenantOIDCRequirements{Usable: true, AdminEmail: "admin@sub.example.com"},
			wantErr:      "is not attached to the tenant",
		},
		{
			name:         "invalid admin email",
			repo:         &seedTenantOIDCRepository{stored: enabled, existing: domains},
			requirements: TenantOIDCRequirements{AdminEmail: "admin"},
			wantErr:      "invalid email address",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uc := newSeedOIDCUsecase(tenantId, tt.repo, true)

			err := uc.CheckTenantOIDCRequirements(t.Context(), tenantId, tt.requirements)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, models.BadParameterError)
				require.ErrorContains(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
		})
	}

	t.Run("read failure is not a bad parameter", func(t *testing.T) {
		uc := newSeedOIDCUsecase(tenantId, &seedTenantOIDCRepository{getErr: errors.New("boom")}, true)

		err := uc.CheckTenantOIDCRequirements(t.Context(), tenantId, usable)
		require.Error(t, err)
		require.NotErrorIs(t, err, models.BadParameterError)
	})
}

func TestSeedCreateOrgAndUserStoresNormalizedEmail(t *testing.T) {
	org := models.Organization{Id: uuid.New(), Name: "Acme"}

	tx := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
	tx.On("Transaction", mock.Anything, mock.Anything).Return(nil)

	executors := &mocks.ExecutorFactory{}
	executors.On("NewExecutor").Return(&mocks.Executor{})

	orgs := &mocks.OrganizationRepository{}
	orgs.On("AllOrganizations", mock.Anything, mock.Anything).Return([]models.Organization{org}, nil)

	users := &mocks.UserRepository{}
	users.On("CreateUser", mock.Anything, mock.Anything, mock.MatchedBy(func(u models.CreateUser) bool {
		return u.Email == "admin@example.com"
	})).Return("user-id", nil)

	grants := &mocks.GrantRepository{}
	grants.On("EnsureTenantAdminForOrganization", mock.Anything, mock.Anything, "user-id", org.Id).Return(nil)

	uc := SeedUseCase{
		transactionFactory:     tx,
		executorFactory:        executors,
		organizationRepository: orgs,
		userRepository:         users,
		grantRepository:        grants,
	}

	_, err := uc.CreateOrgAndUser(t.Context(), models.InitOrgInput{OrgName: "Acme", AdminEmail: "Admin <Admin@Example.com>"})

	require.NoError(t, err)
	users.AssertExpectations(t)
}
