package worker_jobs

import (
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
)

const (
	// Job timeout should be slightly larger than max HTTP timeout (30s) + overhead
	WEBHOOK_DELIVERY_TIMEOUT = 35 * time.Second

	// DefaultMaxAttempts is the maximum number of delivery attempts before giving up.
	DefaultMaxAttempts = 12
)

// DefaultRetryDelays for webhook delivery failures (exponential backoff).
var DefaultRetryDelays = []time.Duration{
	30 * time.Second, // Fast first retry for transient issues
	2 * time.Minute,
	10 * time.Minute,
	1 * time.Hour,
	4 * time.Hour,
	12 * time.Hour,
}

// CalculateBackoff returns the delay for the next retry attempt.
func CalculateBackoff(attempt int) time.Duration {
	if attempt < 1 {
		return 0
	}

	idx := attempt - 1 // attempt 1 uses delay[0]
	if idx >= len(DefaultRetryDelays) {
		return DefaultRetryDelays[len(DefaultRetryDelays)-1]
	}
	return DefaultRetryDelays[idx]
}

// WebhookDeliveryService defines the interface for sending webhooks.
type WebhookDeliveryService interface {
	SendWebhook(
		ctx context.Context,
		webhook models.NewWebhook,
		secrets []models.NewWebhookSecret,
		event models.WebhookEventV2,
		delivery models.WebhookDelivery,
	) models.WebhookSendResult
}

// webhookDeliveryRepository defines the interface for webhook delivery operations.
type webhookDeliveryRepository interface {
	GetWebhookDelivery(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.WebhookDelivery, error)
	GetWebhook(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.NewWebhook, error)
	GetWebhookEventV2(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.WebhookEventV2, error)
	ListActiveWebhookSecrets(ctx context.Context, exec repositories.Executor, webhookId uuid.UUID) ([]models.NewWebhookSecret, error)
	UpdateWebhookDeliveryResult(ctx context.Context, exec repositories.Executor, id uuid.UUID, result models.WebhookDeliveryResult) error
}

// webhookDeliveryTaskQueue defines the interface for scheduling retry jobs.
type webhookDeliveryTaskQueue interface {
	EnqueueWebhookDeliveryAt(ctx context.Context, tx repositories.Transaction,
		organizationId uuid.UUID, deliveryId uuid.UUID, scheduledAt time.Time) error
}

// WebhookDeliveryWorker is the Stage 2 worker that delivers webhooks to individual endpoints.
type WebhookDeliveryWorker struct {
	river.WorkerDefaults[models.WebhookDeliveryJobArgs]

	webhookRepository  webhookDeliveryRepository
	taskQueue          webhookDeliveryTaskQueue
	deliveryService    WebhookDeliveryService
	executorFactory    executor_factory.ExecutorFactory
	transactionFactory executor_factory.TransactionFactory
	maxAttempts        int
}

// NewWebhookDeliveryWorker creates a new webhook delivery worker.
func NewWebhookDeliveryWorker(
	webhookRepository webhookDeliveryRepository,
	taskQueue webhookDeliveryTaskQueue,
	deliveryService WebhookDeliveryService,
	executorFactory executor_factory.ExecutorFactory,
	transactionFactory executor_factory.TransactionFactory,
) *WebhookDeliveryWorker {
	return &WebhookDeliveryWorker{
		webhookRepository:  webhookRepository,
		taskQueue:          taskQueue,
		deliveryService:    deliveryService,
		executorFactory:    executorFactory,
		transactionFactory: transactionFactory,
		maxAttempts:        DefaultMaxAttempts,
	}
}

func (w *WebhookDeliveryWorker) Timeout(job *river.Job[models.WebhookDeliveryJobArgs]) time.Duration {
	return WEBHOOK_DELIVERY_TIMEOUT
}

