package webhooks

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
)

const (
	// Default timeout for webhook HTTP requests
	DefaultWebhookTimeout = 30 * time.Second

	// MaxWebhookTimeout is the maximum allowed timeout (cannot be exceeded by customer config)
	MaxWebhookTimeout = 30 * time.Second

	// Timeout for endpoint validation pings
	ValidationPingTimeout = 10 * time.Second

	// Header names
	Deprec_HeaderConvoySignature = "X-Convoy-Signature" // To be deprecated
	HeaderWebhookSignature_typo  = "Webhooks-Signature" // To be deprecated
	HeaderWebhookSignature       = "Webhook-Signature"
	HeaderIdempotencyKey         = "Webhook-Idempotency-Key"
	HeaderEventIdKey             = "Webhook-Event-Id"
	HeaderMarbleApiVersion       = "Marble-Api-Version"
	HeaderWebhookEventType       = "Webhook-Event-Type"
	HeaderContentType            = "Content-Type"
)

// noRedirectPolicy prevents the HTTP client from following redirects.
// This is a security measure: redirects could bypass URL validation
// (e.g., redirect from https://legit.com to http://169.254.169.254).
func noRedirectPolicy(req *http.Request, via []*http.Request) error {
	return http.ErrUseLastResponse
}

// WebhookDeliveryService handles HTTP delivery of webhooks.
type WebhookDeliveryService struct {
	httpClient       *http.Client
	signatureService *WebhookSignatureService
	urlValidator     *WebhookURLValidator
	marbleVersion    string
}

// WebhookDeliveryConfig holds configuration for the webhook delivery service.
type WebhookDeliveryConfig struct {
	AllowInsecureURLs bool   // Allow HTTP URLs (development only)
	MarbleVersion     string // Version string for User-Agent header
	IPWhitelist       string // Comma-separated CIDR ranges to whitelist
}

// NewWebhookDeliveryService creates a new webhook delivery service.
func NewWebhookDeliveryService(config WebhookDeliveryConfig) *WebhookDeliveryService {
	whitelist := infra.ParseCIDRList(config.IPWhitelist)

	return &WebhookDeliveryService{
		httpClient: &http.Client{
			Timeout:       DefaultWebhookTimeout,
			CheckRedirect: noRedirectPolicy,
		},
		signatureService: &WebhookSignatureService{},
		urlValidator:     NewWebhookURLValidator(config.AllowInsecureURLs, whitelist),
		marbleVersion:    config.MarbleVersion,
	}
}

// userAgent returns the User-Agent header value.
func (s *WebhookDeliveryService) userAgent() string {
	if s.marbleVersion == "" {
		return "Marble"
	}
	return fmt.Sprintf("Marble/%s", s.marbleVersion)
}

func (s *WebhookDeliveryService) SendWebhook(
	ctx context.Context,
	webhook models.NewWebhook,
	secrets []models.NewWebhookSecret,
	event models.WebhookEventV2,
	delivery models.WebhookDelivery,
) models.WebhookSendResult {
	logger := utils.LoggerFromContext(ctx)

	// Set timeout based on webhook configuration, capped at MaxWebhookTimeout
	timeout := DefaultWebhookTimeout
	if webhook.HttpTimeoutSeconds > 0 {
		configuredTimeout := time.Duration(webhook.HttpTimeoutSeconds) * time.Second
		if configuredTimeout <= MaxWebhookTimeout {
			timeout = configuredTimeout
		}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhook.Url, bytes.NewReader(event.EventData))
	if err != nil {
		return models.WebhookSendResult{Error: errors.Wrap(err, "failed to create request")}
	}

	// Generate signature
	timestamp := time.Now().Unix()
	signature := s.signatureService.Sign(event.EventData, secrets, timestamp)

	// Set headers
	req.Header.Set(HeaderContentType, "application/json")
	req.Header.Set(Deprec_HeaderConvoySignature, signature)
	req.Header.Set(HeaderWebhookSignature_typo, signature)
	req.Header.Set(HeaderWebhookSignature, signature) // Standard header for forward compatibility
	req.Header.Set(HeaderMarbleApiVersion, event.ApiVersion)
	req.Header.Set(HeaderIdempotencyKey, delivery.Id.String())
	req.Header.Set(HeaderEventIdKey, event.Id.String())
	req.Header.Set(HeaderWebhookEventType, event.EventType)
	req.Header.Set("User-Agent", s.userAgent())

	logger.DebugContext(ctx, "Sending webhook",
		"url", webhook.Url,
		"event_type", event.EventType,
		"event_id", event.Id,
		"delivery_id", delivery.Id,
		"attempts", delivery.Attempts+1,
	)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return models.WebhookSendResult{Error: errors.Wrap(err, "request failed")}
	}
	defer resp.Body.Close()

	// Drain body to allow connection reuse
	_, _ = io.Copy(io.Discard, resp.Body)

	logger.DebugContext(ctx, "Webhook response",
		"url", webhook.Url,
		"status_code", resp.StatusCode)

	return models.WebhookSendResult{StatusCode: resp.StatusCode}
}

// ValidateEndpoint validates a webhook endpoint for security and reachability.
// Security checks: scheme, credentials, reserved IPs.
// Reachability: tries HEAD → GET → POST until one returns 2xx, or the POST is
// rejected with a 4xx other than 404, 405 or 410. The ping is unsigned (the
// webhook has no secret yet), so a receiver that verifies signatures answers it
// with a 4xx: that still proves a receiver listens at the URL.
// A failed reachability check wraps models.UnprocessableEntityError.
func (s *WebhookDeliveryService) ValidateEndpoint(ctx context.Context, url string) error {
	// Security validation first
	if err := s.urlValidator.Validate(ctx, url); err != nil {
		return err
	}

	// Reachability check
	client := &http.Client{
		Timeout:       ValidationPingTimeout,
		CheckRedirect: noRedirectPolicy,
	}
	methods := []string{http.MethodHead, http.MethodGet, http.MethodPost}

	var lastErr error
	for _, method := range methods {
		status, err := s.ping(ctx, client, url, method)
		if err != nil {
			lastErr = err
			continue
		}
		if status >= 200 && status < 300 {
			return nil
		}
		if method == http.MethodPost && receiverRejectedPing(status) {
			return nil
		}
		lastErr = errors.Errorf("received status %d", status)
	}

	return errors.Wrapf(models.UnprocessableEntityError, "webhook endpoint unreachable (%s)", lastErr)
}

// receiverRejectedPing reports whether a status answering the POST ping comes
// from a receiver refusing the payload (bad signature, unexpected body) rather
// than from a URL with no receiver behind it.
func receiverRejectedPing(status int) bool {
	switch status {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusGone:
		return false
	}
	return status >= 400 && status < 500
}

func (s *WebhookDeliveryService) ping(ctx context.Context, client *http.Client, url string, method string) (int, error) {
	var body io.Reader
	if method == http.MethodPost {
		body = bytes.NewBufferString(`{"test": "ping"}`)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return 0, err
	}

	if method == http.MethodPost {
		req.Header.Set(HeaderContentType, "application/json")
	}
	req.Header.Set("User-Agent", s.userAgent())

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, resp.Body)

	return resp.StatusCode, nil
}
