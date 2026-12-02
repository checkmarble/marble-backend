package webhooks

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
)

type webhookDeliveriesRepository interface {
	ListWebhookDeliveries(ctx context.Context, exec repositories.Executor, filters models.WebhookDeliveryFilters) ([]models.WebhookDeliveryWithEvent, error)
	GetWebhookDeliveryWithEvent(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.WebhookDeliveryWithEvent, error)
	GetWebhook(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.NewWebhook, error)
	ResetWebhookDeliveryForReplay(ctx context.Context, exec repositories.Executor, id uuid.UUID) (bool, error)
}

type webhookDeliveriesTaskQueue interface {
	EnqueueWebhookDeliveryReplay(ctx context.Context, tx repositories.Transaction, organizationId, deliveryId uuid.UUID) error
}

type enforceSecurityWebhookDeliveries interface {
	CanAccessWebhookDeliveries(ctx context.Context, organizationId uuid.UUID) error
}

type WebhookDeliveriesUsecase struct {
	enforceSecurity    enforceSecurityWebhookDeliveries
	executorFactory    executor_factory.ExecutorFactory
	transactionFactory executor_factory.TransactionFactory
	repository         webhookDeliveriesRepository
	taskQueue          webhookDeliveriesTaskQueue
}

func NewWebhookDeliveriesUsecase(
	enforceSecurity enforceSecurityWebhookDeliveries,
	executorFactory executor_factory.ExecutorFactory,
	transactionFactory executor_factory.TransactionFactory,
	repository webhookDeliveriesRepository,
	taskQueue webhookDeliveriesTaskQueue,
) WebhookDeliveriesUsecase {
	return WebhookDeliveriesUsecase{
		enforceSecurity:    enforceSecurity,
		executorFactory:    executorFactory,
		transactionFactory: transactionFactory,
		repository:         repository,
		taskQueue:          taskQueue,
	}
}

func (u WebhookDeliveriesUsecase) ListWebhookDeliveries(
	ctx context.Context,
	filters models.WebhookDeliveryFilters,
) (models.PaginatedWebhookDeliveries, error) {
	if err := u.enforceSecurity.CanAccessWebhookDeliveries(ctx, filters.OrganizationId); err != nil {
		return models.PaginatedWebhookDeliveries{}, err
	}

	filters = filters.WithDefaults(time.Now())
	if err := filters.Validate(); err != nil {
		return models.PaginatedWebhookDeliveries{}, err
	}

	// Fetch one extra row to know whether a next page exists.
	pageSize := filters.Limit
	filters.Limit = pageSize + 1

	rows, err := u.repository.ListWebhookDeliveries(ctx, u.executorFactory.NewExecutor(), filters)
	if err != nil {
		return models.PaginatedWebhookDeliveries{}, errors.Wrap(err, "error listing webhook deliveries")
	}

	hasNextPage := len(rows) > pageSize
	if hasNextPage {
		rows = rows[:pageSize]
	}
	return models.PaginatedWebhookDeliveries{Deliveries: rows, HasNextPage: hasNextPage}, nil
}

// getOwnedDelivery loads a delivery and makes sure it belongs to the caller's organization.
// A delivery of another organization is reported as not found.
func (u WebhookDeliveriesUsecase) getOwnedDelivery(
	ctx context.Context,
	organizationId, deliveryId uuid.UUID,
) (models.WebhookDeliveryWithEvent, error) {
	delivery, err := u.repository.GetWebhookDeliveryWithEvent(ctx, u.executorFactory.NewExecutor(), deliveryId)
	if err != nil {
		return models.WebhookDeliveryWithEvent{}, err
	}
	if delivery.Event.OrganizationId != organizationId {
		return models.WebhookDeliveryWithEvent{}, errors.Wrap(models.NotFoundError, "webhook delivery not found")
	}
	if err := u.enforceSecurity.CanAccessWebhookDeliveries(ctx, organizationId); err != nil {
		return models.WebhookDeliveryWithEvent{}, err
	}
	return delivery, nil
}

func (u WebhookDeliveriesUsecase) GetWebhookDelivery(
	ctx context.Context,
	organizationId, deliveryId uuid.UUID,
) (models.WebhookDeliveryWithEvent, error) {
	return u.getOwnedDelivery(ctx, organizationId, deliveryId)
}

func (u WebhookDeliveriesUsecase) ReplayWebhookDelivery(
	ctx context.Context,
	organizationId, deliveryId uuid.UUID,
) (models.WebhookDeliveryWithEvent, error) {
	delivery, err := u.getOwnedDelivery(ctx, organizationId, deliveryId)
	if err != nil {
		return models.WebhookDeliveryWithEvent{}, err
	}

	exec := u.executorFactory.NewExecutor()
	if _, err := u.repository.GetWebhook(ctx, exec, delivery.Delivery.WebhookId); err != nil {
		if errors.Is(err, models.NotFoundError) {
			return models.WebhookDeliveryWithEvent{}, errors.Wrap(models.UnprocessableEntityError, "webhook endpoint was deleted")
		}
		return models.WebhookDeliveryWithEvent{}, errors.Wrap(err, "error getting webhook endpoint")
	}

	errAlreadyPending := errors.Wrap(models.ConflictError, "delivery is already being sent")
	if delivery.Delivery.Status == models.WebhookDeliveryStatusPending {
		return models.WebhookDeliveryWithEvent{}, errAlreadyPending
	}

	err = u.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		reset, err := u.repository.ResetWebhookDeliveryForReplay(ctx, tx, deliveryId)
		if err != nil {
			return errors.Wrap(err, "error resetting webhook delivery")
		}
		if !reset {
			return errAlreadyPending
		}
		return u.taskQueue.EnqueueWebhookDeliveryReplay(ctx, tx, organizationId, deliveryId)
	})
	if err != nil {
		return models.WebhookDeliveryWithEvent{}, err
	}

	// Mirror what ResetWebhookDeliveryForReplay wrote, without re-reading (and reloading the payload).
	delivery.Delivery.Status = models.WebhookDeliveryStatusPending
	delivery.Delivery.NextRetryAt = nil
	return delivery, nil
}
