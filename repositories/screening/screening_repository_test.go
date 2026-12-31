package screening

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/h2non/gock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func getMockedOpenSanctionsRepository(host, authMethod, apiKey string) OpenSanctionsRepository {
	client := &http.Client{Transport: &http.Transport{}}

	gock.CleanUnmatchedRequest()
	gock.InterceptClient(client)

	featureDetectionHost := host
	if host == "" {
		featureDetectionHost = infra.OPEN_SANCTIONS_API_HOST
	}

	gock.New(featureDetectionHost).
		Get("/-/version").
		Reply(http.StatusNotFound)

	return OpenSanctionsRepository{
		Config: infra.InitializeScreening(context.TODO(), client, host, authMethod, apiKey),
	}
}

func TestOpenSanctionsSelfHostedApi(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("https://yente.local", "", "")
	cfg := models.ScreeningConfig{}
	query := models.OpenSanctionsQuery{
		Config: cfg,
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Thing",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"bob"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{},
	}

	gock.New("https://yente.local").
		Post("/match/default").
		Reply(http.StatusBadRequest)

	_, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	assert.False(t, gock.HasUnmatchedRequest())
	assert.Error(t, err)
}

func TestOpenSanctionsSelfHostedAndApiKey(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("https://yente.local", "", "abcdef")
	cfg := models.ScreeningConfig{}
	query := models.OpenSanctionsQuery{
		Config: cfg,
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Thing",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"bob"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{},
	}

	gock.New("https://yente.local").
		Post("/match/default").
		MatchParam("api_key", "abcdef").
		Reply(http.StatusBadRequest)

	_, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	assert.False(t, gock.HasUnmatchedRequest())
	assert.Error(t, err)
}

func TestOpenSanctionsSaaSAndApiKey(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("", "", "abcdef")
	cfg := models.ScreeningConfig{}
	query := models.OpenSanctionsQuery{
		Config: cfg,
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Thing",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"bob"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{},
	}

	gock.New(infra.OPEN_SANCTIONS_API_HOST).
		Post("/match/default").
		MatchParam("api_key", "abcdef").
		Reply(http.StatusBadRequest)

	_, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	assert.False(t, gock.HasUnmatchedRequest())
	assert.Error(t, err)
}

func TestOpenSanctionsSelfHostedAndBearerToken(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("https://yente.local", "bearer", "abcdef")
	cfg := models.ScreeningConfig{}
	query := models.OpenSanctionsQuery{
		Config: cfg,
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Thing",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"bob"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{},
	}

	gock.New("https://yente.local").
		Post("/match/default").
		MatchHeader("authorization", "Bearer abcdef").
		Reply(http.StatusBadRequest)

	_, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	assert.False(t, gock.HasUnmatchedRequest())
	assert.Error(t, err)
}

func TestOpenSanctionsSelfHostedAndBasicAuth(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("https://yente.local", "basic", "abcdef:helloworld")
	cfg := models.ScreeningConfig{}
	query := models.OpenSanctionsQuery{
		Config: cfg,
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Thing",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"bob"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{},
	}

	gock.New("https://yente.local").
		Post("/match/default").
		MatchHeader("authorization", "Basic YWJjZGVmOmhlbGxvd29ybGQ=").
		Reply(http.StatusBadRequest)

	_, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	assert.False(t, gock.HasUnmatchedRequest())
	assert.Error(t, err)
}

func TestOpenSanctionsError(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("", "", "")
	cfg := models.ScreeningConfig{}
	query := models.OpenSanctionsQuery{
		Config: cfg,
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Thing",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"bob"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{},
	}

	gock.New(infra.OPEN_SANCTIONS_API_HOST).
		Post("/match/default").
		Reply(http.StatusBadRequest)

	_, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	assert.False(t, gock.HasUnmatchedRequest())
	assert.Error(t, err)
}

func TestOpenSanctionsSuccessfulPartialResponse(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("", "", "")
	cfg := models.ScreeningConfig{}
	query := models.OpenSanctionsQuery{
		Config: cfg,
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Thing",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"bob"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{},
	}

	body, _ := os.ReadFile("../fixtures/opensanctions/response_partial.json")

	gock.New(infra.OPEN_SANCTIONS_API_HOST).
		Post("/match/default").
		Reply(http.StatusOK).
		BodyString(string(body))

	matches, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	assert.False(t, gock.HasUnmatchedRequest())
	assert.NoError(t, err)
	assert.Len(t, matches.Matches, 1)
	assert.Equal(t, true, matches.Partial)
	assert.Contains(t, string(matches.Matches[0].Payload), "Joe")
}

