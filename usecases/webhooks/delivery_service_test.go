package webhooks

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/assert"
)

func TestValidateEndpoint(t *testing.T) {
	service := NewWebhookDeliveryService(WebhookDeliveryConfig{
		AllowInsecureURLs: true,
		IPWhitelist:       "127.0.0.0/8,::1/128",
	})

	// Each receiver answers HEAD and GET with 404, and the POST ping with postStatus.
	cases := []struct {
		name       string
		postStatus int
		reachable  bool
	}{
		{"accepts the ping", http.StatusOK, true},
		{"rejects the unsigned ping", http.StatusBadRequest, true},
		{"requires authentication", http.StatusUnauthorized, true},
		{"has no receiver at the path", http.StatusNotFound, false},
		{"does not accept POST", http.StatusMethodNotAllowed, false},
		{"fails on its side", http.StatusInternalServerError, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(tc.postStatus)
			}))
			defer server.Close()

			err := service.ValidateEndpoint(context.Background(), server.URL)

			if tc.reachable {
				assert.NoError(t, err)
			} else {
				assert.True(t, errors.Is(err, models.UnprocessableEntityError), "got %v", err)
			}
		})
	}
}
