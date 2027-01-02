package usecases

import (
	"context"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type allowOrganizationGrantSecurity struct{}

func (allowOrganizationGrantSecurity) Permission(models.Permission) error              { return nil }
func (allowOrganizationGrantSecurity) ReadOrganization(uuid.UUID) error                { return nil }
func (allowOrganizationGrantSecurity) Permissions([]models.Permission) error           { return nil }
func (allowOrganizationGrantSecurity) OrgId() uuid.UUID                                { return uuid.Nil }
func (allowOrganizationGrantSecurity) UserId() *string                                 { return nil }
func (allowOrganizationGrantSecurity) ApiKeyId() *string                               { return nil }
func (allowOrganizationGrantSecurity) ReadUser(models.User) error                      { return nil }
func (allowOrganizationGrantSecurity) CreateUser(models.CreateUser) error              { return nil }
func (allowOrganizationGrantSecurity) UpdateUser(models.User, models.UpdateUser) error { return nil }
func (allowOrganizationGrantSecurity) DeleteUser(models.User) error                    { return nil }
func (allowOrganizationGrantSecurity) ListUsers(*uuid.UUID) error                      { return nil }
func (allowOrganizationGrantSecurity) ListTenantUsers(uuid.UUID) error                 { return nil }
func (allowOrganizationGrantSecurity) ManageOrganizationGrant(uuid.UUID, models.User) error {
	return nil
}
func (allowOrganizationGrantSecurity) ListUserGrants() error { return nil }

type denyListUserGrantsSecurity struct{ allowOrganizationGrantSecurity }

func (denyListUserGrantsSecurity) ListUserGrants() error  { return models.ForbiddenError }
func (allowOrganizationGrantSecurity) ManageRoles() error { return nil }
func (allowOrganizationGrantSecurity) GrantOrganizationRoleBindings([]models.RoleBinding, []models.RoleBinding) error {
	return nil
}

var _ security.EnforceSecurityUser = allowOrganizationGrantSecurity{}

func TestUserUseCaseReplaceOrganizationGrant(t *testing.T) {
	userID := uuid.NewString()
	homeOrganizationID := uuid.New()
	targetOrganizationID := uuid.New()
	tenantID := uuid.New()

	tests := []struct {
		name       string
		tenant     uuid.UUID
		homeTenant uuid.UUID
		userRoles  []models.Role
		homeOrg    uuid.UUID
		wantError  error
	}{
		{name: "same tenant", tenant: tenantID, homeTenant: tenantID, homeOrg: homeOrganizationID},
		{name: "route tenant differs from organization", tenant: uuid.New(), homeTenant: tenantID, homeOrg: homeOrganizationID, wantError: models.NotFoundError},
		{name: "different tenant", tenant: tenantID, homeTenant: uuid.New(), homeOrg: homeOrganizationID, wantError: models.NotFoundError},
		{name: "platform user", tenant: tenantID, userRoles: []models.Role{models.MARBLE_ADMIN}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transactionFactory := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
			userRepository := &mocks.UserRepository{}
			organizationRepository := &mocks.OrganizationRepository{}

			userRepository.On("UserById", mock.Anything, mock.Anything, userID).Return(models.User{
				OrganizationId: tt.homeOrg,
				RoleBindings:   models.NativeRoleBindings(tt.userRoles),
			}, nil)
			organizationRepository.On("GetOrganizationById", mock.Anything, mock.Anything, targetOrganizationID).Return(models.Organization{Id: targetOrganizationID, TenantId: tenantID}, nil)
			if tt.homeOrg != uuid.Nil {
				organizationRepository.On("GetOrganizationById", mock.Anything, mock.Anything, tt.homeOrg).Return(models.Organization{Id: tt.homeOrg, TenantId: tt.homeTenant}, nil)
			}
			transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
			if tt.wantError == nil {
				userRepository.On("ListUserOrganizationRoleBindings", mock.Anything, mock.Anything, targetOrganizationID, userID).
					Return([]models.RoleBinding{}, nil)
				userRepository.On("ReplaceUserOrganizationRoleBindings", mock.Anything, mock.Anything, targetOrganizationID, userID,
					[]models.RoleBinding{models.NewNativeRoleBinding(models.VIEWER), models.NewNativeRoleBinding(models.ANALYST)}).
					Return(nil)
			}

			usecase := UserUseCase{
				enforceUserSecurity:    allowOrganizationGrantSecurity{},
				featureAccessReader:    newRolesFeatureAccessReader(models.Allowed),
				executorFactory:        newExecutorFactory(),
				transactionFactory:     transactionFactory,
				userRepository:         userRepository,
				organizationRepository: organizationRepository,
			}
			err := usecase.ReplaceOrganizationGrant(context.Background(), userID, tt.tenant, targetOrganizationID,
				[]models.RoleBinding{{Role: models.VIEWER}, {Role: models.ANALYST}})
			if tt.wantError != nil {
				require.ErrorIs(t, err, tt.wantError)
				userRepository.AssertNotCalled(t, "ReplaceUserOrganizationRoleBindings", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
				return
			}
			require.NoError(t, err)
			userRepository.AssertExpectations(t)
			transactionFactory.AssertExpectations(t)
		})
	}
}

func TestUserUseCaseReplaceOrganizationGrantRefusesPlatformRoles(t *testing.T) {
	userRepository := &mocks.UserRepository{}
	usecase := UserUseCase{
		enforceUserSecurity: allowOrganizationGrantSecurity{},
		executorFactory:     newExecutorFactory(),
		userRepository:      userRepository,
	}

	err := usecase.ReplaceOrganizationGrant(context.Background(), uuid.NewString(), uuid.New(), uuid.New(),
		[]models.RoleBinding{{Role: models.MARBLE_ADMIN}})

	require.ErrorIs(t, err, models.BadParameterError)
	userRepository.AssertNotCalled(t, "ReplaceUserOrganizationRoleBindings", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestUserUseCaseRevokePlatformUserGrant(t *testing.T) {
	userID := uuid.NewString()
	organizationID := uuid.New()
	tenantID := uuid.New()
	transactionFactory := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
	userRepository := &mocks.UserRepository{}
	organizationRepository := &mocks.OrganizationRepository{}

	userRepository.On("UserById", mock.Anything, mock.Anything, userID).
		Return(models.User{RoleBindings: models.NativeRoleBindings([]models.Role{models.MARBLE_ADMIN})}, nil)
	organizationRepository.On("GetOrganizationById", mock.Anything, mock.Anything, organizationID).
		Return(models.Organization{Id: organizationID, TenantId: tenantID}, nil)
	transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
	userRepository.On("ListUserOrganizationRoleBindings", mock.Anything, mock.Anything, organizationID, userID).
		Return(models.NativeRoleBindings([]models.Role{models.VIEWER}), nil)
	// Revoking replaces the user's bindings in the organization with none.
	userRepository.On("ReplaceUserOrganizationRoleBindings", mock.Anything, mock.Anything, organizationID, userID,
		mock.MatchedBy(func(bindings []models.RoleBinding) bool { return len(bindings) == 0 })).Return(nil)

	usecase := UserUseCase{
		enforceUserSecurity:    allowOrganizationGrantSecurity{},
		executorFactory:        newExecutorFactory(),
		transactionFactory:     transactionFactory,
		userRepository:         userRepository,
		organizationRepository: organizationRepository,
	}

	require.NoError(t, usecase.RevokeOrganizationGrant(context.Background(), userID, tenantID, organizationID))
	userRepository.AssertExpectations(t)
}

func TestUserUseCaseRevokeOrganizationGrantRejectsOrganizationOutsideRouteTenant(t *testing.T) {
	userID := uuid.NewString()
	organizationID := uuid.New()
	organizationTenantID := uuid.New()

	transactionFactory := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
	userRepository := &mocks.UserRepository{}
	organizationRepository := &mocks.OrganizationRepository{}

	organizationRepository.On("GetOrganizationById", mock.Anything, mock.Anything, organizationID).
		Return(models.Organization{Id: organizationID, TenantId: organizationTenantID}, nil)
	transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)

	usecase := UserUseCase{
		enforceUserSecurity:    allowOrganizationGrantSecurity{},
		executorFactory:        newExecutorFactory(),
		transactionFactory:     transactionFactory,
		userRepository:         userRepository,
		organizationRepository: organizationRepository,
	}

	err := usecase.RevokeOrganizationGrant(context.Background(), userID, uuid.New(), organizationID)
	require.ErrorIs(t, err, models.NotFoundError)
	userRepository.AssertNotCalled(t, "UserById", mock.Anything, mock.Anything, mock.Anything)
	userRepository.AssertNotCalled(t, "ReplaceUserOrganizationRoleBindings", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestUserUseCaseAddUser(t *testing.T) {
	organizationID := uuid.New()

	tests := []struct {
		name         string
		role         models.Role
		organization uuid.UUID
		wantError    error
	}{
		{name: "marble admin without organization", role: models.MARBLE_ADMIN},
		{name: "marble admin with organization", role: models.MARBLE_ADMIN, organization: organizationID},
		{name: "admin with organization", role: models.ADMIN, organization: organizationID},
		{name: "admin without organization", role: models.ADMIN, wantError: models.BadParameterError},
		{name: "viewer without organization", role: models.VIEWER, wantError: models.BadParameterError},
		{name: "unknown role", role: models.Role(""), organization: organizationID, wantError: models.BadParameterError},
		{name: "OIDC config editor role", role: models.OIDC_CONFIG_EDITOR, organization: organizationID, wantError: models.BadParameterError},
		{name: "API role", role: models.API_CLIENT, organization: organizationID, wantError: models.BadParameterError},
		{name: "tenant admin role", role: models.TENANT_ADMIN, organization: organizationID, wantError: models.BadParameterError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			createUser := models.CreateUser{
				Email:          "user@example.com",
				RoleBindings:   models.NativeRoleBindings([]models.Role{tt.role}),
				OrganizationId: tt.organization,
				FirstName:      "First",
				LastName:       "Last",
			}
			userID := uuid.NewString()

			executorFactory := &mocks.ExecutorFactory{}
			transactionFactory := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
			userRepository := &mocks.UserRepository{}
			organizationRepository := &mocks.OrganizationRepository{}
			exec := &mocks.Executor{}

			executorFactory.On("NewExecutor").Return(exec)
			organizationRepository.On("GetOrganizationById", mock.Anything, exec, organizationID).
				Return(models.Organization{Id: organizationID}, nil)
			transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
			userRepository.On("CreateUser", mock.Anything, mock.Anything, createUser).Return(userID, nil)
			userRepository.On("UserById", mock.Anything, mock.Anything, userID).
				Return(models.User{UserId: models.UserId(userID), RoleBindings: models.NativeRoleBindings([]models.Role{tt.role}), OrganizationId: tt.organization}, nil)

			usecase := UserUseCase{
				enforceUserSecurity:    allowOrganizationGrantSecurity{},
				executorFactory:        executorFactory,
				transactionFactory:     transactionFactory,
				userRepository:         userRepository,
				organizationRepository: organizationRepository,
			}
			got, err := usecase.AddUser(context.Background(), createUser)
			if tt.wantError != nil {
				require.ErrorIs(t, err, tt.wantError)
				userRepository.AssertNotCalled(t, "CreateUser", mock.Anything, mock.Anything, mock.Anything)
				return
			}
			require.NoError(t, err)
			require.Equal(t, models.UserId(userID), got.UserId)
			if tt.organization == uuid.Nil {
				organizationRepository.AssertNotCalled(t, "GetOrganizationById", mock.Anything, mock.Anything, mock.Anything)
			} else {
				organizationRepository.AssertExpectations(t)
			}
		})
	}
}

func TestUserUseCaseListUserGrants(t *testing.T) {
	userID := uuid.NewString()
	grants := []models.Grant{
		{RoleBindings: models.NativeRoleBindings([]models.Role{models.VIEWER}), TenantId: uuid.New(), OrganizationId: uuid.New()},
		{RoleBindings: models.NativeRoleBindings([]models.Role{models.ADMIN}), TenantId: uuid.New(), OrganizationId: uuid.New()},
	}

	tests := []struct {
		name      string
		security  security.EnforceSecurityUser
		userErr   error
		wantError error
	}{
		{name: "lists grants across tenants", security: allowOrganizationGrantSecurity{}},
		{name: "unknown user", security: allowOrganizationGrantSecurity{}, userErr: models.NotFoundError, wantError: models.NotFoundError},
		{name: "forbidden", security: denyListUserGrantsSecurity{}, wantError: models.ForbiddenError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executorFactory := &mocks.ExecutorFactory{}
			userRepository := &mocks.UserRepository{}
			grantRepository := &mocks.GrantRepository{}
			exec := &mocks.Executor{}

			executorFactory.On("NewExecutor").Return(exec)
			userRepository.On("UserById", mock.Anything, exec, userID).Return(models.User{UserId: models.UserId(userID)}, tt.userErr)
			grantRepository.On("ListOrganizationGrantsByUser", mock.Anything, exec, []string{userID}).
				Return(map[string][]models.Grant{userID: grants}, nil)

			usecase := UserUseCase{
				enforceUserSecurity: tt.security,
				executorFactory:     executorFactory,
				userRepository:      userRepository,
				grantRepository:     grantRepository,
			}
			got, err := usecase.ListUserGrants(context.Background(), userID)
			if tt.wantError != nil {
				require.ErrorIs(t, err, tt.wantError)
				grantRepository.AssertNotCalled(t, "ListOrganizationGrantsByUser", mock.Anything, mock.Anything, mock.Anything)
				return
			}
			require.NoError(t, err)
			require.Equal(t, grants, got)
		})
	}
}

func TestUserUseCaseListGrantsOfUsers(t *testing.T) {
	users := []models.User{{UserId: models.UserId(uuid.NewString())}, {UserId: models.UserId(uuid.NewString())}}
	userIDs := []string{string(users[0].UserId), string(users[1].UserId)}
	grantsByUser := map[string][]models.Grant{
		userIDs[0]: {{RoleBindings: models.NativeRoleBindings([]models.Role{models.VIEWER}), TenantId: uuid.New(), OrganizationId: uuid.New()}},
	}

	t.Run("lists grants of every user in one query", func(t *testing.T) {
		executorFactory := &mocks.ExecutorFactory{}
		grantRepository := &mocks.GrantRepository{}
		exec := &mocks.Executor{}
		executorFactory.On("NewExecutor").Return(exec)
		grantRepository.On("ListOrganizationGrantsByUser", mock.Anything, exec, userIDs).Return(grantsByUser, nil).Once()

		usecase := UserUseCase{
			enforceUserSecurity: allowOrganizationGrantSecurity{},
			executorFactory:     executorFactory,
			grantRepository:     grantRepository,
		}
		got, err := usecase.ListGrantsOfUsers(context.Background(), users)
		require.NoError(t, err)
		require.Equal(t, grantsByUser, got)
		grantRepository.AssertExpectations(t)
	})

	t.Run("forbidden", func(t *testing.T) {
		grantRepository := &mocks.GrantRepository{}
		usecase := UserUseCase{
			enforceUserSecurity: denyListUserGrantsSecurity{},
			grantRepository:     grantRepository,
		}
		_, err := usecase.ListGrantsOfUsers(context.Background(), users)
		require.ErrorIs(t, err, models.ForbiddenError)
		grantRepository.AssertNotCalled(t, "ListOrganizationGrantsByUser", mock.Anything, mock.Anything, mock.Anything)
	})
}

func TestUserUseCaseReplaceOrganizationGrantResolvesCustomRolesInTargetOrganization(t *testing.T) {
	t.Setenv("ENABLE_CUSTOM_ROLES", "all")

	userID := uuid.NewString()
	homeOrganizationID := uuid.New()
	targetOrganizationID := uuid.New()
	tenantID := uuid.New()
	customRoleId := uuid.New()

	transactionFactory := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
	userRepository := &mocks.UserRepository{}
	organizationRepository := &mocks.OrganizationRepository{}

	// The slug is looked up in the organization the binding is granted in, not
	// in the user's home organization.
	userRepository.On("GetRoleBySlug", mock.Anything, mock.Anything, targetOrganizationID, models.Role("org/reviewer")).
		Return(models.RbacRole{Id: customRoleId, Permissions: []models.Permission{models.CASE_READ_WRITE}}, nil)
	userRepository.On("UserById", mock.Anything, mock.Anything, userID).
		Return(models.User{OrganizationId: homeOrganizationID}, nil)
	organizationRepository.On("GetOrganizationById", mock.Anything, mock.Anything, targetOrganizationID).
		Return(models.Organization{Id: targetOrganizationID, TenantId: tenantID}, nil)
	organizationRepository.On("GetOrganizationById", mock.Anything, mock.Anything, homeOrganizationID).
		Return(models.Organization{Id: homeOrganizationID, TenantId: tenantID}, nil)
	transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
	userRepository.On("ListUserOrganizationRoleBindings", mock.Anything, mock.Anything, targetOrganizationID, userID).
		Return([]models.RoleBinding{}, nil)
	userRepository.On("ReplaceUserOrganizationRoleBindings", mock.Anything, mock.Anything, targetOrganizationID, userID,
		[]models.RoleBinding{{
			Role:         "org/reviewer",
			CustomRoleId: &customRoleId,
			Permissions:  []models.Permission{models.CASE_READ_WRITE},
		}}).Return(nil)

	usecase := UserUseCase{
		enforceUserSecurity:    allowOrganizationGrantSecurity{},
		featureAccessReader:    newRolesFeatureAccessReader(models.Allowed),
		executorFactory:        newExecutorFactory(),
		transactionFactory:     transactionFactory,
		userRepository:         userRepository,
		organizationRepository: organizationRepository,
	}

	require.NoError(t, usecase.ReplaceOrganizationGrant(context.Background(), userID, tenantID, targetOrganizationID,
		[]models.RoleBinding{{Role: "org/reviewer"}}))
	userRepository.AssertExpectations(t)
}

func TestUserUseCaseReplaceOrganizationGrantRequiresRolesFeatureForCustomRoles(t *testing.T) {
	t.Setenv("ENABLE_CUSTOM_ROLES", "all")

	userID := uuid.NewString()
	organizationID := uuid.New()
	tenantID := uuid.New()

	transactionFactory := &mocks.TransactionFactory{TxMock: &mocks.Transaction{}}
	userRepository := &mocks.UserRepository{}
	organizationRepository := &mocks.OrganizationRepository{}

	userRepository.On("GetRoleBySlug", mock.Anything, mock.Anything, organizationID, models.Role("org/reviewer")).
		Return(models.RbacRole{Id: uuid.New()}, nil)
	userRepository.On("UserById", mock.Anything, mock.Anything, userID).
		Return(models.User{OrganizationId: organizationID}, nil)
	organizationRepository.On("GetOrganizationById", mock.Anything, mock.Anything, organizationID).
		Return(models.Organization{Id: organizationID, TenantId: tenantID}, nil)
	transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)

	usecase := UserUseCase{
		enforceUserSecurity:    allowOrganizationGrantSecurity{},
		featureAccessReader:    newRolesFeatureAccessReader(models.Restricted),
		executorFactory:        newExecutorFactory(),
		transactionFactory:     transactionFactory,
		userRepository:         userRepository,
		organizationRepository: organizationRepository,
	}

	err := usecase.ReplaceOrganizationGrant(context.Background(), userID, tenantID, organizationID,
		[]models.RoleBinding{{Role: "org/reviewer"}})
	require.ErrorIs(t, err, models.ForbiddenError)
	userRepository.AssertNotCalled(t, "ReplaceUserOrganizationRoleBindings", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestUserUseCaseUpdateUserChecksRolesFeatureOnlyForOrganizationUsers(t *testing.T) {
	t.Setenv("ENABLE_ROLE_BINDING_CAVEATS", "all")

	notAfter := time.Now().Add(time.Hour)

	for _, tt := range []struct {
		name         string
		organization uuid.UUID
		access       models.FeatureAccess
		wantError    error
	}{
		{name: "platform user", organization: uuid.Nil, access: models.Restricted},
		{name: "organization user", organization: uuid.New(), access: models.Restricted, wantError: models.ForbiddenError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			userID := uuid.NewString()
			bindings := []models.RoleBinding{{
				Role:       models.MARBLE_ADMIN,
				Conditions: models.RoleBindingConditions{NotAfter: &notAfter},
			}}
			user := models.User{UserId: models.UserId(userID), OrganizationId: tt.organization}

			userRepository := new(mocks.UserRepository)
			transactionFactory := &mocks.TransactionFactory{TxMock: new(mocks.Transaction)}
			featureAccessReader := newRolesFeatureAccessReader(tt.access)

			transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
			userRepository.On("UserById", mock.Anything, mock.Anything, userID).Return(user, nil)
			userRepository.On("UpdateUser", mock.Anything, mock.Anything, mock.Anything).Return(nil)

			usecase := UserUseCase{
				enforceUserSecurity: allowOrganizationGrantSecurity{},
				executorFactory:     newExecutorFactory(),
				transactionFactory:  transactionFactory,
				userRepository:      userRepository,
				featureAccessReader: featureAccessReader,
			}

			_, err := usecase.UpdateUser(context.Background(), models.UpdateUser{UserId: userID, RoleBindings: &bindings})

			if tt.wantError != nil {
				require.ErrorIs(t, err, tt.wantError)
				userRepository.AssertNotCalled(t, "UpdateUser", mock.Anything, mock.Anything, mock.Anything)
				return
			}

			require.NoError(t, err)
			featureAccessReader.AssertNotCalled(t, "GetOrganizationFeatureAccess", mock.Anything, mock.Anything, mock.Anything)
			userRepository.AssertCalled(t, "UpdateUser", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

func newRolesFeatureAccessReader(access models.FeatureAccess) *mocks.FeatureAccessReader {
	featureAccessReader := new(mocks.FeatureAccessReader)
	featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything, mock.Anything, (*models.UserId)(nil)).
		Return(models.OrganizationFeatureAccess{Roles: access}, nil)

	return featureAccessReader
}

func newExecutorFactory() *mocks.ExecutorFactory {
	executorFactory := new(mocks.ExecutorFactory)
	executorFactory.On("NewExecutor").Return(new(mocks.Executor))

	return executorFactory
}

var _ repositories.GrantRepository = (*mocks.GrantRepository)(nil)
