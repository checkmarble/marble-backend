package integration

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/gavv/httpexpect/v2"
	"github.com/golang-jwt/jwt/v5"
)

func TestApiEndToEnd(t *testing.T) {
	e := httpexpect.Default(t, testServer.URL)

	e.GET("/liveness").Expect().Status(http.StatusOK)

	// Create an org and an admin user in it
	authOrgAdmin, authOrgViewer := setupOrgAndUser(e)

	// create the data model
	setupDataModel(authOrgAdmin, authOrgViewer)

	// create a scenario and publish it
	scenarioId := setupTestScenarioAndPublish(authOrgAdmin, authOrgViewer)

	// create an api key
	authApiKey := setupApiKey(e, authOrgAdmin)

	// ingest data and call decisions, then register a webhook and check the webhook delivery log
	testWebhookDeliveryLog(t, authOrgAdmin, authOrgViewer, authApiKey, scenarioId)
}

func firebaseDummyToken(email string) string {
	token, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"email": email, "iss": infra.MockFirebaseIssuer, "sub": email}).SignedString([]byte("key"))

	return token
}

func setupOrgAndUser(e *httpexpect.Expect) (authOrgAdmin *httpexpect.Expect, authOrgViewer *httpexpect.Expect) {
	adminToken := e.POST("/token").
		WithHeader("Authorization", fmt.Sprintf("Bearer %s", firebaseDummyToken(marbleAdminEmail))).
		Expect().Status(http.StatusOK).
		JSON().
		Object().ContainsKey("access_token").
		Value("access_token").String().NotEmpty().Raw()

	// New expect instance with marble admin credentials
	auth := e.Builder(func(req *httpexpect.Request) {
		req.WithHeader("Authorization", fmt.Sprintf("Bearer %s", adminToken))
	})

	// Check that there only one user
	obj := auth.GET("/users").
		Expect().Status(http.StatusOK).
		JSON().Object()
	obj.Keys().ContainsOnly("users")
	obj.Value("users").Array().Length().IsEqual(1)

	// Create an org and an admin user in it
	orgId := auth.POST("/organizations").WithJSON(map[string]any{"name": "test-org"}).
		Expect().Status(http.StatusOK).
		JSON().
		Object().Value("organization").
		Object().Value("id").String().NotEmpty().Raw()

	orgAdminEmail := "test@email.com"
	auth.POST("/users").
		WithJSON(map[string]any{"email": orgAdminEmail, "organization_id": orgId, "roles": []map[string]any{{"role": "ADMIN"}}}).
		Expect().Status(http.StatusOK).
		JSON().
		Object().Value("user").
		Object().Value("user_id").String().NotEmpty().Raw()

	// Check that there are now 2 users
	obj = auth.GET("/users").
		Expect().Status(http.StatusOK).
		JSON().Object()
	obj.Keys().ContainsOnly("users")
	obj.Value("users").Array().Length().IsEqual(2)
	// but only one user in the org
	obj = auth.GET("/organizations/{org_id}/users", orgId).
		Expect().Status(http.StatusOK).
		JSON().Object()
	obj.Keys().ContainsOnly("users")
	obj.Value("users").Array().Length().IsEqual(1)

	// Build an authenticated client as the org's admin user
	orgAdminToken := e.POST("/token").
		WithHeader("Authorization", fmt.Sprintf("Bearer %s", firebaseDummyToken(orgAdminEmail))).
		Expect().Status(http.StatusOK).
		JSON().
		Object().ContainsKey("access_token").
		Value("access_token").String().Raw()

	authOrgAdmin = e.Builder(func(req *httpexpect.Request) {
		req.WithHeader("Authorization", fmt.Sprintf("Bearer %s", orgAdminToken))
	})

	// org admin cannot create Marble admin
	authOrgAdmin.POST("/users").
		WithJSON(map[string]any{"email": "reject@reject.com", "roles": []map[string]any{{"role": "MARBLE_ADMIN"}}}).
		Expect().Status(http.StatusForbidden)

	// create a viewer user
	viewerEmail := "viewer@email.com"
	authOrgAdmin.POST("/users").
		WithJSON(map[string]any{"email": viewerEmail, "organization_id": orgId, "roles": []map[string]any{{"role": "VIEWER"}}}).
		Expect().Status(http.StatusOK)
	orgViewerToken := e.POST("/token").
		WithHeader("Authorization", fmt.Sprintf("Bearer %s", firebaseDummyToken(viewerEmail))).
		Expect().Status(http.StatusOK).
		JSON().
		Object().ContainsKey("access_token").
		Value("access_token").String().Raw()

	authOrgViewer = e.Builder(func(req *httpexpect.Request) {
		req.WithHeader("Authorization", fmt.Sprintf("Bearer %s", orgViewerToken))
	})

	return authOrgAdmin, authOrgViewer
}

