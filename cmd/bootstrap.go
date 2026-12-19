package cmd

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/idp"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/usecases/auth"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
)

const BootstrapOIDCClientSecretEnv = "BOOTSTRAP_OIDC_CLIENT_SECRET"

type bootstrapConfig struct {
	orgName       string
	orgAdminEmail string
	oidc          *bootstrapOIDCConfig
	tenantOnly    bool
}

type bootstrapOIDCConfig struct {
	input   *usecases.TenantOIDCConfigurationInput
	domains []string
}

type stringListFlag []string

func (f *stringListFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *stringListFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

type keyValueFlag map[string]string

func (f keyValueFlag) String() string {
	pairs := make([]string, 0, len(f))

	for key, value := range f {
		pairs = append(pairs, key+"="+value)
	}

	return strings.Join(pairs, ",")
}

func (f keyValueFlag) Set(value string) error {
	key, val, ok := strings.Cut(value, "=")
	if !ok || strings.TrimSpace(key) == "" {
		return errors.Newf("expected key=value, got %q", value)
	}

	f[strings.TrimSpace(key)] = val

	return nil
}

func parseBootstrapFlags(args []string, getenv func(string) string, output io.Writer) (bootstrapConfig, error) {
	fs := flag.NewFlagSet("bootstrap", flag.ContinueOnError)
	fs.SetOutput(output)

	var (
		cfg         bootstrapConfig
		oidcInput   usecases.TenantOIDCConfigurationInput
		scopes      string
		domains     stringListFlag
		extraParams = keyValueFlag{}
	)

	fs.StringVar(&cfg.orgName, "org-name", "", "Name of the organization to create")
	fs.StringVar(&cfg.orgAdminEmail, "org-admin-email", "", "Email of the organization admin to create")

	fs.StringVar(&oidcInput.Issuer, "oidc-issuer", "", "OIDC issuer URL of the organization identity provider")
	fs.StringVar(&oidcInput.ClientId, "oidc-client-id", "", "OIDC client ID (the client secret is read from "+BootstrapOIDCClientSecretEnv+")")
	fs.StringVar(&scopes, "oidc-scopes", "", "Comma-separated list of OIDC scopes (defaults to openid,profile,email)")
	fs.Var(extraParams, "oidc-extra-param", "Extra authorization request parameter as key=value (repeatable)")
	fs.StringVar(&oidcInput.EmailClaim, "oidc-email-claim", "", "Claim holding the user email")
	fs.BoolVar(&oidcInput.SsoEnabled, "oidc-sso-enabled", true, "Enable SSO login for the organization")
	fs.Var(&domains, "oidc-domain", "Email domain routed to the organization identity provider, can be used alone to keep the stored configuration (repeatable)")

	if err := fs.Parse(args); err != nil {
		return bootstrapConfig{}, err
	}
	if fs.NArg() > 0 {
		return bootstrapConfig{}, errors.Newf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}

	configRequested := false

	fs.Visit(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, "oidc-") && f.Name != "oidc-domain" {
			configRequested = true
		}
	})

	if strings.TrimSpace(cfg.orgName) == "" {
		return bootstrapConfig{}, errors.New("-org-name is required")
	}

	if !configRequested && len(domains) > 0 {
		cfg.oidc = &bootstrapOIDCConfig{domains: domains}
	}

	if configRequested {
		if strings.TrimSpace(oidcInput.Issuer) == "" || strings.TrimSpace(oidcInput.ClientId) == "" {
			return bootstrapConfig{}, errors.New("-oidc-issuer and -oidc-client-id are required to configure OIDC")
		}

		secret := getenv(BootstrapOIDCClientSecretEnv)
		if strings.TrimSpace(secret) == "" {
			return bootstrapConfig{}, errors.Newf("%s is required to configure OIDC", BootstrapOIDCClientSecretEnv)
		}

		oidcInput.ClientSecret = &secret
		oidcInput.Scopes = splitList(scopes)

		if len(extraParams) > 0 {
			oidcInput.ExtraParams = extraParams
		}

		cfg.oidc = &bootstrapOIDCConfig{input: &oidcInput, domains: domains}
	}

	return cfg, nil
}

func splitList(value string) []string {
	var items []string

	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}

	return items
}