func TestOpenSanctionsSuccessfulFullResponse(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("", "", "")
	cfg := models.ScreeningConfig{}
	query := models.OpenSanctionsQuery{
		Config: cfg,
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Thing",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"bob"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{MatchThreshold: 70},
	}

	body, _ := os.ReadFile("../fixtures/opensanctions/response_full.json")

	gock.New(infra.OPEN_SANCTIONS_API_HOST).
		Post("/match/default").
		Reply(http.StatusOK).
		BodyString(string(body))

	matches, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	assert.False(t, gock.HasUnmatchedRequest())
	assert.NoError(t, err)
	assert.Len(t, matches.Matches, 2)
	assert.Equal(t, false, matches.Partial)
	assert.Equal(t, 70, matches.EffectiveThreshold)

	for idx := range 2 {
		if !strings.Contains(string(matches.Matches[idx].Payload), "Joe") &&
			!strings.Contains(string(matches.Matches[idx].Payload), "ACME Inc.") {
			t.Error("payloads did not contain required text")
		}
	}
}

func TestOpenSanctionsSuccessfulFullResponseWithThresholdOverride(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("", "", "")
	cfg := models.ScreeningConfig{Threshold: utils.Ptr(30)}
	query := models.OpenSanctionsQuery{
		Config: cfg,
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Thing",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"bob"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{MatchThreshold: 70},
	}

	body, _ := os.ReadFile("../fixtures/opensanctions/response_full.json")

	gock.New(infra.OPEN_SANCTIONS_API_HOST).
		Post("/match/default").
		Reply(http.StatusOK).
		BodyString(string(body))

	matches, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	for _, r := range gock.GetUnmatchedRequests() {
		fmt.Printf("%#v\n", *r)
	}

	assert.False(t, gock.HasUnmatchedRequest())
	assert.NoError(t, err)
	assert.Len(t, matches.Matches, 2)
	assert.Equal(t, false, matches.Partial)
	assert.Equal(t, 30, matches.EffectiveThreshold)

	for idx := range 2 {
		if !strings.Contains(string(matches.Matches[idx].Payload), "Joe") &&
			!strings.Contains(string(matches.Matches[idx].Payload), "ACME Inc.") {
			t.Error("payloads did not contain required text")
		}
	}
}

func TestOpenSanctionsMultiQueryResponseTruncatedToLimit(t *testing.T) {
	// The fixture has 2 complete subqueries with 3 results each, ENTITY2 being in both: 5 distinct entities.
	// By score desc: ENTITY1 (0.95), ENTITY2 (0.85), ENTITY3 (0.75), ENTITY4 (0.70), ENTITY5 (0.65).
	body, err := os.ReadFile("../fixtures/opensanctions/response_multi_query.json")
	require.NoError(t, err)

	query := models.OpenSanctionsQuery{
		Config: models.ScreeningConfig{},
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type:    "Person",
				Filters: models.OpenSanctionsFilter{"name": []string{"test"}},
			},
			{
				Type:    "Organization",
				Filters: models.OpenSanctionsFilter{"name": []string{"test"}},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{MatchThreshold: 50},
	}

	tests := []struct {
		name            string
		limit           int
		expectedIds     []string
		expectedPartial bool
	}{
		{
			name:            "partial when the limit drops distinct matches",
			limit:           3,
			expectedIds:     []string{"ENTITY1", "ENTITY2", "ENTITY3"},
			expectedPartial: true,
		},
		{
			name:            "not partial when the matches fit in the limit once deduplicated",
			limit:           5,
			expectedIds:     []string{"ENTITY1", "ENTITY2", "ENTITY3", "ENTITY4", "ENTITY5"},
			expectedPartial: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer gock.Off()

			repo := getMockedOpenSanctionsRepository("", "", "")

			gock.New(infra.OPEN_SANCTIONS_API_HOST).
				Post("/match/default").
				Reply(http.StatusOK).
				BodyString(strings.Replace(string(body), `"limit": 3`, fmt.Sprintf(`"limit": %d`, tt.limit), 1))

			matches, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

			assert.False(t, gock.HasUnmatchedRequest())
			require.NoError(t, err)

			ids := pure_utils.Map(matches.Matches, func(m models.ScreeningMatch) string { return m.EntityId })
			assert.Equal(t, tt.expectedIds, ids)
			assert.Equal(t, len(tt.expectedIds), matches.Count)
			assert.Equal(t, tt.expectedPartial, matches.Partial)
		})
	}
}

