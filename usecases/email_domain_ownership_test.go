package usecases

import (
	"context"
	"testing"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type tenantDomainOwners map[string]uuid.UUID

func (owners tenantDomainOwners) GetTenantIdByDomain(_ context.Context, _ repositories.Executor, domain string) (*uuid.UUID, error) {
	if owner, ok := owners[domain]; ok {
		return &owner, nil
	}
	return nil, nil
}

func TestEmailDomainOwnership(t *testing.T) {
	org := models.Organization{Id: uuid.New(), TenantId: uuid.New()}
	owners := tenantDomainOwners{"own.test": org.TenantId, "claimed.test": uuid.New()}
	userId := uuid.NewString()

	tests := []struct {
		name      string
		email     string
		wantEmail string
		wantError error
	}{
		{name: "own domain", email: " Alice@Own.test ", wantEmail: "alice@own.test"},
		{name: "unclaimed domain", email: "alice@free.test", wantEmail: "alice@free.test"},
		{name: "subdomain of a claimed domain", email: "alice@sub.claimed.test", wantEmail: "alice@sub.claimed.test"},
		{name: "domain of another tenant", email: "alice@claimed.test", wantError: models.ConflictError},
		{name: "domain of another tenant in mixed case", email: " Alice@CLAIMED.test ", wantError: models.ConflictError},
	}

	for _, tt := range tests {
		newUsecase := func() (UserUseCase, *mocks.UserRepository) {
			transactionFactory := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
			transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
			organizationRepository := &mocks.OrganizationRepository{}
			organizationRepository.On("GetOrganizationById", mock.Anything, mock.Anything, org.Id).Return(org, nil)
			userRepository := &mocks.UserRepository{}
			userRepository.On("UserById", mock.Anything, mock.Anything, userId).
				Return(models.User{UserId: models.UserId(userId), OrganizationId: org.Id, Email: "before@free.test"}, nil)

			return UserUseCase{
				enforceUserSecurity:    allowOrganizationGrantSecurity{},
				executorFactory:        newExecutorFactory(),
				transactionFactory:     transactionFactory,
				userRepository:         userRepository,
				organizationRepository: organizationRepository,
				tenantDomainRepository: owners,
			}, userRepository
		}

		withEmail := mock.MatchedBy(func(input models.CreateUser) bool { return input.Email == tt.wantEmail })

		t.Run("create/"+tt.name, func(t *testing.T) {
			usecase, userRepository := newUsecase()
			userRepository.On("CreateUser", mock.Anything, mock.Anything, withEmail).Return(userId, nil)

			_, err := usecase.AddUser(t.Context(), models.CreateUser{
				Email: tt.email, OrganizationId: org.Id, RoleBindings: models.NativeRoleBindings([]models.Role{models.VIEWER}),
			})

			require.ErrorIs(t, err, tt.wantError)
			if tt.wantError != nil {
				userRepository.AssertNotCalled(t, "CreateUser", mock.Anything, mock.Anything, mock.Anything)
			}
		})

		t.Run("update/"+tt.name, func(t *testing.T) {
			usecase, userRepository := newUsecase()
			userRepository.On("UpdateUser", mock.Anything, mock.Anything,
				mock.MatchedBy(func(input models.UpdateUser) bool { return *input.Email == tt.wantEmail })).Return(nil)

			_, err := usecase.UpdateUser(t.Context(), models.UpdateUser{UserId: userId, Email: &tt.email})

			require.ErrorIs(t, err, tt.wantError)
			if tt.wantError != nil {
				userRepository.AssertNotCalled(t, "UpdateUser", mock.Anything, mock.Anything, mock.Anything)
			}
		})

		t.Run("import/"+tt.name, func(t *testing.T) {
			userRepository := &mocks.UserRepository{}
			userRepository.On("CreateUser", mock.Anything, mock.Anything, withEmail).Return(userId, nil)
			usecase := OrgImportUsecase{userRepository: userRepository, tenantDomainRepository: owners}

			_, err := usecase.createAdmins(t.Context(), &mocks.Transaction{}, org, []dto.CreateUser{{Email: tt.email}})

			require.ErrorIs(t, err, tt.wantError)
			if tt.wantError != nil {
				userRepository.AssertNotCalled(t, "CreateUser", mock.Anything, mock.Anything, mock.Anything)
			}
		})
	}
}

func TestUpdateUserEmailConflicts(t *testing.T) {
	org := models.Organization{Id: uuid.New(), TenantId: uuid.New()}
	userId := uuid.NewString()
	currentEmail := "alice@claimed.test"
	newEmail := "bob@free.test"

	for _, tt := range []struct {
		name          string
		email         string
		repositoryErr error
		wantError     error
	}{
		{name: "unchanged email on a domain claimed since", email: currentEmail},
		{name: "duplicate email", email: newEmail, repositoryErr: &pgconn.PgError{Code: pgerrcode.UniqueViolation}, wantError: models.ConflictError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			transactionFactory := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
			transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
			organizationRepository := &mocks.OrganizationRepository{}
			organizationRepository.On("GetOrganizationById", mock.Anything, mock.Anything, org.Id).Return(org, nil)
			userRepository := &mocks.UserRepository{}
			userRepository.On("UserById", mock.Anything, mock.Anything, userId).
				Return(models.User{UserId: models.UserId(userId), OrganizationId: org.Id, Email: currentEmail}, nil)
			userRepository.On("UpdateUser", mock.Anything, mock.Anything, mock.Anything).Return(tt.repositoryErr)

			usecase := UserUseCase{
				enforceUserSecurity:    allowOrganizationGrantSecurity{},
				executorFactory:        newExecutorFactory(),
				transactionFactory:     transactionFactory,
				userRepository:         userRepository,
				organizationRepository: organizationRepository,
				tenantDomainRepository: tenantDomainOwners{"claimed.test": uuid.New()},
			}

			_, err := usecase.UpdateUser(t.Context(), models.UpdateUser{UserId: userId, Email: &tt.email})

			require.ErrorIs(t, err, tt.wantError)
			userRepository.AssertCalled(t, "UpdateUser", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}
