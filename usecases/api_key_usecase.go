package usecases

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/tracking"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type ApiKeyRepository interface {
	GetApiKeyById(ctx context.Context, exec repositories.Executor, apiKeyId string) (models.ApiKey, error)
	ListApiKeys(ctx context.Context, exec repositories.Executor, organizationId uuid.UUID) ([]models.ApiKey, error)
	CreateApiKey(ctx context.Context, tx repositories.Transaction, apiKey models.ApiKey) error
	SoftDeleteApiKey(ctx context.Context, exec repositories.Executor, apiKeyId string) error
	UpdateApiKeyPermissions(ctx context.Context, exec repositories.Executor, apiKeyId string, permissions []models.Permission) error
	GetRoleBySlug(ctx context.Context, exec repositories.Executor, orgId uuid.UUID, slug models.Role) (models.RbacRole, error)
}

type EnforceSecurityApiKey interface {
	ReadApiKey(apiKey models.ApiKey) error
	CreateApiKey(organizationId uuid.UUID) error
	GrantRoleBindings(bindings []models.RoleBinding) error
	DeleteApiKey(apiKey models.ApiKey) error
	ListPersonalAccessTokens(organizationId uuid.UUID) (models.UserId, error)
	CreatePersonalAccessToken(organizationId uuid.UUID, permissions []models.Permission) (models.UserId, error)
	UpdatePersonalAccessToken(apiKey models.ApiKey, added []models.Permission) error
	DeletePersonalAccessToken(apiKey models.ApiKey) error
}

type ApiKeyUseCase struct {
	executorFactory     executor_factory.ExecutorFactory
	transactionFactory  executor_factory.TransactionFactory
	enforceSecurity     EnforceSecurityApiKey
	apiKeyRepository    ApiKeyRepository
	featureAccessReader OrganizationUsecaseFeatureAccessReader
}

func (usecase *ApiKeyUseCase) ListApiKeys(ctx context.Context, organizationId uuid.UUID) ([]models.ApiKey, error) {
	apiKeys, err := usecase.apiKeyRepository.ListApiKeys(ctx,
		usecase.executorFactory.NewExecutor(), organizationId)
	if err != nil {
		return []models.ApiKey{}, err
	}
	for _, apiKey := range apiKeys {
		if err := usecase.enforceSecurity.ReadApiKey(apiKey); err != nil {
			return []models.ApiKey{}, err
		}
	}
	return apiKeys, nil
}

func (usecase *ApiKeyUseCase) CreateApiKey(ctx context.Context, input models.CreateApiKeyInput) (models.CreatedApiKey, error) {
	apiKeyId := pure_utils.NewId().String()
	key := generateAPiKey()
	hash := sha256.Sum256([]byte(key))
	if err := usecase.enforceSecurity.CreateApiKey(input.OrganizationId); err != nil {
		return models.CreatedApiKey{}, err
	}

	if len(input.RoleBindings) == 0 {
		return models.CreatedApiKey{}, errors.Wrap(models.BadParameterError, "at least one role binding is required")
	}
	if models.RequireRolesFeature(input.RoleBindings) {
		features, err := usecase.featureAccessReader.GetOrganizationFeatureAccess(ctx, input.OrganizationId, nil)
		if err != nil {
			return models.CreatedApiKey{}, errors.Wrap(err, "could not check feature access")
		}
		if !features.Roles.IsAllowed() {
			return models.CreatedApiKey{}, errors.Wrap(models.ForbiddenError, "user roles feature is not allowed")
		}
	}

	bindings := append([]models.RoleBinding(nil), input.RoleBindings...)
	for idx := range bindings {
		binding := &bindings[idx]
		if binding.Role == "" {
			return models.CreatedApiKey{}, errors.Wrap(models.BadParameterError, "role binding must reference a role")
		}

		binding.Conditions = binding.Conditions.Normalize()

		if err := checkRoleBindingFeatureFlags(input.OrganizationId, *binding); err != nil {
			return models.CreatedApiKey{}, err
		}
		if err := binding.Conditions.Validate(); err != nil {
			return models.CreatedApiKey{}, err
		}
		if !binding.Role.IsCustom() && binding.Role != models.API_CLIENT {
			return models.CreatedApiKey{}, errors.Wrap(models.BadParameterError, "only API_CLIENT is supported as a native API key role")
		}
		if binding.Role.IsCustom() {
			if !binding.Role.IsValidCustom() {
				return models.CreatedApiKey{}, errors.Wrap(models.BadParameterError, "invalid custom role slug")
			}
			role, err := usecase.apiKeyRepository.GetRoleBySlug(
				ctx,
				usecase.executorFactory.NewExecutor(),
				input.OrganizationId,
				binding.Role,
			)
			if err != nil {
				return models.CreatedApiKey{}, err
			}
			binding.CustomRoleId = &role.Id
			binding.Permissions = role.Permissions
			binding.HiddenSections = role.HiddenSections
		} else {
			binding.CustomRoleId = nil
			binding.Permissions = binding.Role.Permissions()
			binding.HiddenSections = binding.Role.HiddenSections()
		}
	}

	if err := usecase.enforceSecurity.GrantRoleBindings(bindings); err != nil {
		return models.CreatedApiKey{}, err
	}

	return usecase.insertApiKey(ctx, models.ApiKey{
		Id:             apiKeyId,
		Description:    input.Description,
		Hash:           hash[:],
		Prefix:         key[:3],
		OrganizationId: input.OrganizationId,
		RoleBindings:   bindings,
	}, key)
}

