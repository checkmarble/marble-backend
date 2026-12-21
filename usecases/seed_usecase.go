package usecases

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/idp"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/organization"
	"github.com/checkmarble/marble-backend/usecases/tracking"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"

	"github.com/cockroachdb/errors"
)

type SeedUseCase struct {
	transactionFactory      executor_factory.TransactionFactory
	executorFactory         executor_factory.ExecutorFactory
	userRepository          repositories.UserRepository
	grantRepository         repositories.GrantRepository
	organizationCreator     organization.OrganizationCreator
	organizationRepository  repositories.OrganizationRepository
	customListRepository    repositories.CustomListRepository
	tenantRepository        repositories.TenantRepository
	tenantOIDCRepository    repositories.TenantOIDCRepository
	firebaseAdmin           idp.Adminer
	ssoEnabled              bool
	allowInsecureTenantOIDC bool
}

func (usecase *SeedUseCase) SeedMarbleAdmins(ctx context.Context, firstMarbleAdminEmail string) error {
	exec := usecase.executorFactory.NewExecutor()
	logger := utils.LoggerFromContext(ctx)

	var userID string
	err := usecase.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		var err error
		userID, err = usecase.userRepository.CreateUser(ctx, tx, models.CreateUser{
			Email:        firstMarbleAdminEmail,
			RoleBindings: models.NativeRoleBindings([]models.Role{models.MARBLE_ADMIN}),
		})
		return err
	})

	// ignore user already added
	if err != nil && !repositories.IsUniqueViolationError(err) {
		return err
	}
	if err != nil {
		user, findErr := usecase.userRepository.UserByEmail(ctx, exec, firstMarbleAdminEmail)
		if findErr != nil {
			return findErr
		}
		userID = string(user.UserId)
	}
	if err := repositories.ExecBuilder(ctx, exec, repositories.NewQueryBuilder().
		Insert("grants").
		Columns("id", "principal_type", "principal_id", "principal_authority", "role").
		Values(pure_utils.NewId(), "user", userID, "marble", models.MARBLE_ADMIN.String()).
		Suffix("ON CONFLICT DO NOTHING")); err != nil {
		return err
	}
	logger.InfoContext(ctx, fmt.Sprintf("Created marble admin user with email %s (or already exists)", firstMarbleAdminEmail))

	// Mirror the API user-creation path and create the user in Firebase too. This is
	// idempotent (the Firebase client skips creation when the user already exists), so it
	// is safe to run on every startup and heals users that exist in DB but not in Firebase.
	if err := usecase.createFirebaseUser(ctx, firstMarbleAdminEmail); err != nil {
		return err
	}
	return nil
}

// createFirebaseUser creates the user in Firebase if a Firebase admin client is configured.
// It is a no-op when Firebase is not configured, and idempotent otherwise.
func (usecase *SeedUseCase) createFirebaseUser(ctx context.Context, email string) error {
	if usecase.firebaseAdmin == nil {
		return nil
	}
	// Seeded users have no first/last name, so use the email as the Firebase display name
	// (the Firebase client rejects an empty display name).
	if err := usecase.firebaseAdmin.CreateUser(ctx, email, email); err != nil {
		return errors.Wrap(err, "could not create Firebase user")
	}
	return nil
}

