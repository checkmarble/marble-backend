package webhooks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type webhooksRepository interface {
	CreateWebhook(ctx context.Context, exec repositories.Executor, webhook models.NewWebhook) error
	GetWebhook(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.NewWebhook, error)
	GetWebhookIncludingDeleted(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.NewWebhook, error)
	ListWebhooks(ctx context.Context, exec repositories.Executor, orgId uuid.UUID) ([]models.NewWebhook, error)
	UpdateWebhook(ctx context.Context, exec repositories.Executor, id uuid.UUID, update models.NewWebhookUpdate) error
	DeleteWebhook(ctx context.Context, exec repositories.Executor, id uuid.UUID) error
	AddWebhookSecret(ctx context.Context, exec repositories.Executor, secret models.NewWebhookSecret) error
	ListActiveWebhookSecrets(ctx context.Context, exec repositories.Executor, webhookId uuid.UUID) ([]models.NewWebhookSecret, error)
	ListAllWebhookSecrets(ctx context.Context, exec repositories.Executor, webhookId uuid.UUID) ([]models.NewWebhookSecret, error)
	GetWebhookSecret(ctx context.Context, exec repositories.Executor, secretId uuid.UUID) (models.NewWebhookSecret, error)
	RevokeWebhookSecret(ctx context.Context, exec repositories.Executor, secretId uuid.UUID) error
	ExpireWebhookSecrets(ctx context.Context, exec repositories.Executor, webhookId uuid.UUID, expiresAt time.Time) error
	CountPermanentWebhookSecrets(ctx context.Context, exec repositories.Executor, webhookId uuid.UUID) (int, error)
	ListWebhookDeliveries(ctx context.Context, exec repositories.Executor, orgId uuid.UUID,
		filters models.WebhookDeliveryFilters, offsetId *uuid.UUID, limit int) ([]models.WebhookDelivery, error)
	GetWebhookDeliveryWithEvent(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.WebhookDeliveryDetail, error)
}

type enforceSecurityWebhook interface {
	CanCreateWebhook(ctx context.Context, organizationId uuid.UUID) error
	CanReadWebhook(ctx context.Context, webhook models.Webhook) error
	CanModifyWebhook(ctx context.Context, webhook models.Webhook) error
	CanReadWebhookDeliveries(ctx context.Context, organizationId uuid.UUID) error
}

type webhookEndpointValidator interface {
	ValidateEndpoint(ctx context.Context, url string) error
}

type WebhooksUsecase struct {
	enforceSecurity    enforceSecurityWebhook
	executorFactory    executor_factory.ExecutorFactory
	transactionFactory executor_factory.TransactionFactory
	webhookRepository  webhooksRepository
	endpointValidator  webhookEndpointValidator
}

func NewWebhooksUsecase(
	enforceSecurity enforceSecurityWebhook,
	executorFactory executor_factory.ExecutorFactory,
	transactionFactory executor_factory.TransactionFactory,
	webhookRepository webhooksRepository,
	endpointValidator webhookEndpointValidator,
) WebhooksUsecase {
	return WebhooksUsecase{
		enforceSecurity:    enforceSecurity,
		executorFactory:    executorFactory,
		transactionFactory: transactionFactory,
		webhookRepository:  webhookRepository,
		endpointValidator:  endpointValidator,
	}
}

// adaptNewWebhookToLegacy converts a NewWebhook to the legacy Webhook format
// used by existing DTOs and handlers.
func adaptNewWebhookToLegacy(nw models.NewWebhook) models.Webhook {
	var httpTimeout *int
	if nw.HttpTimeoutSeconds > 0 {
		httpTimeout = &nw.HttpTimeoutSeconds
	}

	return models.Webhook{
		Id:                nw.Id.String(),
		OrganizationId:    nw.OrganizationId,
		EventTypes:        nw.EventTypes,
		Url:               nw.Url,
		HttpTimeout:       httpTimeout,
		RateLimit:         nw.RateLimit,
		RateLimitDuration: nw.RateLimitDurationSeconds,
		Secrets:           pure_utils.Map(nw.Secrets, adaptNewSecretToLegacy),
	}
}

