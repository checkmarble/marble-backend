package repositories

import (
	"context"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/google/uuid"
)

func (repo *MarbleDbRepository) GetApiKeyById(ctx context.Context, exec Executor, apiKeyId string) (models.ApiKey, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ApiKey{}, err
	}

	apiKey, err := SqlToModel(
		ctx,
		exec,
		NewQueryBuilder().
			Select(dbmodels.ApiKeyFields...).
			From(dbmodels.TABLE_APIKEYS).
			Where("id = ?", apiKeyId).
			Where("deleted_at IS NULL"),
		dbmodels.AdaptApikey,
	)
	if err != nil {
		return apiKey, err
	}
	bindings, err := repo.ListApiKeyRoleBindings(ctx, exec, apiKey.OrganizationId, apiKey.Id)
	if err != nil {
		return apiKey, err
	}
	apiKey.RoleBindings = bindings
	return apiKey, nil
}

func (repo *MarbleDbRepository) GetApiKeyByHash(ctx context.Context, exec Executor, hash []byte) (models.ApiKey, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ApiKey{}, err
	}

	apiKey, err := SqlToModel(
		ctx,
		exec,
		NewQueryBuilder().
			Select(dbmodels.ApiKeyFields...).
			From(dbmodels.TABLE_APIKEYS).
			Where("key_hash = ?", hash).
			Where("deleted_at IS NULL"),
		dbmodels.AdaptApikey,
	)
	if err != nil {
		return apiKey, err
	}
	bindings, err := repo.ListApiKeyRoleBindings(ctx, exec, apiKey.OrganizationId, apiKey.Id)
	if err != nil {
		return apiKey, err
	}
	apiKey.RoleBindings = bindings
	return apiKey, nil
}

func (repo *MarbleDbRepository) ListApiKeys(ctx context.Context, exec Executor, organizationId uuid.UUID) ([]models.ApiKey, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	apiKeys, err := SqlToListOfModels(
		ctx,
		exec,
		NewQueryBuilder().
			Select(dbmodels.ApiKeyFields...).
			From(dbmodels.TABLE_APIKEYS).
			Where("org_id = ?", organizationId).
			Where("deleted_at IS NULL").
			OrderBy("created_at DESC"),
		dbmodels.AdaptApikey,
	)
	if err != nil {
		return nil, err
	}
	bindings, err := repo.listApiKeysRoleBindings(ctx, exec, organizationId,
		pure_utils.Map(apiKeys, func(apiKey models.ApiKey) string { return apiKey.Id }))
	if err != nil {
		return nil, err
	}
	for idx := range apiKeys {
		apiKeys[idx].RoleBindings = bindings[apiKeys[idx].Id]
	}
	return apiKeys, nil
}

func (repo *MarbleDbRepository) CreateApiKey(ctx context.Context, tx Transaction, apiKey models.ApiKey) error {
	if err := validateMarbleDbExecutor(tx); err != nil {
		return err
	}

	// The column is not nullable, and a nil slice would be sent as NULL.
	permissions := apiKey.Permissions
	if permissions == nil {
		permissions = []models.Permission{}
	}

	err := ExecBuilder(
		ctx,
		tx,
		NewQueryBuilder().
			Insert(dbmodels.TABLE_APIKEYS).
			Columns(
				"id",
				"org_id",
				"prefix",
				"key_hash",
				"description",
				"role",
				"user_id",
				"permissions",
			).
			Values(
				apiKey.Id,
				apiKey.OrganizationId,
				apiKey.Prefix,
				apiKey.Hash,
				apiKey.Description,
				models.LegacyRoleValue(apiKey.RoleBindings),
				apiKey.UserId,
				permissions,
			),
	)
	if err != nil {
		return err
	}

	return repo.ReplaceApiKeyRoleBindings(ctx, tx, apiKey.OrganizationId, apiKey.Id, apiKey.RoleBindings)
}

func (repo *MarbleDbRepository) UpdateApiKeyPermissions(ctx context.Context, exec Executor, apiKeyId string, permissions []models.Permission) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	// Only personal access tokens store their permissions on the key.
	query, args, err := NewQueryBuilder().
		Update(dbmodels.TABLE_APIKEYS).
		Set("permissions", permissions).
		Where(squirrel.Eq{"id": apiKeyId}).
		Where("deleted_at IS NULL").
		Where("user_id IS NOT NULL").
		ToSql()
	if err != nil {
		return err
	}

	result, err := exec.Exec(ctx, query, args...)
	if err != nil {
		return err
	}

	if result.RowsAffected() == 0 {
		return models.NotFoundError
	}

	return nil
}

func (repo *MarbleDbRepository) SoftDeleteApiKey(ctx context.Context, exec Executor, apiKeyId string) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	err := ExecBuilder(
		ctx,
		exec,
		NewQueryBuilder().
			Update(dbmodels.TABLE_APIKEYS).
			Where(squirrel.Eq{"id": apiKeyId}).
			Set("deleted_at", squirrel.Expr("NOW()")),
	)
	if err != nil {
		return err
	}
	// TODO(MAR-2251): remove api_keys.role once legacy JWTs have expired.
	return ExecBuilder(ctx, exec,
		NewQueryBuilder().
			Update(dbmodels.TABLE_GRANTS).
			Set("revoked_at", squirrel.Expr("NOW()")).
			Where(squirrel.Eq{
				"principal_type": "api_key",
				"principal_id":   apiKeyId,
				"revoked_at":     nil,
			}),
	)
}