// This method is supposed to be used as a script when starting the server, not from the API
// Hence it does not enforce any authorization, since there is also no user credentials context
func (usecase *SeedUseCase) CreateOrgAndUser(ctx context.Context, input models.InitOrgInput) (models.Organization, error) {
	if input.OrgName == "" {
		return models.Organization{}, errors.New("Cannot create organization or org admin with empty name in CreateOrgAndUser")
	}
	if input.AdminEmail != "" {
		address, err := mail.ParseAddress(input.AdminEmail)
		if err != nil {
			return models.Organization{}, errors.New(fmt.Sprintf("Invalid email address %s in CreateOrgAndUser", input.AdminEmail))
		}

		input.AdminEmail = strings.ToLower(address.Address)
	}
	logger := utils.LoggerFromContext(ctx)
	exec := usecase.executorFactory.NewExecutor()

	var targetOrg models.Organization
	allOrgs, err := usecase.organizationRepository.AllOrganizations(ctx, exec)
	if err != nil {
		return models.Organization{}, err
	}
	for _, org := range allOrgs {
		if org.Name == input.OrgName {
			targetOrg = org
			logger.InfoContext(
				ctx,
				fmt.Sprintf("Organization %s already exists for name %s", targetOrg.Id, input.OrgName),
			)
			break
		}
	}

	if targetOrg.Id == uuid.Nil {
		targetOrg, err = usecase.organizationCreator.CreateOrganization(ctx, models.CreateOrganizationInput{
			Name: input.OrgName,
		})
		if err != nil && !repositories.IsUniqueViolationError(err) {
			return models.Organization{}, err
		}
		logger.InfoContext(
			ctx,
			fmt.Sprintf("Created organization %s with name %s", targetOrg.Id, input.OrgName),
		)
	}

	if input.AdminEmail != "" {
		var userID string
		err := usecase.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
			var err error
			userID, err = usecase.userRepository.CreateUser(ctx, tx, models.CreateUser{
				Email:          input.AdminEmail,
				OrganizationId: targetOrg.Id,
				RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
			})

			return err
		})
		userAlreadyExists := repositories.IsUniqueViolationError(err)
		if err != nil && !userAlreadyExists {
			return models.Organization{}, err
		}
		if userAlreadyExists {
			user, findErr := usecase.userRepository.UserByEmail(ctx, exec, input.AdminEmail)
			if findErr != nil {
				return models.Organization{}, findErr
			}
			if user.OrganizationId != targetOrg.Id {
				return models.Organization{}, errors.Wrap(models.ConflictError,
					"admin user already belongs to another organization")
			}
			userID = string(user.UserId)
		}
		if err := usecase.grantRepository.EnsureTenantAdminForOrganization(ctx, exec, userID, targetOrg.Id); err != nil {
			return models.Organization{}, errors.Wrap(err, "could not create tenant admin grant")
		}

		if userAlreadyExists {
			logger.InfoContext(
				ctx,
				fmt.Sprintf("Admin user with email %s already exists for organization %s", input.AdminEmail, targetOrg.Id),
			)
		} else {
			logger.InfoContext(
				ctx,
				fmt.Sprintf("Created admin user for organization %s with email %s", targetOrg.Id, input.AdminEmail),
			)
			tracking.TrackEventWithUserId(ctx, models.AnalyticsUserSetup, models.UserId(userID),
				map[string]any{
					"user_id": userID,
					"email":   input.AdminEmail,
					"org_id":  targetOrg.Id,
				},
			)
		}

		if err := usecase.createFirebaseUser(ctx, input.AdminEmail); err != nil {
			return models.Organization{}, err
		}
	}

	return targetOrg, nil
}

// ValidateTenantOIDC checks everything EnsureTenantOIDC can check without the database, so callers
// can reject bad input before creating anything. A nil input only validates the domains.
func (usecase *SeedUseCase) ValidateTenantOIDC(input *TenantOIDCConfigurationInput, domains []string) ([]string, error) {
	if !usecase.ssoEnabled {
		return nil, errors.Wrap(models.ForbiddenError, "SSO is not enabled by the deployment license")
	}

	if input != nil {
		if input.ClientSecret == nil {
			return nil, errors.Wrap(models.BadParameterError, "OIDC client secret is required")
		}
		if err := validateTenantOIDCConfiguration(*input, usecase.allowInsecureTenantOIDC); err != nil {
			return nil, err
		}
	}

	normalizedDomains := make([]string, 0, len(domains))

	for _, domain := range domains {
		normalized, err := normalizeTenantDomain(domain)
		if err != nil {
			return nil, errors.Wrapf(err, "invalid domain %s", domain)
		}

		normalizedDomains = append(normalizedDomains, normalized)
	}

	return normalizedDomains, nil
}