// adaptNewSecretToLegacy converts a NewWebhookSecret to the legacy Secret format.
func adaptNewSecretToLegacy(s models.NewWebhookSecret) models.Secret {
	secret := models.Secret{
		CreatedAt: s.CreatedAt.Format(time.RFC3339),
		Uid:       s.Id.String(),
		Value:     s.Value,
	}
	if s.ExpiresAt != nil {
		secret.ExpiresAt = s.ExpiresAt.Format(time.RFC3339)
	}
	if s.RevokedAt != nil {
		secret.DeletedAt = s.RevokedAt.Format(time.RFC3339)
	}
	return secret
}

// generateSecretValue generates a random 32-byte hex-encoded secret.
func generateSecretValue() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", errors.Wrap(err, "failed to generate secret")
	}
	return hex.EncodeToString(bytes), nil
}

func (usecase WebhooksUsecase) ListWebhooks(ctx context.Context, organizationId uuid.UUID) ([]models.Webhook, error) {
	exec := usecase.executorFactory.NewExecutor()
	newWebhooks, err := usecase.webhookRepository.ListWebhooks(ctx, exec, organizationId)
	if err != nil {
		return nil, errors.Wrap(err, "error listing webhooks")
	}

	webhooks := make([]models.Webhook, 0, len(newWebhooks))
	for _, nw := range newWebhooks {
		// Fetch all secrets (including revoked) for internal API
		secrets, err := usecase.webhookRepository.ListAllWebhookSecrets(ctx, exec, nw.Id)
		if err != nil {
			return nil, errors.Wrap(err, "error listing webhook secrets")
		}
		nw.Secrets = secrets

		webhook := adaptNewWebhookToLegacy(nw)
		if err := usecase.enforceSecurity.CanReadWebhook(ctx, webhook); err != nil {
			return nil, err
		}
		webhooks = append(webhooks, webhook)
	}

	return webhooks, nil
}

func (usecase WebhooksUsecase) RegisterWebhook(
	ctx context.Context,
	organizationId uuid.UUID,
	input models.WebhookRegister,
) (models.Webhook, error) {
	err := usecase.enforceSecurity.CanCreateWebhook(ctx, organizationId)
	if err != nil {
		return models.Webhook{}, err
	}

	if err = input.Validate(); err != nil {
		return models.Webhook{}, err
	}

	return usecase.registerWebhookNew(ctx, organizationId, input)
}

func (usecase WebhooksUsecase) registerWebhookNew(
	ctx context.Context,
	organizationId uuid.UUID,
	input models.WebhookRegister,
) (models.Webhook, error) {
	// Validate endpoint reachability before creating
	if err := usecase.endpointValidator.ValidateEndpoint(ctx, input.Url); err != nil {
		return models.Webhook{}, errors.Wrap(err, "webhook endpoint unreachable")
	}

	webhookId := pure_utils.NewId()
	httpTimeout := 30 // default
	if input.HttpTimeout != nil {
		httpTimeout = *input.HttpTimeout
	}

	// Generate secret before transaction
	secretValue, err := generateSecretValue()
	if err != nil {
		return models.Webhook{}, err
	}

	newWebhook := models.NewWebhook{
		Id:                       webhookId,
		OrganizationId:           organizationId,
		Url:                      input.Url,
		EventTypes:               input.EventTypes,
		HttpTimeoutSeconds:       httpTimeout,
		RateLimit:                input.RateLimit,
		RateLimitDurationSeconds: input.RateLimitDuration,
		Enabled:                  true,
		CreatedAt:                time.Now(),
		UpdatedAt:                time.Now(),
	}

	secret := models.NewWebhookSecret{
		Id:        pure_utils.NewId(),
		WebhookId: webhookId,
		Value:     secretValue,
		CreatedAt: time.Now(),
	}

	// Create webhook and secret in a single transaction
	err = usecase.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		if err := usecase.webhookRepository.CreateWebhook(ctx, tx, newWebhook); err != nil {
			return errors.Wrap(err, "error creating webhook")
		}
		if err := usecase.webhookRepository.AddWebhookSecret(ctx, tx, secret); err != nil {
			return errors.Wrap(err, "error adding webhook secret")
		}
		return nil
	})
	if err != nil {
		return models.Webhook{}, err
	}

	newWebhook.Secrets = []models.NewWebhookSecret{secret}
	return adaptNewWebhookToLegacy(newWebhook), nil
}

