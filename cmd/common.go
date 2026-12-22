package cmd

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"

	"github.com/checkmarble/marble-backend/api"
	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/ai_agent"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
)

func pgConfigFromEnv() (infra.PgConfig, error) {
	pgConfig := infra.PgConfig{
		CloudSqlConnectionName: utils.GetEnv("CLOUDSQL_CONNECTION_NAME", ""),
		ConnectionString:       utils.GetEnv("PG_CONNECTION_STRING", ""),
		Database:               utils.GetEnv("PG_DATABASE", "marble"),
		Hostname:               utils.GetEnv("PG_HOSTNAME", ""),
		Password:               utils.GetEnv("PG_PASSWORD", ""),
		Port:                   utils.GetEnv("PG_PORT", "5432"),
		User:                   utils.GetEnv("PG_USER", ""),
		MaxPoolConnections:     utils.GetEnv("PG_MAX_POOL_SIZE", infra.DEFAULT_MAX_CONNECTIONS),
		ClientDbConfigFile:     utils.GetEnv("CLIENT_DB_CONFIG_FILE", ""),
		SslMode:                utils.GetEnv("PG_SSL_MODE", "prefer"),
		ImpersonateRole:        utils.GetEnv("PG_IMPERSONATE_ROLE", ""),
	}

	if pgConfig.ConnectionString != "" {
		if u, err := url.Parse(pgConfig.ConnectionString); err != nil || !u.IsAbs() {
			switch err {
			case nil:
				return infra.PgConfig{}, errors.New("invalid database connection string")
			default:
				return infra.PgConfig{}, errors.Wrap(err, "invalid database connection string")
			}
		}
	}

	return pgConfig, nil
}

func licenseConfigFromEnv() models.LicenseConfiguration {
	return models.LicenseConfiguration{
		LicenseKey:             utils.GetEnv("LICENSE_KEY", ""),
		KillIfReadLicenseError: utils.GetEnv("KILL_IF_READ_LICENSE_ERROR", false),
	}
}

func firebaseConfigFromEnv(logger *slog.Logger, gcpProjectId string) api.FirebaseConfig {
	firebaseConfig := api.FirebaseConfig{
		ProjectId:    utils.GetEnv("FIREBASE_PROJECT_ID", ""),
		EmulatorHost: utils.GetEnv("FIREBASE_AUTH_EMULATOR_HOST", ""),
		ApiKey:       utils.GetRequiredEnv[string]("FIREBASE_API_KEY"),
		AuthDomain:   utils.GetEnv("FIREBASE_AUTH_DOMAIN", ""),
	}

	if firebaseConfig.ProjectId == "" {
		logger.Info("FIREBASE_PROJECT_ID was not provided, falling back to Google Cloud project", "project", gcpProjectId)

		firebaseConfig.ProjectId = gcpProjectId
	}

	if !firebaseConfig.IsEmulator() {
		if firebaseConfig.AuthDomain == "" {
			firebaseConfig.AuthDomain = fmt.Sprintf("%s.firebaseapp.com", firebaseConfig.ProjectId)
			logger.Warn(fmt.Sprintf("no FIREBASE_AUTH_DOMAIN specified, defaulting to %s", firebaseConfig.AuthDomain))
		}
	} else {
		// The auth domain, when using the emulator, is always the emulator host itself
		firebaseConfig.AuthDomain = firebaseConfig.EmulatorHost
	}

	logger.Info("firebase project configured", "project", firebaseConfig.ProjectId)

	return firebaseConfig
}

func GetDeploymentMetadata(ctx context.Context, repositories repositories.Repositories) (models.Metadata, error) {
	// Get deployment ID from Marble DB
	executor, err := repositories.ExecutorGetter.GetExecutor(
		ctx,
		models.DATABASE_SCHEMA_TYPE_MARBLE,
		nil,
	)
	if err != nil {
		utils.LogAndReportSentryError(ctx, err)
		return models.Metadata{}, errors.Wrap(err, "failed to get executor from Marble DB")
	}
	deploymentMetadata, err := repositories.MarbleDbRepository.GetMetadata(ctx, executor, nil, models.MetadataKeyDeploymentID)
	if err != nil {
		utils.LogAndReportSentryError(ctx, err)
		return models.Metadata{}, errors.Wrap(err, "failed to get deployment ID from Marble DB")
	}

	// Expect the deployment ID to be set
	if deploymentMetadata == nil {
		return models.Metadata{}, errors.Wrap(models.NotFoundError, "deployment ID not found")
	}

	return *deploymentMetadata, nil
}

func LoadFeatureFlags(ctx context.Context, repositories repositories.Repositories) {
	logger := utils.LoggerFromContext(ctx)

	executor, err := repositories.ExecutorGetter.GetExecutor(ctx, models.DATABASE_SCHEMA_TYPE_MARBLE, nil)
	if err != nil {
		logger.WarnContext(ctx, "could not load feature flags from database, using environment only", "error", err.Error())
		return
	}

	flags, err := repositories.MarbleDbRepository.ListFeatureFlags(ctx, executor)
	if err != nil {
		logger.WarnContext(ctx, "could not load feature flags from database, using environment only", "error", err.Error())
		return
	}

	infra.SetFeatureFlagsFromDatabase(flags)
}

// IsWebhookSystemMigrated checks if the webhook system has been migrated to the new internal system.
// Returns false if the metadata key is not found (pre-migration state).
func IsWebhookSystemMigrated(ctx context.Context, repositories repositories.Repositories) bool {
	executor, err := repositories.ExecutorGetter.GetExecutor(
		ctx,
		models.DATABASE_SCHEMA_TYPE_MARBLE,
		nil,
	)
	if err != nil {
		return false
	}

	metadata, err := repositories.MarbleDbRepository.GetMetadata(ctx, executor, nil, models.MetadataKeyWebhookSystemMigrated)
	if err != nil || metadata == nil {
		return false
	}

	return metadata.Value == "true"
}

// Configure AI resources, return (nil, nil) if the license is not valid or the prompts filesystem fails validation.
func configAiResources(
	ctx context.Context,
	license models.LicenseValidation,
	licenseConfig models.LicenseConfiguration,
	aiAgentConfig infra.AIAgentConfiguration,
	aiPromptsServingDir string,
	version string,
) (fs.FS, *models.AiAgentModelConfig) {
	if license.LicenseValidationCode != models.VALID {
		return nil, nil
	}

	aiPromptsFS := infra.InitAiPromptsFS(ctx, aiPromptsServingDir, version, licenseConfig.LicenseKey)
	if err := ai_agent.ValidatePromptsFS(aiPromptsFS); err != nil {
		utils.LoggerFromContext(ctx).WarnContext(ctx, "ai prompts filesystem failed validation, ai features are unavaible", "error", err.Error())
		return nil, nil
	}

	aiAgentModelConfig, err := models.LoadAiAgentModelConfig(aiPromptsFS, aiAgentConfig.ModelsConfigOverridePath)
	if err != nil {
		utils.LoggerFromContext(ctx).WarnContext(ctx, "failed to load ai agent model configuration, ai features are unavailable", "error", err.Error())
		return nil, nil
	}

	return aiPromptsFS, aiAgentModelConfig
}
