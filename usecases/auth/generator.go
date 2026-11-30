package auth

import (
	"context"
	"slices"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories/clock"
	"github.com/checkmarble/marble-backend/usecases/tracking"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type marbleRepository interface {
	GetApiKeyByHash(ctx context.Context, hash []byte) (models.ApiKey, error)
	GetOrganizationByID(ctx context.Context, organizationID uuid.UUID) (models.Organization, error)
	ResolveUserIdentity(ctx context.Context, issuer, subject, email string) (models.User, error)
	ResolveUserIdentityForTenant(ctx context.Context, issuer, subject, email string, tenantID uuid.UUID) (models.User, error)
	ActiveGrantsForPrincipal(ctx context.Context, principalType, principalID string) ([]models.RoleBinding, error)
	UpdateUserProfileFromClaims(
		ctx context.Context,
		user models.User,
		profile models.IdentityUpdatableClaims,
	) (models.User, error)
}

type encoder interface {
	EncodeMarbleToken(issuer string, expirationTime time.Time, creds models.Credentials) (string, error)
}

type TokenGenerator interface {
	GenerateToken(ctx context.Context, creds Credentials, intoCredentials models.IntoCredentials,
		claims models.IdentityClaims, organizationID uuid.UUID) (Token, error)
}

type Token struct {
	Credentials      models.Credentials
	Value            string
	Expiration       time.Time
	UsedSecondFactor bool

	// Web app session limits of the selected organization, nil when unset.
	SessionMaxAgeSeconds      *int
	SessionIdleTimeoutSeconds *int
}

type MarbleTokenGenerator struct {
	repository marbleRepository

	clock         clock.Clock
	tokenLifetime time.Duration
	encoder       encoder
}

func NewGenerator(repository marbleRepository, encoder encoder, lifetime time.Duration, clock clock.Clock) TokenGenerator {
	return MarbleTokenGenerator{
		repository:    repository,
		encoder:       encoder,
		tokenLifetime: lifetime,
		clock:         clock,
	}
}

func (g MarbleTokenGenerator) GenerateToken(ctx context.Context, creds Credentials,
	intoCredentials models.IntoCredentials, claims models.IdentityClaims, requestedOrganizationID uuid.UUID,
) (Token, error) {
	expirationTime := g.clock.Now().Add(g.tokenLifetime)
	baseCredentials := intoCredentials.IntoCredentials()
	principalType, principalID := "user", string(baseCredentials.ActorIdentity.UserId)
	if creds.Type == CredentialsApiKey {
		principalType, principalID = "api_key", baseCredentials.ActorIdentity.ApiKeyId
	}
	grants, err := g.repository.ActiveGrantsForPrincipal(ctx, principalType, principalID)
	if err != nil {
		return Token{}, errors.Errorf("ActiveGrantsForPrincipal error: %w", err)
	}

	selectedOrganizationID := requestedOrganizationID
	authTenantID := uuid.Nil
	if creds.Type == CredentialsBearer {
		authTenantID = creds.TenantId
	}
	if creds.Type == CredentialsApiKey {
		selectedOrganizationID = baseCredentials.OrganizationId
	} else if selectedOrganizationID == uuid.Nil && authTenantID == uuid.Nil {
		organizationIDs := []uuid.UUID{}
		hasPlatformGrant := false
		for _, grant := range grants {
			if grant.TenantId == uuid.Nil && grant.OrgId == uuid.Nil {
				hasPlatformGrant = true
			}
			if grant.OrgId != uuid.Nil && !slices.Contains(organizationIDs, grant.OrgId) {
				organizationIDs = append(organizationIDs, grant.OrgId)
			}
		}
		if !hasPlatformGrant && len(organizationIDs) == 1 {
			selectedOrganizationID = organizationIDs[0]
		}
	}

	selectedOrganization := models.Organization{}
	if selectedOrganizationID != uuid.Nil {
		selectedOrganization, err = g.repository.GetOrganizationByID(ctx, selectedOrganizationID)
		if err != nil {
			return Token{}, errors.Errorf("GetOrganizationByID error: %w", err)
		}
		if authTenantID != uuid.Nil && selectedOrganization.TenantId != authTenantID {
			return Token{}, errors.Errorf("%w: organization is outside the authentication tenant", models.ForbiddenError)
		}

		if len(models.ScopeRoleBindings(grants, selectedOrganizationID, selectedOrganization.TenantId)) == 0 {
			return Token{}, errors.Errorf("%w: no access to organization", models.ForbiddenError)
		}
	}

	if len(grants) == 0 {
		return Token{}, errors.Errorf("%w: principal has no active grant", models.ForbiddenError)
	}

	// Role bindings and permissions are informative here: they are resolved
	// again from grants on every authenticated request.
	tokenCredentials := baseCredentials
	tokenCredentials.OrganizationId = selectedOrganizationID
	tokenCredentials.AuthTenantId = authTenantID
	tokenCredentials.RoleBindingBundle = models.RoleBindingBundle{
		UsedSecondFactor:   claims.GetUsedSecondFactor(),
		SecondFactorExempt: claims.GetSecondFactorExempt(),
		ClientIp:           creds.ClientIp,
		// Platform tokens have no organization, and so fall back to UTC.
		Location: selectedOrganization.Timezone(),
	}
	tokenCredentials.RoleBindings = models.ScopeAuthRoleBindings(grants, selectedOrganizationID, selectedOrganization.TenantId, authTenantID)
	// Caveats are evaluated with the generator's clock, which is not kept in
	// the token's credentials.
	bundle := tokenCredentials.RoleBindingBundle
	bundle.Clock = g.clock
	tokenCredentials.Permissions = models.RoleBindingsPermissions(tokenCredentials.RoleBindings, bundle)

	switch creds.Type {
	case CredentialsBearer:
		if selectedOrganizationID != uuid.Nil {
			tracking.Identify(ctx, tokenCredentials.ActorIdentity.UserId, map[string]any{
				"email": tokenCredentials.ActorIdentity.Email,
			})
			tracking.Group(ctx, tokenCredentials.ActorIdentity.UserId,
				selectedOrganizationID, map[string]any{
					"name": selectedOrganization.Name,
				})
			tracking.TrackEventWithUserId(ctx, models.AnalyticsTokenCreated,
				tokenCredentials.ActorIdentity.UserId, map[string]any{
					"organization_id": selectedOrganizationID,
				})
		}
	}

	token, err := g.encoder.EncodeMarbleToken(claims.GetIssuer(), expirationTime, tokenCredentials)
	if err != nil {
		return Token{}, errors.Errorf("encoder.EncodeMarbleToken error: %w", err)
	}
	utils.LoggerFromContext(ctx).InfoContext(ctx, "token created",
		"issuer", claims.GetIssuer(),
		"organization_id", selectedOrganizationID,
		"principal_type", principalType,
		"user_id", tokenCredentials.ActorIdentity.UserId,
	)

	return Token{
		Credentials:               tokenCredentials,
		Value:                     token,
		Expiration:                expirationTime,
		UsedSecondFactor:          claims.GetUsedSecondFactor(),
		SessionMaxAgeSeconds:      selectedOrganization.SessionMaxAgeSeconds,
		SessionIdleTimeoutSeconds: selectedOrganization.SessionIdleTimeoutSeconds,
	}, nil
}
