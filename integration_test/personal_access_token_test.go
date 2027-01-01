package integration

import (
	"context"
	"net/http"
	"testing"

	"github.com/gavv/httpexpect/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func bearer(e *httpexpect.Expect, token string) *httpexpect.Expect {
	return e.Builder(func(req *httpexpect.Request) {
		req.WithHeader("Authorization", "Bearer "+token)
	})
}

func tokenOf(e *httpexpect.Expect, email string) string {
	return e.POST("/token").
		WithHeader("Authorization", "Bearer "+firebaseDummyToken(email)).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("access_token").String().NotEmpty().Raw()
}

// mcpListScenarios calls the list_scenarios tool the way an MCP client would, with the key as a Bearer token.
func mcpListScenarios(e *httpexpect.Expect, key string) *httpexpect.Response {
	return e.POST("/mcp").
		WithHeader("Authorization", "Bearer "+key).
		WithHeader("Content-Type", "application/json").
		WithHeader("Accept", "application/json, text/event-stream").
		WithBytes([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_scenarios","arguments":{}}}`)).
		Expect()
}

// deletePersonalAccessTokenOrganization removes what the test created, since other tests count the users of the
// platform. The order matters: tokens reference their user without cascading, and the tenant is referenced by the
// organization.
func deletePersonalAccessTokenOrganization(t *testing.T, orgId uuid.UUID) {
	ctx := context.Background()

	_, err := pgPool.Exec(ctx, "DELETE FROM grants WHERE organization_id = $1", orgId)
	require.NoError(t, err)

	var tenantId uuid.UUID
	require.NoError(t, pgPool.QueryRow(ctx,
		"DELETE FROM organizations WHERE id = $1 RETURNING tenant_id", orgId).Scan(&tenantId))

	_, err = pgPool.Exec(ctx, "DELETE FROM users WHERE organization_id = $1", orgId)
	require.NoError(t, err)

	_, err = pgPool.Exec(ctx, "DELETE FROM tenants WHERE id = $1", tenantId)
	require.NoError(t, err)
}

func TestPersonalAccessTokens(t *testing.T) {
	e := httpexpect.Default(t, testServer.URL)
	authMarbleAdmin := bearer(e, tokenOf(e, marbleAdminEmail))

	orgId := authMarbleAdmin.POST("/organizations").WithJSON(map[string]any{"name": "pat-org"}).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("organization").Object().Value("id").String().NotEmpty().Raw()
	t.Cleanup(func() { deletePersonalAccessTokenOrganization(t, uuid.MustParse(orgId)) })

	createUser := func(email, role string) string {
		return authMarbleAdmin.POST("/users").
			WithJSON(map[string]any{"email": email, "organization_id": orgId, "roles": []map[string]any{{"role": role}}}).
			Expect().Status(http.StatusOK).
			JSON().Object().Value("user").Object().Value("user_id").String().NotEmpty().Raw()
	}

	createUser("pat-admin@email.com", "ADMIN")
	createUser("pat-owner@email.com", "VIEWER")
	authAdmin := bearer(e, tokenOf(e, "pat-admin@email.com"))
	authOwner := bearer(e, tokenOf(e, "pat-owner@email.com"))

	createToken := func(auth *httpexpect.Expect, permissions ...string) (id, key string) {
		token := auth.POST("/personal-access-tokens").
			WithJSON(map[string]any{"description": "my token", "permissions": permissions}).
			Expect().Status(http.StatusCreated).
			JSON().Object()
		token.Value("user_id").String().NotEmpty()
		token.Value("permissions").Array().ConsistsOf(permissionValues(permissions)...)

		return token.Value("id").String().NotEmpty().Raw(), token.Value("key").String().NotEmpty().Raw()
	}

	patId, patKey := createToken(authOwner, "MCP_ACCESS", "SCENARIO_READ")

	t.Run("works on the MCP route", func(t *testing.T) {
		result := mcpListScenarios(e, patKey).Status(http.StatusOK).JSON().Object().Value("result").Object()
		// The organization has no scenario. The SDK leaves out isError when it is false.
		result.NotContainsKey("isError")
		result.Value("content").Array().Value(0).Object().Value("text").String().IsEqual("[]")
	})

	t.Run("is refused everywhere else", func(t *testing.T) {
		e.GET("/scenarios").WithHeader("X-API-Key", patKey).Expect().Status(http.StatusForbidden)
		e.POST("/v1/decisions").WithHeader("X-API-Key", patKey).Expect().Status(http.StatusForbidden)
		e.POST("/token").WithHeader("X-API-Key", patKey).Expect().Status(http.StatusUnauthorized)
	})

	t.Run("the owner can change its permissions", func(t *testing.T) {
		authOwner.PATCH("/personal-access-tokens/{id}", patId).
			WithJSON(map[string]any{"permissions": []string{"SCENARIO_READ"}}).
			Expect().Status(http.StatusOK).
			JSON().Object().Value("permissions").Array().ConsistsOf("SCENARIO_READ")
		mcpListScenarios(e, patKey).Status(http.StatusForbidden)

		authOwner.PATCH("/personal-access-tokens/{id}", patId).
			WithJSON(map[string]any{"permissions": []string{"MCP_ACCESS", "SCENARIO_READ"}}).
			Expect().Status(http.StatusOK)
		mcpListScenarios(e, patKey).Status(http.StatusOK)

		authOwner.PATCH("/personal-access-tokens/{id}", patId).
			WithJSON(map[string]any{"permissions": []string{}}).
			Expect().Status(http.StatusBadRequest)
		authOwner.PATCH("/personal-access-tokens/{id}", patId).
			WithJSON(map[string]any{"permissions": []string{"DATA_MODEL_WRITE"}}).
			Expect().Status(http.StatusForbidden)
	})

	t.Run("an owner cannot give permissions they lack", func(t *testing.T) {
		authOwner.POST("/personal-access-tokens").
			WithJSON(map[string]any{"description": "too much", "permissions": []string{"MCP_ACCESS", "DATA_MODEL_WRITE"}}).
			Expect().Status(http.StatusForbidden)
	})

	t.Run("owners and admins see the token, never its key", func(t *testing.T) {
		own := authOwner.GET("/personal-access-tokens").Expect().Status(http.StatusOK).JSON().Array()
		own.Length().IsEqual(1)
		own.Value(0).Object().Value("id").String().IsEqual(patId)
		own.Value(0).Object().NotContainsKey("key")

		authAdmin.GET("/personal-access-tokens").Expect().Status(http.StatusOK).JSON().Array().IsEmpty()

		listed := authAdmin.GET("/apikeys").Expect().Status(http.StatusOK).JSON().Object().Value("api_keys").Array()
		listed.Length().IsEqual(1)
		listed.Value(0).Object().Value("id").String().IsEqual(patId)
		listed.Value(0).Object().Value("permissions").Array().ConsistsOf("MCP_ACCESS", "SCENARIO_READ")
		listed.Value(0).Object().NotContainsKey("key")
	})

	t.Run("admins cannot change the token of someone else", func(t *testing.T) {
		authAdmin.PATCH("/personal-access-tokens/{id}", patId).
			WithJSON(map[string]any{"permissions": []string{"MCP_ACCESS"}}).
			Expect().Status(http.StatusForbidden)
		authAdmin.DELETE("/personal-access-tokens/{id}", patId).Expect().Status(http.StatusForbidden)
	})

	t.Run("admins can revoke it", func(t *testing.T) {
		authAdmin.DELETE("/apikeys/{id}", patId).Expect().Status(http.StatusNoContent)

		mcpListScenarios(e, patKey).Status(http.StatusUnauthorized)
		authOwner.PATCH("/personal-access-tokens/{id}", patId).
			WithJSON(map[string]any{"permissions": []string{"MCP_ACCESS"}}).
			Expect().Status(http.StatusNotFound)
	})

	t.Run("stops working when its owner loses access", func(t *testing.T) {
		leaverId := createUser("pat-leaver@email.com", "VIEWER")
		_, leaverKey := createToken(bearer(e, tokenOf(e, "pat-leaver@email.com")), "MCP_ACCESS", "SCENARIO_READ")
		mcpListScenarios(e, leaverKey).Status(http.StatusOK)

		authAdmin.DELETE("/users/{id}", leaverId).Expect().Status(http.StatusNoContent)

		mcpListScenarios(e, leaverKey).Status(http.StatusUnauthorized)
	})

	t.Run("organization API keys cannot create tokens", func(t *testing.T) {
		apiKey := authAdmin.POST("/apikeys").
			WithJSON(map[string]any{"roles": []map[string]any{{"role": "API_CLIENT"}}, "description": "org key"}).
			Expect().Status(http.StatusCreated).
			JSON().Object().Value("api_key").Object().Value("key").String().NotEmpty().Raw()

		e.POST("/personal-access-tokens").
			WithHeader("X-API-Key", apiKey).
			WithJSON(map[string]any{"description": "from a key", "permissions": []string{"SCENARIO_READ"}}).
			Expect().Status(http.StatusForbidden)
		// API_CLIENT does not hold MCP_ACCESS.
		mcpListScenarios(e, apiKey).Status(http.StatusForbidden)
	})
}

func permissionValues(permissions []string) []any {
	values := make([]any, len(permissions))
	for idx, permission := range permissions {
		values[idx] = permission
	}

	return values
}