func (usecase *ApiKeyUseCase) insertApiKey(ctx context.Context, apiKey models.ApiKey, key string) (models.CreatedApiKey, error) {
	err := usecase.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		return usecase.apiKeyRepository.CreateApiKey(ctx, tx, apiKey)
	})
	if err != nil {
		return models.CreatedApiKey{}, err
	}

	tracking.TrackEvent(ctx, models.AnalyticsApiKeyCreated, map[string]interface{}{
		"api_key_id": apiKey.Id,
	})

	return models.CreatedApiKey{
		ApiKey: apiKey,
		Key:    key,
	}, nil
}

// ListPersonalAccessTokens lists the caller's own tokens. Organization admins
// see everyone's through ListApiKeys.
func (usecase *ApiKeyUseCase) ListPersonalAccessTokens(ctx context.Context, organizationId uuid.UUID) ([]models.ApiKey, error) {
	userId, err := usecase.enforceSecurity.ListPersonalAccessTokens(organizationId)
	if err != nil {
		return nil, err
	}

	apiKeys, err := usecase.apiKeyRepository.ListApiKeys(ctx, usecase.executorFactory.NewExecutor(), organizationId)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(apiKeys, func(apiKey models.ApiKey) bool {
		return apiKey.UserId == nil || *apiKey.UserId != userId
	}), nil
}

// validatePersonalAccessTokenPermissions only accepts permissions that can be
// given to custom roles, which excludes platform permissions.
func validatePersonalAccessTokenPermissions(permissions []models.Permission) error {
	if len(permissions) == 0 {
		return errors.Wrap(models.BadParameterError, "at least one permission is required")
	}

	for idx, permission := range permissions {
		if !slices.Contains(models.ValidPermissions, permission) {
			return errors.Wrap(models.BadParameterError, "invalid permission "+string(permission))
		}
		if slices.Contains(permissions[:idx], permission) {
			return errors.Wrap(models.BadParameterError, "duplicate permission "+string(permission))
		}
	}

	return nil
}

func (usecase *ApiKeyUseCase) CreatePersonalAccessToken(
	ctx context.Context,
	organizationId uuid.UUID,
	description string,
	permissions []models.Permission,
) (models.CreatedApiKey, error) {
	if err := validatePersonalAccessTokenPermissions(permissions); err != nil {
		return models.CreatedApiKey{}, err
	}

	userId, err := usecase.enforceSecurity.CreatePersonalAccessToken(organizationId, permissions)
	if err != nil {
		return models.CreatedApiKey{}, err
	}

	key := generateAPiKey()
	hash := sha256.Sum256([]byte(key))

	return usecase.insertApiKey(ctx, models.ApiKey{
		Id:             pure_utils.NewId().String(),
		Description:    description,
		Hash:           hash[:],
		Prefix:         key[:3],
		OrganizationId: organizationId,
		UserId:         &userId,
		Permissions:    permissions,
	}, key)
}

func (usecase *ApiKeyUseCase) UpdatePersonalAccessToken(ctx context.Context, apiKeyId string, permissions []models.Permission) (models.ApiKey, error) {
	if err := validatePersonalAccessTokenPermissions(permissions); err != nil {
		return models.ApiKey{}, err
	}

	exec := usecase.executorFactory.NewExecutor()
	apiKey, err := usecase.apiKeyRepository.GetApiKeyById(ctx, exec, apiKeyId)
	if err != nil {
		return models.ApiKey{}, err
	}

	added := slices.DeleteFunc(slices.Clone(permissions), func(permission models.Permission) bool {
		return slices.Contains(apiKey.Permissions, permission)
	})
	if err := usecase.enforceSecurity.UpdatePersonalAccessToken(apiKey, added); err != nil {
		return models.ApiKey{}, err
	}

	if err := usecase.apiKeyRepository.UpdateApiKeyPermissions(ctx, exec, apiKey.Id, permissions); err != nil {
		return models.ApiKey{}, err
	}

	apiKey.Permissions = permissions

	return apiKey, nil
}

func generateAPiKey() string {
	key := make([]byte, 32)
	_, err := rand.Read(key)
	if err != nil {
		panic(errors.Errorf("generateAPiKey: %w", err))
	}
	return hex.EncodeToString(key)
}

func (usecase *ApiKeyUseCase) DeleteApiKey(ctx context.Context, apiKeyId string) error {
	return usecase.deleteApiKey(ctx, apiKeyId, usecase.enforceSecurity.DeleteApiKey)
}

func (usecase *ApiKeyUseCase) DeletePersonalAccessToken(ctx context.Context, apiKeyId string) error {
	return usecase.deleteApiKey(ctx, apiKeyId, usecase.enforceSecurity.DeletePersonalAccessToken)
}

func (usecase *ApiKeyUseCase) deleteApiKey(ctx context.Context, apiKeyId string, enforce func(models.ApiKey) error) error {
	exec := usecase.executorFactory.NewExecutor()
	apiKey, err := usecase.apiKeyRepository.GetApiKeyById(ctx, exec, apiKeyId)
	if err != nil {
		return err
	}

	if err := enforce(apiKey); err != nil {
		return err
	}

	err = usecase.apiKeyRepository.SoftDeleteApiKey(ctx, exec, apiKey.Id)
	if err != nil {
		return err
	}

	tracking.TrackEvent(ctx, models.AnalyticsApiKeyDeleted, map[string]interface{}{
		"api_key_id": apiKeyId,
	})
	return nil
}
