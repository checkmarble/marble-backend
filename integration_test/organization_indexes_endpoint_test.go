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

func TestOrganizationIndexesEndpoint(t *testing.T) {
	ctx := utils.StoreLoggerInContext(context.Background(), utils.NewLogger("text"))
	creds, _, _ := setupOrgAndCreds(ctx, t, "organization indexes endpoint")

	e := httpexpect.Default(t, testServer.URL)
	adminToken := e.POST("/token").
		WithHeader("Authorization", fmt.Sprintf("Bearer %s", firebaseDummyToken(marbleAdminEmail))).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("access_token").String().NotEmpty().Raw()
	auth := e.Builder(func(req *httpexpect.Request) {
		req.WithHeader("Authorization", fmt.Sprintf("Bearer %s", adminToken))
	})

	// The org's client schema holds at least the primary key and unique indexes created when tables are set up.
	indexes := auth.GET(fmt.Sprintf("/organizations/%s/indexes", creds.OrganizationId)).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("indexes").Array()
	require.NotEmpty(t, indexes.Iter())

	transactionsPkey := indexes.Filter(func(_ int, v *httpexpect.Value) bool {
		return v.Object().Value("name").String().Raw() == "transactions_pkey"
	})
	transactionsPkey.Length().IsEqual(1)
	pkey := transactionsPkey.Value(0).Object()
	pkey.Value("table_name").String().IsEqual("transactions")
	pkey.Value("is_unique").Boolean().IsTrue()
	pkey.Value("status").String().IsEqual("valid")
	pkey.Value("phase").IsNull()
	pkey.Value("percent_done").IsNull()
	pkey.Value("size_bytes").Number().Gt(0)
}