func TestOpenSanctionsSearchRequest_ObjectTypesFilter(t *testing.T) {
	repo := getMockedOpenSanctionsRepository("", "", "")
	provider := repo.GetProvider(models.ScreeningProviderOpenSanctions)

	baseQuery := models.OpenSanctionsQuery{
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type:    "Person",
				Filters: models.OpenSanctionsFilter{"name": []string{"John Doe"}},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{},
	}

	t.Run("sets programId filter when ObjectTypes is non-empty", func(t *testing.T) {
		query := baseQuery
		query.ObjectTypes = []string{"person_A", "person_B"}

		_, body, err := provider.SearchRequest(context.TODO(), &query)
		assert.NoError(t, err)

		var req openSanctionsRequest
		assert.NoError(t, json.Unmarshal(body, &req))
		assert.Len(t, req.Queries, 1)
		for _, subquery := range req.Queries {
			assert.Equal(t,
				[][]string{{"person_A", "person_B"}},
				subquery.Filters["properties."+models.ContinuousScreeningObjectTypeProperty],
			)
		}
	})

	t.Run("omits programId filter when ObjectTypes is empty", func(t *testing.T) {
		query := baseQuery
		query.ObjectTypes = nil

		_, body, err := provider.SearchRequest(context.TODO(), &query)
		assert.NoError(t, err)

		var req openSanctionsRequest
		assert.NoError(t, json.Unmarshal(body, &req))
		for _, subquery := range req.Queries {
			assert.Empty(t, subquery.Filters)
		}
	})
}

func TestDatasetOutdatedDetector(t *testing.T) {
	type spec struct {
		schedule        string
		upstreamVersion string
		lastChange      time.Time
		localVersion    string
		updatedAt       time.Time
		expected        bool
	}

	now := func() time.Time {
		return time.Date(2025, 1, 23, 11, 0, 0, 0, time.UTC)
	}

	hr := func(offset int) time.Time {
		return now().Add(time.Duration(offset) * time.Hour)
	}

	tts := []spec{
		{"", "v1", hr(0), "v1", hr(-1000), true},
		{"* * * * *", "v2", hr(0), "v1", hr(-1000), false},
		{"0 */2 * * *", "v2", hr(0), "v1", hr(-1), true},
		{"0 */2 * * *", "v2", hr(-6), "v1", hr(-7), false},
		{"0 */12 * * *", "v2", hr(-6), "v1", hr(-7), true},
		{"0 */12 * * *", "v2", hr(-6), "v1", hr(-20), false},
		{"0 */12 * * *", "v2", hr(0), "v1", hr(-25), false},
	}

	for _, tt := range tts {
		dataset := models.OpenSanctionsDatasetFreshness{
			Version:    tt.localVersion,
			LastExport: tt.updatedAt,
			Upstream: models.OpenSanctionsUpstreamDatasetFreshness{
				Version:    tt.upstreamVersion,
				Schedule:   tt.schedule,
				LastExport: tt.lastChange,
			},
		}

		assert.NoError(t, dataset.CheckIsUpToDate(now))
		assert.Equal(t, tt.expected, dataset.UpToDate)
	}
}