func setupDataModel(auth *httpexpect.Expect, authOrgViewer *httpexpect.Expect) {
	authOrgViewer.POST("/data-model/tables").
		WithJSON(map[string]any{"name": "transactions", "description": "the transactions table", "alias": "Transactions", "semantic_type": "other", "fields": []map[string]any{{"name": "amount", "alias": "Amount", "type": "Float"}}}).
		Expect().Status(http.StatusForbidden)

	transactionsTableId := auth.POST("/data-model/tables").
		WithJSON(map[string]any{"name": "transactions", "description": "the transactions table", "alias": "Transactions", "semantic_type": "other", "fields": []map[string]any{
			{"name": "object_id", "alias": "Object ID", "type": "String", "nullable": false},
			{"name": "updated_at", "alias": "Updated At", "type": "Timestamp", "nullable": false},
			{"name": "amount", "alias": "Amount", "type": "Float"},
		}}).
		Expect().Status(http.StatusCreated).
		JSON().Object().
		Value("id").String().NotEmpty().Raw()

	accountsTableId := auth.POST("/data-model/tables").
		WithJSON(map[string]any{"name": "accounts", "description": "the accounts table", "alias": "Accounts", "semantic_type": "other", "fields": []map[string]any{
			{"name": "object_id", "alias": "Object ID", "type": "String", "nullable": false},
			{"name": "updated_at", "alias": "Updated At", "type": "Timestamp", "nullable": false},
			{"name": "status", "alias": "Status", "type": "String"},
		}}).
		Expect().Status(http.StatusCreated).
		JSON().Object().
		Value("id").String().NotEmpty().Raw()

	accountIdFieldId := auth.POST("/data-model/tables/{table_id}/fields", transactionsTableId).
		WithJSON(map[string]any{"name": "account_id", "alias": "Account ID", "type": "String"}).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("id").String().NotEmpty().Raw()
	auth.POST("/data-model/tables/{table_id}/fields", transactionsTableId).
		WithJSON(map[string]any{"name": "status", "alias": "Status", "type": "String"}).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("id").String().NotEmpty()
	auth.POST("/data-model/tables/{table_id}/fields", transactionsTableId).
		WithJSON(map[string]any{"name": "transaction_at", "alias": "Transaction At", "type": "Timestamp"}).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("id").String().NotEmpty()

	// get the object_id field ID of the accounts table (auto-created with the table)
	accountsObjectIdFieldId := auth.GET("/data-model").
		Expect().Status(http.StatusOK).
		JSON().Object().Value("data_model").
		Object().Value("tables").
		Object().Value("accounts").
		Object().Value("fields").
		Object().Value("object_id").
		Object().Value("id").String().NotEmpty().Raw()

	// create a link between the tables (belongs_to automatically creates a pivot)
	auth.POST("/data-model/links").
		WithJSON(map[string]any{
			"name":            "account",
			"link_type":       "belongs_to",
			"parent_table_id": accountsTableId,
			"child_table_id":  transactionsTableId,
			"parent_field_id": accountsObjectIdFieldId,
			"child_field_id":  accountIdFieldId,
		}).
		Expect().Status(http.StatusNoContent)
}