func (usecase WebhooksUsecase) GetWebhook(ctx context.Context, organizationId uuid.UUID, webhookId string) (models.Webhook, error) {
	exec := usecase.executorFactory.NewExecutor()

	id, err := uuid.Parse(webhookId)
	if err != nil {
		return models.Webhook{}, models.NotFoundError
	}

	newWebhook, err := usecase.webhookRepository.GetWebhook(ctx, exec, id)
	if err != nil {
		return models.Webhook{}, models.NotFoundError
	}

	// Return all secrets (including revoked) for the internal API
	secrets, err := usecase.webhookRepository.ListAllWebhookSecrets(ctx, exec, id)
	if err != nil {
		return models.Webhook{}, errors.Wrap(err, "error listing webhook secrets")
	}
	newWebhook.Secrets = secrets

	webhook := adaptNewWebhookToLegacy(newWebhook)
	if err = usecase.enforceSecurity.CanReadWebhook(ctx, webhook); err != nil {
		return models.Webhook{}, err
	}
	return webhook, nil
}

func (usecase WebhooksUsecase) DeleteWebhook(ctx context.Context, organizationId uuid.UUID, webhookId string) error {
	exec := usecase.executorFactory.NewExecutor()

	id, err := uuid.Parse(webhookId)
	if err != nil {
		return models.NotFoundError
	}

	newWebhook, err := usecase.webhookRepository.GetWebhook(ctx, exec, id)
	if err != nil {
		return models.NotFoundError
	}

	webhook := adaptNewWebhookToLegacy(newWebhook)
	if err = usecase.enforceSecurity.CanModifyWebhook(ctx, webhook); err != nil {
		return err
	}

	err = usecase.webhookRepository.DeleteWebhook(ctx, exec, id)
	return errors.Wrap(err, "error deleting webhook")
}

func (usecase WebhooksUsecase) UpdateWebhook(ctx context.Context, organizationId uuid.UUID,
	webhookId string, input models.WebhookUpdate,
) (models.Webhook, error) {
	if err := input.Validate(); err != nil {
		return models.Webhook{}, err
	}

	// Validate new URL if being changed
	if input.Url != nil {
		if err := usecase.endpointValidator.ValidateEndpoint(ctx, *input.Url); err != nil {
			return models.Webhook{}, errors.Wrap(err, "webhook endpoint validation failed")
		}
	}

	exec := usecase.executorFactory.NewExecutor()

	id, err := uuid.Parse(webhookId)
	if err != nil {
		return models.Webhook{}, models.NotFoundError
	}

	newWebhook, err := usecase.webhookRepository.GetWebhook(ctx, exec, id)
	if err != nil {
		return models.Webhook{}, models.NotFoundError
	}

	webhook := adaptNewWebhookToLegacy(newWebhook)
	if err = usecase.enforceSecurity.CanModifyWebhook(ctx, webhook); err != nil {
		return models.Webhook{}, err
	}

	// Convert legacy update to new update format
	update := models.NewWebhookUpdate{
		EventTypes: input.EventTypes,
		Url:        input.Url,
	}
	if input.HttpTimeout != nil {
		update.HttpTimeoutSeconds = input.HttpTimeout
	}
	if input.RateLimit != nil {
		update.RateLimit = input.RateLimit
	}
	if input.RateLimitDuration != nil {
		update.RateLimitDurationSeconds = input.RateLimitDuration
	}

	if err := usecase.webhookRepository.UpdateWebhook(ctx, exec, id, update); err != nil {
		return models.Webhook{}, errors.Wrap(err, "error updating webhook")
	}

	// Fetch updated webhook with secrets (including revoked for internal API)
	updatedWebhook, err := usecase.webhookRepository.GetWebhook(ctx, exec, id)
	if err != nil {
		return models.Webhook{}, errors.Wrap(err, "error fetching updated webhook")
	}

	secrets, err := usecase.webhookRepository.ListAllWebhookSecrets(ctx, exec, id)
	if err != nil {
		return models.Webhook{}, errors.Wrap(err, "error listing webhook secrets")
	}
	updatedWebhook.Secrets = secrets

	return adaptNewWebhookToLegacy(updatedWebhook), nil
}