// Work processes a webhook delivery job by sending the webhook to the endpoint.
func (w *WebhookDeliveryWorker) Work(ctx context.Context, job *river.Job[models.WebhookDeliveryJobArgs]) error {
	logger := utils.LoggerFromContext(ctx).With("delivery_id", job.Args.DeliveryId)
	ctx = utils.StoreLoggerInContext(ctx, logger)

	exec := w.executorFactory.NewExecutor()

	delivery, err := w.webhookRepository.GetWebhookDelivery(ctx, exec, job.Args.DeliveryId)
	if errors.Is(err, models.NotFoundError) {
		logger.WarnContext(ctx, "Delivery no longer exists, skipping")
		return nil
	}
	if err != nil {
		return errors.Wrap(err, "failed to get delivery")
	}

	logger = logger.With(
		"webhook_id", delivery.WebhookId,
		"webhook_event_id", delivery.WebhookEventId,
		"attempt", delivery.Attempts+1,
	)
	ctx = utils.StoreLoggerInContext(ctx, logger)

	// Already completed (idempotency check)
	if delivery.Status != models.WebhookDeliveryStatusPending {
		logger.DebugContext(ctx, "Delivery already completed", "status", delivery.Status)
		return nil
	}

	webhook, err := w.webhookRepository.GetWebhook(ctx, exec, delivery.WebhookId)
	if errors.Is(err, models.NotFoundError) {
		return w.failUndeliverable(ctx, exec, delivery, "Webhook endpoint was deleted")
	}
	if err != nil {
		return errors.Wrap(err, "failed to get webhook for delivery")
	}

	event, err := w.webhookRepository.GetWebhookEventV2(ctx, exec, delivery.WebhookEventId)
	if errors.Is(err, models.NotFoundError) {
		return w.failUndeliverable(ctx, exec, delivery, "Webhook event no longer exists")
	}
	if err != nil {
		return errors.Wrap(err, "failed to get webhook event for delivery")
	}

	secrets, err := w.webhookRepository.ListActiveWebhookSecrets(ctx, exec, webhook.Id)
	if err != nil {
		return errors.Wrap(err, "failed to get webhook secrets for delivery")
	}

	logger.DebugContext(ctx, "Delivering webhook", "url", webhook.Url, "event_type", event.EventType)

	result := w.deliveryService.SendWebhook(ctx, webhook, secrets, event, delivery)
	newAttempts := delivery.Attempts + 1
	deliveryUrl := utils.Ptr(webhook.Url)

	if result.IsSuccess() {
		logger.DebugContext(ctx, "Webhook delivered successfully", "status_code", result.StatusCode)
		return w.webhookRepository.UpdateWebhookDeliveryResult(ctx, exec, delivery.Id, models.WebhookDeliveryResult{
			Status:             models.WebhookDeliveryStatusSuccess,
			Attempts:           newAttempts,
			Url:                deliveryUrl,
			LastResponseStatus: &result.StatusCode,
		})
	}

	// Delivery failed
	errMsg := w.formatError(result)
	var statusCode *int
	if result.StatusCode > 0 {
		statusCode = &result.StatusCode
	}

	logger.WarnContext(ctx, "Webhook delivery failed",
		"error", errMsg,
		"status_code", result.StatusCode,
		"attempts", newAttempts,
		"max_attempts", w.maxAttempts,
		"manual_replay", job.Args.ManualReplay)

	// A manual replay is a single attempt: it never schedules retries.
	if newAttempts >= w.maxAttempts || job.Args.ManualReplay {
		logger.WarnContext(ctx, "Webhook delivery failed definitively", "attempts", newAttempts)
		return w.webhookRepository.UpdateWebhookDeliveryResult(ctx, exec, delivery.Id, models.WebhookDeliveryResult{
			Status:             models.WebhookDeliveryStatusFailed,
			Attempts:           newAttempts,
			Url:                deliveryUrl,
			LastError:          &errMsg,
			LastResponseStatus: statusCode,
		})
	}

	// Schedule retry with backoff
	nextRetryAt := time.Now().Add(CalculateBackoff(newAttempts))

	err = w.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		err := w.webhookRepository.UpdateWebhookDeliveryResult(ctx, tx, delivery.Id, models.WebhookDeliveryResult{
			Status:             models.WebhookDeliveryStatusPending,
			Attempts:           newAttempts,
			Url:                deliveryUrl,
			LastError:          &errMsg,
			LastResponseStatus: statusCode,
			NextRetryAt:        &nextRetryAt,
		})
		if err != nil {
			return errors.Wrap(err, "failed to update delivery attempt")
		}

		return w.taskQueue.EnqueueWebhookDeliveryAt(ctx, tx, event.OrganizationId, delivery.Id, nextRetryAt)
	})
	if err != nil {
		return errors.Wrap(err, "failed to enqueue retry job")
	}

	logger.DebugContext(ctx, "Scheduled webhook retry", "next_retry_at", nextRetryAt, "attempts", newAttempts)
	return nil
}

