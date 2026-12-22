package integration

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/checkmarble/marble-backend/utils"
	"github.com/gavv/httpexpect/v2"
	"github.com/stretchr/testify/require"
)

// Goes through HTTP on purpose: how the request body is bound decides whether an absent SLA differs from a null one.
func TestPatchInboxSla(t *testing.T) {
	ctx := utils.StoreLoggerInContext(context.Background(), utils.NewLogger("text"))
	creds, _, inboxId := setupOrgAndCreds(ctx, t, "patch inbox sla")

	var adminEmail string
	require.NoError(t, pgPool.QueryRow(ctx, "SELECT email FROM users WHERE id = $1",
		string(creds.ActorIdentity.UserId)).Scan(&adminEmail))

	e := httpexpect.Default(t, testServer.URL)
	token := e.POST("/token").
		WithHeader("Authorization", fmt.Sprintf("Bearer %s", firebaseDummyToken(adminEmail))).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("access_token").String().NotEmpty().Raw()

	// The steps share one inbox and run in order: each one starts from the SLA left by the previous one.
	steps := []struct {
		name       string
		body       map[string]any
		wantStatus int
		wantSla    any
	}{
		{"value is saved", map[string]any{"sla": 5}, http.StatusOK, 5},
		{"absent leaves it unchanged", map[string]any{"name": "renamed"}, http.StatusOK, 5},
		{"zero is rejected", map[string]any{"sla": 0}, http.StatusBadRequest, 5},
		{"negative is rejected", map[string]any{"sla": -1}, http.StatusBadRequest, 5},
		{"null clears it", map[string]any{"sla": nil}, http.StatusOK, nil},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			auth := httpexpect.Default(t, testServer.URL).Builder(func(req *httpexpect.Request) {
				req.WithHeader("Authorization", fmt.Sprintf("Bearer %s", token))
			})

			auth.PATCH("/inboxes/{inbox_id}", inboxId).WithJSON(step.body).
				Expect().Status(step.wantStatus)

			auth.GET("/inboxes/{inbox_id}", inboxId).
				Expect().Status(http.StatusOK).
				JSON().Object().Value("inbox").Object().Value("sla").IsEqual(step.wantSla)
		})
	}
}