// CreateWebhookSecret generates a new secret for a webhook.
// If expireExistingInDays is provided, sets expiration on all existing non-revoked secrets without expiration.
func (usecase WebhooksUsecase) CreateWebhookSecret(
	ctx context.Context,
	webhookId uuid.UUID,
	expireExistingInDays *int,
) (models.Secret, error) {
	exec := usecase.executorFactory.NewExecutor()

	// Get webhook to check permissions
	newWebhook, err := usecase.webhookRepository.GetWebhook(ctx, exec, webhookId)
	if err != nil {
		return models.Secret{}, models.NotFoundError
	}

	webhook := adaptNewWebhookToLegacy(newWebhook)
	if err = usecase.enforceSecurity.CanModifyWebhook(ctx, webhook); err != nil {
		return models.Secret{}, err
	}

	// Generate new secret
	secretValue, err := generateSecretValue()
	if err != nil {
		return models.Secret{}, err
	}

	newSecret := models.NewWebhookSecret{
		Id:        pure_utils.NewId(),
		WebhookId: webhookId,
		Value:     secretValue,
		CreatedAt: time.Now(),
	}

	// Create secret and optionally expire existing ones in a transaction
	err = usecase.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		// Expire existing secrets if requested
		if expireExistingInDays != nil {
			expiresAt := time.Now().AddDate(0, 0, *expireExistingInDays)
			if err := usecase.webhookRepository.ExpireWebhookSecrets(ctx, tx, webhookId, expiresAt); err != nil {
				return errors.Wrap(err, "error expiring existing secrets")
			}
		}

		if err := usecase.webhookRepository.AddWebhookSecret(ctx, tx, newSecret); err != nil {
			return errors.Wrap(err, "error adding webhook secret")
		}
		return nil
	})
	if err != nil {
		return models.Secret{}, err
	}

	return adaptNewSecretToLegacy(newSecret), nil
}

// RevokeWebhookSecret revokes a webhook secret.
// Fails if this would leave the webhook without any permanent (non-expiring) secrets.
func (usecase WebhooksUsecase) RevokeWebhookSecret(
	ctx context.Context,
	webhookId uuid.UUID,
	secretId uuid.UUID,
) error {
	exec := usecase.executorFactory.NewExecutor()

	// Get webhook to check permissions
	newWebhook, err := usecase.webhookRepository.GetWebhook(ctx, exec, webhookId)
	if err != nil {
		return models.NotFoundError
	}

	webhook := adaptNewWebhookToLegacy(newWebhook)
	if err = usecase.enforceSecurity.CanModifyWebhook(ctx, webhook); err != nil {
		return err
	}

	// Get the secret to verify it belongs to this webhook and check if it's permanent
	secret, err := usecase.webhookRepository.GetWebhookSecret(ctx, exec, secretId)
	if err != nil {
		return models.NotFoundError
	}

	if secret.WebhookId != webhookId {
		return models.NotFoundError
	}

	if secret.RevokedAt != nil {
		return errors.Wrap(models.BadParameterError, "secret is already revoked")
	}

	// Ensure at least one permanent secret remains after revocation
	permanentCount, err := usecase.webhookRepository.CountPermanentWebhookSecrets(ctx, exec, webhookId)
	if err != nil {
		return errors.Wrap(err, "error counting permanent secrets")
	}

	// If revoking a permanent secret, we'll have one less
	remainingPermanent := permanentCount
	if secret.ExpiresAt == nil {
		remainingPermanent--
	}

	if remainingPermanent < 1 {
		return errors.Wrap(models.BadParameterError,
			"cannot revoke: webhook must retain at least one permanent (non-expiring) secret")
	}

	if err := usecase.webhookRepository.RevokeWebhookSecret(ctx, exec, secretId); err != nil {
		return errors.Wrap(err, "error revoking secret")
	}

	return nil
}

const (
	defaultDeliveriesLimit  = 50
	maxDeliveriesLimit      = 100
	defaultDeliveriesWindow = 7 * 24 * time.Hour
	maxDeliveriesWindow     = 30 * 24 * time.Hour
	// A client asking for the last 30 days computes "from" before the server picks the default "to": the range
	// then exceeds 30 days by the request latency and any clock skew, which must not be rejected.
	deliveriesWindowTolerance = time.Minute
)