// failUndeliverable marks a pending delivery as failed because it can no longer be sent
// (its endpoint or event was deleted). Nothing is retried: the job completes.
func (w *WebhookDeliveryWorker) failUndeliverable(ctx context.Context, exec repositories.Executor,
	delivery models.WebhookDelivery, reason string,
) error {
	utils.LoggerFromContext(ctx).WarnContext(ctx, "Webhook delivery cannot be sent", "reason", reason)
	return w.webhookRepository.UpdateWebhookDeliveryResult(ctx, exec, delivery.Id, models.WebhookDeliveryResult{
		Status:             models.WebhookDeliveryStatusFailed,
		Attempts:           delivery.Attempts,
		Url:                delivery.Url,
		LastError:          &reason,
		LastResponseStatus: delivery.LastResponseStatus,
	})
}

func (w *WebhookDeliveryWorker) formatError(result models.WebhookSendResult) string {
	if result.Error == nil {
		return fmt.Sprintf("HTTP %d", result.StatusCode)
	}

	err := result.Error

	// Check for context timeout/deadline exceeded
	if errors.Is(err, context.DeadlineExceeded) {
		return "Request timed out"
	}
	if errors.Is(err, context.Canceled) {
		return "Request was cancelled"
	}

	// Check for URL errors (wraps most network errors)
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err // unwrap to get the underlying error
	}

	// Check for network errors
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "Connection timed out"
		}
	}

	// Check for DNS errors
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "DNS lookup failed: could not resolve hostname"
	}

	// Check for connection refused
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if strings.Contains(opErr.Error(), "connection refused") {
			return "Connection refused: endpoint is not accepting connections"
		}
		if strings.Contains(opErr.Error(), "no route to host") {
			return "No route to host: endpoint is unreachable"
		}
		if strings.Contains(opErr.Error(), "network is unreachable") {
			return "Network unreachable"
		}
	}

	// Check for TLS/certificate errors
	var certErr *x509.CertificateInvalidError
	if errors.As(err, &certErr) {
		return "TLS certificate error: certificate is invalid"
	}
	var unknownAuthErr x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthErr) {
		return "TLS certificate error: unknown certificate authority"
	}
	var hostnameErr x509.HostnameError
	if errors.As(err, &hostnameErr) {
		return "TLS certificate error: hostname mismatch"
	}
	if strings.Contains(err.Error(), "certificate") || strings.Contains(err.Error(), "x509") {
		return "TLS certificate error"
	}

	// Check for EOF (connection closed unexpectedly)
	if errors.Is(err, io.EOF) {
		return "Connection closed unexpectedly by the server"
	}

	// Fallback: return a sanitized version of the error
	// Avoid exposing internal details, but provide some context
	errStr := err.Error()
	if len(errStr) > 100 {
		errStr = errStr[:100] + "..."
	}
	return fmt.Sprintf("Request failed: %s", errStr)
}