func TestOpenSanctionsSearch_PartialSubqueryFailure(t *testing.T) {
	defer gock.Off()

	repo := getMockedOpenSanctionsRepository("", "", "")
	body, err := os.ReadFile("../fixtures/opensanctions/response_multi_query_partial_error.json")
	if err != nil {
		t.Fatalf("failed to read fixture file: %v", err)
	}

	gock.New(infra.OPEN_SANCTIONS_API_HOST).
		Post("/match/default").
		Reply(http.StatusOK).
		Body(bytes.NewReader(body))

	query := models.OpenSanctionsQuery{
		Config: models.ScreeningConfig{},
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type: "Person",
				Filters: models.OpenSanctionsFilter{
					"name": []string{"test"},
				},
			},
		},
		OrgConfig: models.OrganizationOpenSanctionsConfig{MatchThreshold: 70},
	}

	_, searchErr := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

	assert.NotNil(t, searchErr)

	unwrappedErrs := []error{}
	var joinErr interface{ Unwrap() []error }
	if errors.As(searchErr, &joinErr) {
		unwrappedErrs = joinErr.Unwrap()
	}

	errorsByMessage := make(map[string]*HTTPError)
	for _, e := range unwrappedErrs {
		var httpErr *HTTPError
		assert.True(t, errors.As(e, &httpErr), "expected HTTPError, got %T", e)
		errorsByMessage[httpErr.Message] = httpErr
		assert.True(t,
			strings.Contains(httpErr.Message, "subquery") && strings.Contains(httpErr.Message, "failed"),
			"expected message format 'subquery <name> failed', got: %s", httpErr.Message)
	}

	assert.Len(t, errorsByMessage, 2, "expected 2 distinct error messages")

	assert.Contains(t, errorsByMessage, "subquery query_pep failed")
	assert.Equal(t, http.StatusBadRequest, errorsByMessage["subquery query_pep failed"].StatusCode,
		"expected query_pep to have status 400")

	assert.Contains(t, errorsByMessage, "subquery query_user failed")
	assert.Equal(t, http.StatusServiceUnavailable, errorsByMessage["subquery query_user failed"].StatusCode,
		"expected query_user to have status 503")
}

func getMockedMotivaRepository(version string) OpenSanctionsRepository {
	client := &http.Client{Transport: &http.Transport{}}

	gock.CleanUnmatchedRequest()
	gock.InterceptClient(client)

	host := "http://motiva.local"
	if version == "" {
		gock.New(host).Get("/-/version").Reply(http.StatusNotFound)
	} else {
		gock.New(host).Get("/-/version").Reply(http.StatusOK).JSON(map[string]string{"motiva": version})
	}

	return OpenSanctionsRepository{
		Config: infra.InitializeScreening(context.TODO(), client, host, "", ""),
	}
}

func TestSearchRequest_Explain(t *testing.T) {
	defer gock.Off()

	tests := []struct {
		name          string
		motiva        string
		explain       bool
		expectExplain bool
	}{
		{name: "explained query on motiva v0.10.1", motiva: "v0.10.1", explain: true, expectExplain: true},
		{name: "explained query on a later prerelease", motiva: "v0.12.0-rc.1", explain: true, expectExplain: true},
		{name: "unexplained query", motiva: "v0.10.1", explain: false, expectExplain: false},
		{name: "motiva before explain support", motiva: "v0.10.0", explain: true, expectExplain: false},
		{name: "not motiva", motiva: "", explain: true, expectExplain: false},
	}

	for _, provider := range []models.ScreeningProvider{
		models.ScreeningProviderOpenSanctions,
		models.ScreeningProviderLexisNexis,
	} {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%s/%s", provider, tt.name), func(t *testing.T) {
				repo := getMockedMotivaRepository(tt.motiva)
				query := models.OpenSanctionsQuery{
					Queries: []models.OpenSanctionsCheckQuery{
						{Type: "Person", Filters: models.OpenSanctionsFilter{"name": []string{"John Doe"}}},
					},
					Explain: tt.explain,
				}

				qs := repo.GetProvider(provider).BuildQueryString(context.TODO(), &query.Config, &query)

				if tt.expectExplain {
					assert.Equal(t, "true", qs.Get("explain"))
				} else {
					assert.False(t, qs.Has("explain"))
				}

				// Entity enrichment builds its query string without a query: never explained.
				assert.False(t, repo.GetProvider(provider).BuildQueryString(context.TODO(), nil, nil).Has("explain"))
			})
		}
	}
}