func setupTestScenarioAndPublish(authOrgAdmin *httpexpect.Expect, authOrgViewer *httpexpect.Expect) string {
	scenarioId := authOrgAdmin.POST("/scenarios").
		WithJSON(map[string]any{"name": "test-scenario", "trigger_object_type": "transactions"}).
		Expect().Status(http.StatusOK).
		JSON().
		Object().Value("id").String().NotEmpty().Raw()

	scenarioIterationId := authOrgAdmin.POST("/scenario-iterations").
		WithJSON(map[string]any{"scenario_id": scenarioId}).
		Expect().Status(http.StatusOK).
		JSON().
		Object().Value("id").String().NotEmpty().Raw()

	triggerBody := `{
  "body": {
    "score_review_threshold": 10,
	"score_block_and_review_threshold": 10,
    "score_decline_threshold": 20,
    "trigger_condition_ast_expression": {
      "name": "And",
      "children": [
        {
          "name": "=",
          "children": [
            { "name": "Payload", "children": [{ "constant": "status" }] },
            { "constant": "validated" }
          ]
        }
      ]
    }
  }
}
`
	authOrgAdmin.PATCH("/scenario-iterations/{iteration_id}", scenarioIterationId).
		WithBytes([]byte(triggerBody)).
		Expect().Status(http.StatusOK)

	ruleBody := fmt.Sprintf(`{
  "scenario_iteration_id": "%s",
  "name": "Test rule 1",
  "formula_ast_expression": {
    "name": "And",
    "children": [
      {
        "name": "=",
        "children": [
          { "name": "Payload", "children": [{ "constant": "status" }] },
          { "constant": "validated" }
        ]
      }
    ]
  },
  "score_modifier": 2
}`, scenarioIterationId)

	authOrgAdmin.POST("/scenario-iteration-rules").WithBytes([]byte(ruleBody)).
		Expect().Status(http.StatusOK)

	// validate the scenario
	authOrgViewer.POST("/scenario-iterations/{iteration_id}/validate", scenarioIterationId).
		Expect().Status(http.StatusOK)

	// commit the scenario
	authOrgViewer.POST("/scenario-iterations/{iteration_id}/commit", scenarioIterationId).
		Expect().Status(http.StatusForbidden)

	authOrgAdmin.POST("/scenario-iterations/{iteration_id}/commit", scenarioIterationId).
		Expect().Status(http.StatusOK)

	// activate the scenario
	authOrgAdmin.POST("/scenario-publications").
		WithJSON(map[string]any{"scenario_iteration_id": scenarioIterationId, "publication_action": "publish"}).
		Expect().Status(http.StatusOK)

	return scenarioId
}

func setupApiKey(e *httpexpect.Expect, authOrgAdmin *httpexpect.Expect) *httpexpect.Expect {
	apiKey := authOrgAdmin.POST("/apikeys").
		WithJSON(map[string]any{"roles": []map[string]any{{"role": "API_CLIENT"}}, "description": "test api key"}).
		Expect().Status(http.StatusCreated).
		JSON().
		Object().Value("api_key").
		Object().Value("key").String().NotEmpty().Raw()

	auth := e.Builder(func(req *httpexpect.Request) {
		req.WithHeader("x-api-key", apiKey)
	})
	return auth
}

func ingestAndCreateDecision(authApiKey *httpexpect.Expect, scenarioId string) {
	authApiKey.POST("/v1/ingest/transactions").
		WithBytes([]byte(`{
  "object_id": "my-unique-id",
  "updated_at": "2024-01-01T00:00:00Z",
  "account_id": "my-account-id",
  "amount": 100,
  "status": "validated",
  "transaction_at": "2024-01-01T00:00:00Z"
}`)).
		Expect().Status(http.StatusCreated)

	// also do some batch ingestion
	authApiKey.POST("/v1/ingest/transactions/batch").
		WithBytes([]byte(`
		[
			{
				"object_id": "my-unique-id",
				"updated_at": "2024-01-01T00:00:00Z",
				"account_id": "my-account-id",
				"amount": 100,
				"status": "validated",
				"transaction_at": "2024-01-01T00:00:00Z"
			},
			{
				"object_id": "my-unique-id-2",
				"updated_at": "2024-01-01T00:00:00Z",
				"account_id": "my-account-id-2",
				"amount": 100,
				"status": "validated",
				"transaction_at": "2024-01-01T00:00:00Z"
			}
		]`)).
		Expect().Status(http.StatusCreated)

	objectMap := map[string]any{
		"object_id":      "my-unique-id",
		"updated_at":     "2024-01-01T00:00:00Z",
		"account_id":     "my-account-id",
		"amount":         100,
		"status":         "validated",
		"transaction_at": "2024-01-01T00:00:00Z",
	}
	dec := authApiKey.POST("/v1/decisions").
		WithJSON(map[string]any{"scenario_id": scenarioId, "object_type": "transactions", "trigger_object": objectMap}).
		Expect().Status(http.StatusOK).JSON()
	data := dec.Object().Value("data").Array().Value(0).Object()
	data.Value("rules").Array().Length().IsEqual(1)
	data.Value("outcome").String().IsEqual("approve")
	data.Value("score").Number().IsEqual(2)

	authApiKey.POST("/v1/decisions/all").
		WithJSON(map[string]any{
			"trigger_object_type": "transactions",
			"trigger_object":      objectMap,
		}).
		Expect().Status(http.StatusOK).JSON().
		Object().Value("data").
		Array().Length().IsEqual(1)
}