// ListDeliveries returns a page of the organization's webhook deliveries, newest first.
func (usecase WebhooksUsecase) ListDeliveries(
	ctx context.Context,
	organizationId uuid.UUID,
	filters models.WebhookDeliveryFilters,
	offsetId *uuid.UUID,
	limit int,
) (models.Paginated[models.WebhookDelivery], error) {
	if err := usecase.enforceSecurity.CanReadWebhookDeliveries(ctx, organizationId); err != nil {
		return models.Paginated[models.WebhookDelivery]{}, err
	}

	if filters.To.IsZero() {
		filters.To = time.Now()
	}
	if filters.From.IsZero() {
		filters.From = filters.To.Add(-defaultDeliveriesWindow)
	}
	if !filters.From.Before(filters.To) {
		return models.Paginated[models.WebhookDelivery]{},
			errors.Wrap(models.BadParameterError, "\"from\" must be before \"to\"")
	}
	if filters.To.Sub(filters.From) > maxDeliveriesWindow+deliveriesWindowTolerance {
		return models.Paginated[models.WebhookDelivery]{},
			errors.Wrap(models.BadParameterError, "the date range must not exceed 30 days")
	}

	switch {
	case limit < 0:
		return models.Paginated[models.WebhookDelivery]{},
			errors.Wrap(models.BadParameterError, "limit must not be negative")
	case limit == 0:
		limit = defaultDeliveriesLimit
	case limit > maxDeliveriesLimit:
		return models.Paginated[models.WebhookDelivery]{},
			errors.Wrapf(models.BadParameterError, "limit must not exceed %d", maxDeliveriesLimit)
	}

	exec := usecase.executorFactory.NewExecutor()

	// A deleted endpoint keeps its deliveries in the log, so filtering on it must keep working.
	if filters.WebhookId != nil {
		webhook, err := usecase.webhookRepository.GetWebhookIncludingDeleted(ctx, exec, *filters.WebhookId)
		if err != nil {
			if errors.Is(err, models.NotFoundError) {
				return models.Paginated[models.WebhookDelivery]{},
					errors.Wrap(models.NotFoundError, "webhook not found")
			}
			return models.Paginated[models.WebhookDelivery]{}, errors.Wrap(err, "error getting webhook")
		}
		if webhook.OrganizationId != organizationId {
			return models.Paginated[models.WebhookDelivery]{}, models.ForbiddenError
		}
	}

	// Fetch one extra row to know whether there is a next page.
	deliveries, err := usecase.webhookRepository.ListWebhookDeliveries(ctx, exec, organizationId, filters, offsetId, limit+1)
	if err != nil {
		return models.Paginated[models.WebhookDelivery]{}, errors.Wrap(err, "error listing webhook deliveries")
	}

	hasNextPage := len(deliveries) > limit
	if hasNextPage {
		deliveries = deliveries[:limit]
	}
	return models.Paginated[models.WebhookDelivery]{Items: deliveries, HasNextPage: hasNextPage}, nil
}

// GetDelivery returns a delivery with the payload of its event.
func (usecase WebhooksUsecase) GetDelivery(
	ctx context.Context,
	organizationId uuid.UUID,
	id uuid.UUID,
) (models.WebhookDeliveryDetail, error) {
	if err := usecase.enforceSecurity.CanReadWebhookDeliveries(ctx, organizationId); err != nil {
		return models.WebhookDeliveryDetail{}, err
	}

	exec := usecase.executorFactory.NewExecutor()
	detail, err := usecase.webhookRepository.GetWebhookDeliveryWithEvent(ctx, exec, id)
	if err != nil {
		return models.WebhookDeliveryDetail{}, errors.Wrap(err, "error getting webhook delivery")
	}

	// Deliveries created before the log columns existed have no organization and are not exposed.
	if detail.Delivery.OrganizationId == nil {
		return models.WebhookDeliveryDetail{}, errors.Wrap(models.NotFoundError, "webhook delivery not found")
	}
	if *detail.Delivery.OrganizationId != organizationId {
		return models.WebhookDeliveryDetail{}, models.ForbiddenError
	}

	return detail, nil
}