func TestSearch_RequireAllExcludedEntityIds(t *testing.T) {
	defer gock.Off()

	tests := []struct {
		name        string
		motiva      string
		expectError bool
	}{
		{name: "motiva before body params support refuses", motiva: "v0.6.0", expectError: true},
		{name: "motiva with body params sends the search", motiva: "v0.13.1", expectError: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Drop mocks left pending by the previous subtest, IsPending below is global
			gock.Off()
			repo := getMockedMotivaRepository(tt.motiva)
			query := models.OpenSanctionsQuery{
				Config: models.ScreeningConfig{},
				Queries: []models.OpenSanctionsCheckQuery{
					{Type: "Thing", Filters: models.OpenSanctionsFilter{"name": []string{"bob"}}},
				},
				WhitelistedEntityIds:        []string{"entity_1", "entity_2"},
				RequireAllExcludedEntityIds: true,
			}

			gock.New("http://motiva.local").
				Post("/match/default").
				Reply(http.StatusOK).
				BodyString(`{"responses": {}}`)

			_, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)

			if tt.expectError {
				assert.ErrorIs(t, err, models.UnprocessableEntityError)
				assert.True(t, gock.IsPending(), "the search must not be sent")
			} else {
				assert.NoError(t, err)
				assert.False(t, gock.IsPending(), "the search must be sent")
			}
		})
	}
}

func TestOpenSanctionsSearchErrorKeepsMotivaReason(t *testing.T) {
	tcs := []struct {
		name               string
		status             int
		body               string
		expectMissingScope bool
		expectedMessage    string
	}{
		{
			name:               "404 from Motiva v0.11 is a missing scope and keeps its reason",
			status:             http.StatusNotFound,
			body:               `{"message":"missing resource"}`,
			expectMissingScope: true,
			expectedMessage:    "screening API returned status 404 on marble_org_abc: missing resource",
		},
		{
			name:               "404 from Motiva v0.13 is a missing scope and keeps its reason",
			status:             http.StatusNotFound,
			body:               `{"message":"missing scope","details":["scope marble_org_abc not found in the index"]}`,
			expectMissingScope: true,
			expectedMessage: "screening API returned status 404 on marble_org_abc: " +
				"missing scope (scope marble_org_abc not found in the index)",
		},
		{
			name:               "404 with a non-JSON body is still a missing scope",
			status:             http.StatusNotFound,
			body:               "index not found\n",
			expectMissingScope: true,
			expectedMessage:    "screening API returned status 404 on marble_org_abc: screening API error",
		},
		{
			name:               "500 is not a missing scope but keeps Motiva's reason",
			status:             http.StatusInternalServerError,
			body:               `{"message":"internal failure"}`,
			expectMissingScope: false,
			expectedMessage:    "screening API returned status 500 on marble_org_abc: internal failure",
		},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			defer gock.Off()

			repo := getMockedOpenSanctionsRepository("https://yente.local", "", "")
			query := models.OpenSanctionsQuery{
				Queries: []models.OpenSanctionsCheckQuery{
					{Type: "Thing", Filters: models.OpenSanctionsFilter{"name": []string{"bob"}}},
				},
				Scope: "marble_org_abc",
			}

			gock.New("https://yente.local").
				Post("/match/marble_org_abc").
				Reply(tc.status).
				BodyString(tc.body)

			_, err := repo.Search(context.TODO(), models.ScreeningProviderOpenSanctions, query)
			require.Error(t, err)
			assert.False(t, gock.HasUnmatchedRequest())

			var httpErr *HTTPError
			require.True(t, errors.As(err, &httpErr))
			assert.Equal(t, tc.status, httpErr.StatusCode)
			assert.Equal(t, tc.expectMissingScope, httpErr.IsMissingScope())
			assert.Equal(t, tc.expectedMessage, httpErr.Error())
		})
	}
}

func TestHTTPErrorIsMissingScopeRequiresCallerScope(t *testing.T) {
	// A 404 without a caller-chosen scope (subquery, default scope) must not be taken for a missing scope.
	err := &HTTPError{StatusCode: http.StatusNotFound, Message: "subquery q1 failed"}
	assert.False(t, err.IsMissingScope())
	assert.Equal(t, "screening API returned status 404: subquery q1 failed", err.Error())
}

func TestGetRawCatalogUnavailableIsTransient(t *testing.T) {
	defer gock.Off()

	gock.New("https://yente.local").Get("/catalog").Reply(http.StatusServiceUnavailable)

	_, err := getMockedOpenSanctionsRepository("https://yente.local", "", "").
		GetRawCatalog(context.TODO(), models.ScreeningProviderOpenSanctions)

	var httpErr *HTTPError
	require.True(t, errors.As(err, &httpErr))
	assert.True(t, httpErr.IsTransient())
}