// EnsureTenantOIDC declaratively applies an OIDC configuration and its domains to a tenant. Like
// the other seeding methods, it is meant to run outside of the API and does not check credentials.
// A non-nil input replaces the whole configuration, while a nil input keeps the stored one. Domains
// already attached to the tenant are kept, so running it again is a no-op. Nothing is written if
// the result does not meet the requirements.
func (usecase *SeedUseCase) EnsureTenantOIDC(ctx context.Context, tenantId uuid.UUID, input *TenantOIDCConfigurationInput,
	domains []string, requirements TenantOIDCRequirements,
) error {
	normalizedDomains, err := usecase.ValidateTenantOIDC(input, domains)
	if err != nil {
		return err
	}

	logger := utils.LoggerFromContext(ctx)

	return usecase.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		if err := usecase.tenantRepository.LockAndValidateUpdate(ctx, tx, tenantId); err != nil {
			return err
		}

		if input != nil {
			config := buildTenantOIDCConfiguration(tenantId, *input, *input.ClientSecret)

			if err := usecase.tenantOIDCRepository.UpsertTenantOIDCConfiguration(ctx, tx, config); err != nil {
				return errors.Wrap(err, "could not save tenant OIDC configuration")
			}

			logger.InfoContext(ctx, fmt.Sprintf("Saved OIDC configuration for tenant %s with issuer %s", tenantId, config.Issuer))
		}

		existingDomains, err := usecase.tenantOIDCRepository.ListTenantDomains(ctx, tx, tenantId)
		if err != nil {
			return err
		}

		knownDomains := make(map[string]struct{}, len(existingDomains))

		for _, domain := range existingDomains {
			knownDomains[domain.Domain] = struct{}{}
		}

		now := time.Now()

		for _, domain := range normalizedDomains {
			if _, ok := knownDomains[domain]; ok {
				continue
			}

			err := usecase.tenantOIDCRepository.CreateTenantDomain(ctx, tx, models.TenantDomain{
				Id:         pure_utils.NewId(),
				TenantId:   tenantId,
				Domain:     domain,
				VerifiedAt: now,
				CreatedAt:  now,
			})
			if err != nil {
				if errors.Is(err, models.ConflictError) {
					return errors.Wrapf(err, "domain %s is already attached to another tenant", domain)
				}
				return err
			}

			knownDomains[domain] = struct{}{}

			logger.InfoContext(ctx, fmt.Sprintf("Attached domain %s to tenant %s", domain, tenantId))
		}

		return usecase.checkTenantOIDCRequirements(ctx, tx, tenantId, requirements)
	})
}

// TenantOIDCRequirements describes what a tenant OIDC setup must allow once the bootstrap is done,
// so the seeding fails instead of leaving a tenant nobody can log in to.
type TenantOIDCRequirements struct {
	Usable     bool
	AdminEmail string
}

func (usecase *SeedUseCase) CheckTenantOIDCRequirements(ctx context.Context, tenantId uuid.UUID, requirements TenantOIDCRequirements) error {
	return usecase.checkTenantOIDCRequirements(ctx, usecase.executorFactory.NewExecutor(), tenantId, requirements)
}

func (usecase *SeedUseCase) checkTenantOIDCRequirements(ctx context.Context, exec repositories.Executor, tenantId uuid.UUID, requirements TenantOIDCRequirements) error {
	if !requirements.Usable && requirements.AdminEmail == "" {
		return nil
	}

	domains, err := usecase.tenantOIDCRepository.ListTenantDomains(ctx, exec, tenantId)
	if err != nil {
		return errors.Wrap(err, "could not list tenant domains")
	}

	if requirements.Usable {
		config, err := usecase.tenantOIDCRepository.GetTenantOIDCConfiguration(ctx, exec, tenantId)

		switch {
		case errors.Is(err, models.NotFoundError):
			return errors.Wrap(models.BadParameterError, "the tenant has no OIDC configuration")
		case err != nil:
			return errors.Wrap(err, "could not read tenant OIDC configuration")
		case !config.SsoEnabled:
			return errors.Wrap(models.BadParameterError, "SSO is disabled in the tenant OIDC configuration")
		case len(domains) == 0:
			return errors.Wrap(models.BadParameterError, "the tenant has no domain attached")
		}
	}

	if requirements.AdminEmail != "" {
		return emailDomainAttached(requirements.AdminEmail, domains)
	}

	return nil
}

func emailDomainAttached(email string, domains []models.TenantDomain) error {
	address, err := mail.ParseAddress(email)
	if err != nil {
		return errors.Wrapf(models.BadParameterError, "invalid email address %s", email)
	}

	_, emailDomain, _ := strings.Cut(address.Address, "@")

	normalized, err := normalizeTenantDomain(emailDomain)
	if err != nil {
		return errors.Wrapf(err, "invalid domain in email address %s", email)
	}

	for _, domain := range domains {
		if domain.Domain == normalized {
			return nil
		}
	}

	return errors.Wrapf(models.BadParameterError, "domain %s of %s is not attached to the tenant", normalized, email)
}
