package utils

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"
	"github.com/hashicorp/go-set/v2"

	crdberrors "github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
)

type AuthType int

const (
	FederatedBearerToken AuthType = iota
	PublicApiKey
	ApiKeyAsBearerToken
	ScreeningIndexerToken
	// PersonalAccessToken does not read any credential, it lets the route accept
	// API keys that are personal access tokens, which are refused otherwise.
	PersonalAccessToken
)

const screeningIndexerTokenPrefix = "Token "

func ParseApiKeyHeader(header http.Header) string {
	return strings.TrimSpace(header.Get("X-API-Key"))
}

func identityAttr(identity models.Identity) (attr slog.Attr, ok bool) {
	if identity.ApiKeyName != "" {
		return slog.String("ApiKeyName", identity.ApiKeyName), true
	}
	if identity.Email != "" {
		return slog.String("Email", identity.Email), true
	}
	return slog.Attr{}, false
}

type tokenAndKeyValidator interface {
	ValidateTokenOrKey(ctx context.Context, marbleToken, apiKey string, clientIp net.IP) (models.Credentials, error)
}

type Authentication struct {
	validator             tokenAndKeyValidator
	screeningIndexerToken string
}

// AuthedBy authenticates the request and requires an active role binding on the
// organization of the credentials.
func (a *Authentication) AuthedBy(methods ...AuthType) gin.HandlerFunc {
	authenticate := a.Authenticate(methods...)
	requireActiveBinding := a.RequireActiveBinding()

	return func(c *gin.Context) {
		authenticate(c)
		if c.IsAborted() {
			return
		}

		requireActiveBinding(c)
	}
}

// Authenticate only establishes the identity of the caller. Routes using it alone
// must not rely on the credentials to grant access to the organization.
func (a *Authentication) Authenticate(methods ...AuthType) gin.HandlerFunc {
	return func(c *gin.Context) {
		// If the middleware is executing, but no route was matched, we
		// short-circuit with a 404.
		if c.FullPath() == "" {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}

		ctx := c.Request.Context()

		key := ""
		jwtToken := ""

		if slices.Contains(methods, ScreeningIndexerToken) {
			token, err := ParseAuthorizationTokenHeader(c.Request.Header)
			if err != nil {
				_ = c.Error(crdberrors.Errorf("could not parse authorization header: %w", err))
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			if token != "" && token == a.screeningIndexerToken {
				return
			}
		}

		if slices.Contains(methods, PublicApiKey) {
			key = ParseApiKeyHeader(c.Request.Header)
		}

		if key == "" && slices.Contains(methods, ApiKeyAsBearerToken) {
			token, err := ParseAuthorizationBearerHeader(c.Request.Header)
			if err != nil {
				_ = c.Error(crdberrors.Errorf("could not parse authorization header: %w", err))
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			key = token
		}

		if slices.Contains(methods, FederatedBearerToken) {
			token, err := ParseAuthorizationBearerHeader(c.Request.Header)
			if err != nil {
				_ = c.Error(crdberrors.Errorf("could not parse authorization header: %w", err))
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			jwtToken = token
		}

		if key == "" && jwtToken == "" {
			_ = c.Error(crdberrors.Errorf("missing authentication method"))
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}

		credentials, err := a.validator.ValidateTokenOrKey(ctx, jwtToken, key, ClientIpFromRequest(c.Request))
		if err != nil {
			if errors.Is(err, models.NotFoundError) ||
				errors.Is(err, models.UnAuthorizedError) {
				_ = c.Error(crdberrors.Errorf("validator.Validate error: %w", err))
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}

			if errors.Is(err, models.ForbiddenError) {
				_ = c.Error(crdberrors.Errorf("validator.Validate error: %w", err))
				c.AbortWithStatus(http.StatusForbidden)
				return
			}

			LogAndReportSentryError(ctx, err)
			LoggerFromContext(ctx).ErrorContext(ctx, "errors while validating token", "error", err)

			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}

		if credentials.PersonalAccessToken && !slices.Contains(methods, PersonalAccessToken) {
			_ = c.Error(crdberrors.Errorf("personal access tokens are not accepted on this route: %w", models.ForbiddenError))
			c.AbortWithStatus(http.StatusForbidden)
			return
		}

		activeRoles := set.New[models.Role](len(credentials.RoleBindings))
		for _, binding := range credentials.RoleBindings {
			if binding.IsActive(credentials.RoleBindingBundle) {
				if role := binding.RoleName(); role != "" {
					activeRoles.Insert(role)
				}
			}
		}

		newContext := context.WithValue(ctx, ContextKeyCredentials, credentials)
		if attr, ok := identityAttr(credentials.ActorIdentity); ok {
			logger := LoggerFromContext(newContext).
				With(attr).
				With(slog.Any("Roles", activeRoles.Slice()))
			c.Request = c.Request.WithContext(context.WithValue(newContext, ContextKeyLogger, logger))
		}
	}
}

// RequireActiveBinding rejects credentials bound to an organization where none of
// their role bindings is active for this request (second factor, network, time
// windows failing), since they would otherwise grant access to the organization.
func (a *Authentication) RequireActiveBinding() gin.HandlerFunc {
	return func(c *gin.Context) {
		creds, _ := CredentialsFromCtx(c.Request.Context())

		if creds.OrganizationId != uuid.Nil && !creds.HasActiveBinding() {
			_ = c.Error(crdberrors.Errorf("no active role binding for this request: %w", models.ForbiddenError))
			c.AbortWithStatus(http.StatusForbidden)
		}
	}
}

func NewAuthentication(validator tokenAndKeyValidator, screeningIndexerToken string) Authentication {
	return Authentication{
		validator:             validator,
		screeningIndexerToken: screeningIndexerToken,
	}
}

func ParseAuthorizationBearerHeader(header http.Header) (string, error) {
	authorization := header.Get("Authorization")
	if authorization == "" {
		return "", nil
	}

	authHeader := strings.Split(header.Get("Authorization"), "Bearer ")
	if len(authHeader) != 2 {
		return "", crdberrors.Errorf("malformed token: %w", models.UnAuthorizedError)
	}
	return authHeader[1], nil
}

func ParseAuthorizationTokenHeader(header http.Header) (string, error) {
	authorization := header.Get("Authorization")
	if authorization == "" {
		return "", nil
	}

	token, found := strings.CutPrefix(authorization, screeningIndexerTokenPrefix)
	if !found {
		return "", crdberrors.Errorf("malformed token: %w", models.UnAuthorizedError)
	}
	return token, nil
}