func RunBootstrap(config CompiledConfig, args []string) error {
	cfg, err := parseBootstrapFlags(args, os.Getenv, os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	appName := fmt.Sprintf("marble-bootstrap %s", config.Version)
	logger := utils.NewLogger(utils.GetEnv("LOGGING_FORMAT", "text"))
	ctx := utils.StoreLoggerInContext(context.Background(), logger)

	logger.InfoContext(ctx, "starting bootstrap", slog.String("version", config.Version))

	authProviders, err := configuredAuthProviders()
	if err != nil {
		return err
	}

	cfg.tenantOnly = authProviders.TenantOnly()

	pgConfig, err := pgConfigFromEnv()
	if err != nil {
		return err
	}

	var oidcSecretsKeeper repositories.SecretKeeper

	if cfg.oidc != nil && cfg.oidc.input != nil {
		keeper, err := infra.InitializeOidcSecretsKeeper(ctx)
		if err != nil {
			return err
		}
		defer keeper.Close()

		oidcSecretsKeeper = keeper
	}

	telemetry := infra.NoopTelemetry()

	pool, csqlDialer, err := infra.NewPostgresConnectionPool(ctx, appName, pgConfig.GetConnectionString(),
		telemetry.TracerProvider, 0, pgConfig.MaxPoolConnections, pgConfig.ImpersonateRole,
		pgConfig.CloudSqlConnectionName)
	if err != nil {
		return err
	}
	defer pool.Close()

	if csqlDialer != nil {
		bridge, err := infra.StartCloudSqlBridge(ctx, csqlDialer, pgConfig.CloudSqlConnectionName)
		if err != nil {
			return err
		}
		defer bridge.Close()
	}

	_, firebaseConfigured := os.LookupEnv("FIREBASE_API_KEY")
	gcpConfig, _ := infra.NewGcpConfig(ctx, utils.GetEnv("GOOGLE_CLOUD_PROJECT", ""), firebaseConfigured)

	repositories := repositories.NewRepositories(
		pool,
		gcpConfig,
		repositories.WithTracerProvider(telemetry.TracerProvider),
		repositories.WithOIDCSecretsKeeper(oidcSecretsKeeper),
	)

	deploymentMetadata, err := GetDeploymentMetadata(ctx, repositories)
	if err != nil {
		return errors.Wrap(err, "failed to get deployment ID from Marble DB")
	}

	license := infra.VerifyLicense(licenseConfigFromEnv(), deploymentMetadata.Value)

	var firebaseAdmin idp.Adminer

	if authProviders.Has(auth.TokenProviderFirebase) {
		firebaseConfig := firebaseConfigFromEnv(logger, gcpConfig.ProjectId)
		firebaseClient := infra.InitializeFirebase(ctx, firebaseConfig.ProjectId)
		firebaseAdmin = idp.NewAdminClient(firebaseConfig.ApiKey, firebaseClient, utils.GetEnv("MARBLE_APP_URL", ""))
	}

	uc := usecases.NewUsecases(
		repositories,
		usecases.WithAppName(appName),
		usecases.WithApiVersion(config.Version),
		usecases.WithLicense(license),
		usecases.WithFirebaseAdmin(firebaseAdmin != nil, firebaseAdmin),
		usecases.WithAllowInsecureTenantOIDC(utils.GetEnv("ENV", "production") == "development"),
	)

	return runBootstrap(ctx, uc.NewSeedUseCase(), cfg)
}

func runBootstrap(ctx context.Context, seedUsecase usecases.SeedUseCase, cfg bootstrapConfig) error {
	if err := validateBootstrapOIDC(seedUsecase, cfg); err != nil {
		return errors.Wrap(err, "invalid organization OIDC configuration")
	}

	org, err := seedUsecase.CreateOrgAndUser(ctx, models.InitOrgInput{OrgName: cfg.orgName})
	if err != nil {
		return errors.Wrap(err, "could not create organization")
	}

	var requirements usecases.TenantOIDCRequirements

	if cfg.tenantOnly {
		requirements = usecases.TenantOIDCRequirements{Usable: true, AdminEmail: cfg.orgAdminEmail}
	}

	switch {
	case cfg.oidc != nil:
		err = seedUsecase.EnsureTenantOIDC(ctx, org.TenantId, cfg.oidc.input, cfg.oidc.domains, requirements)
	case cfg.tenantOnly:
		err = seedUsecase.CheckTenantOIDCRequirements(ctx, org.TenantId, requirements)
	}

	if err != nil {
		if cfg.tenantOnly && errors.Is(err, models.BadParameterError) {
			return errors.Wrapf(err, "users could not log in to the organization with AUTH_PROVIDER=%s, fix it with the -oidc-* flags", auth.TenantOIDCOnly)
		}
		return errors.Wrap(err, "could not configure organization OIDC")
	}

	if cfg.orgAdminEmail == "" {
		return nil
	}

	if _, err := seedUsecase.CreateOrgAndUser(ctx, models.InitOrgInput{OrgName: cfg.orgName, AdminEmail: cfg.orgAdminEmail}); err != nil {
		return errors.Wrap(err, "could not create organization admin")
	}

	return nil
}

func validateBootstrapOIDC(seedUsecase usecases.SeedUseCase, cfg bootstrapConfig) error {
	switch {
	case cfg.oidc != nil:
		if cfg.tenantOnly && cfg.oidc.input != nil && !cfg.oidc.input.SsoEnabled {
			return errors.Newf("-oidc-sso-enabled cannot be false when AUTH_PROVIDER is %s, nobody could log in", auth.TenantOIDCOnly)
		}

		_, err := seedUsecase.ValidateTenantOIDC(cfg.oidc.input, cfg.oidc.domains)

		return err

	case cfg.tenantOnly:
		_, err := seedUsecase.ValidateTenantOIDC(nil, nil)

		return err
	}

	return nil
}
