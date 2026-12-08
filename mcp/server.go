package mcp

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/cockroachdb/errors"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/utils"
)

const maxRequestBytes = 1 << 20

func NewHandler(uc usecases.Usecases) http.Handler {
	handler := mcpsdk.NewStreamableHTTPHandler(func(r *http.Request) *mcpsdk.Server {
		return newAnalyticsServer(r.Context(), usecasesWithCreds(r.Context(), uc))
	}, &mcpsdk.StreamableHTTPOptions{
		// A fresh server (bound to the caller's credentials) is built for each request.
		Stateless: true,
		// The timeout middleware buffers the response, which rules out SSE streams.
		JSONResponse:        true,
		MaxRequestBodyBytes: maxRequestBytes,
	})

	return handler
}

func usecasesWithCreds(ctx context.Context, uc usecases.Usecases) *usecases.UsecasesWithCreds {
	creds, found := utils.CredentialsFromCtx(ctx)
	if !found {
		panic("no credentials in context")
	}

	return &usecases.UsecasesWithCreds{Usecases: uc, Credentials: creds}
}

func newAnalyticsServer(ctx context.Context, ucc *usecases.UsecasesWithCreds) *mcpsdk.Server {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "marble-analytics"}, &mcpsdk.ServerOptions{
		Capabilities: &mcpsdk.ServerCapabilities{Tools: &mcpsdk.ToolCapabilities{}},
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "list_scenarios",
		Description: "List the scenarios of the organization. Call this first: every analytics tool needs a scenario_id.",
	}, func(_ context.Context, _ *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, any, error) {
		scenarioUc := ucc.NewScenarioUsecase()
		scenarios, err := scenarioUc.ListScenarios(ctx, ucc.Credentials.OrganizationId)
		if err != nil {
			return nil, nil, toolError(ctx, err)
		}

		return jsonResult(pure_utils.Map(scenarios, AdaptScenario))
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name: "get_analytics_dimensions",
		Description: "List the custom dimensions (fields of the trigger object or of linked ingested data) that can be used in " +
			"the `filters` of the other tools for a scenario. A dimension is NULL on decisions made before it was configured, " +
			"so filtering on it excludes older decisions.",
	}, func(_ context.Context, _ *mcpsdk.CallToolRequest, in DimensionsInput) (*mcpsdk.CallToolResult, any, error) {
		req, err := in.ToRequest()
		if err != nil {
			return nil, nil, toolError(ctx, err)
		}
		if err := checkAnalyticsAccess(ctx, ucc); err != nil {
			return nil, nil, err
		}

		filters, err := ucc.NewAnalyticsMetadataUsecase().GetAvailableFilters(ctx, req)
		if err != nil {
			return nil, nil, toolError(ctx, err)
		}

		return jsonResult(pure_utils.Map(filters, dto.AdaptAnalyticsAvailableFilter))
	})

	queries := ucc.NewAnalyticsQueryUsecase()

	const freshness = " Data is exported from the main database about once an hour, so the most recent decisions may be missing."

	addAnalyticsTool(ctx, server, ucc, "decision_outcomes_per_day",
		"Number of decisions per day and outcome (approve, review, block_and_review, decline)."+freshness,
		queries.DecisionOutcomePerDay)
	addAnalyticsTool(ctx, server, ucc, "decision_score_distribution",
		"Number of decisions for each score value."+freshness,
		queries.DecisionsScoreDistribution)
	addAnalyticsTool(ctx, server, ucc, "rule_hit_stats",
		"Per rule: hit_count, hit_ratio (% of decisions where the rule hit), false_positive_ratio (%), distinct_pivots "+
			"(number of distinct entities hit) and repeat_ratio (% of hits on an entity already hit by the rule)."+freshness,
		queries.RuleHitTable)
	addAnalyticsTool(ctx, server, ucc, "rule_vs_decision_outcome",
		"For each rule, number of decisions where it hit, split by the final decision outcome."+freshness,
		queries.RuleVsDecisionOutcome)
	addAnalyticsTool(ctx, server, ucc, "rule_cooccurrence",
		"Pairs of rules that hit on the same decision, with the number of such decisions (`hits`)."+freshness,
		queries.RuleCoOccurenceMatrix)
	addAnalyticsTool(ctx, server, ucc, "screening_hit_stats",
		"Per screening configuration: number of executions, hits (executions with at least one match), hit_ratio (%) "+
			"and average number of matches per hit."+freshness,
		queries.ScreeningHits)

	return server
}

func addAnalyticsTool[T any](
	ctx context.Context,
	server *mcpsdk.Server,
	ucc *usecases.UsecasesWithCreds,
	name, description string,
	query func(context.Context, dto.AnalyticsQueryFilters) ([]T, error),
) {
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: name, Description: description, InputSchema: analyticsQueryInputSchema},
		func(_ context.Context, _ *mcpsdk.CallToolRequest, in AnalyticsQueryInput) (*mcpsdk.CallToolResult, any, error) {
			filters, err := in.ToFilters(ucc.Credentials.OrganizationId)
			if err != nil {
				return nil, nil, toolError(ctx, err)
			}
			if err := checkAnalyticsAccess(ctx, ucc); err != nil {
				return nil, nil, err
			}

			results, err := query(ctx, filters)
			if err != nil {
				return nil, nil, toolError(ctx, err)
			}

			return jsonResult(results)
		})
}

// Without this check, a missing license or configuration would come back as an empty result,
// which a model would read as "no data".
func checkAnalyticsAccess(ctx context.Context, ucc *usecases.UsecasesWithCreds) error {
	features, err := ucc.NewFeatureAccessReader().GetOrganizationFeatureAccess(ctx, ucc.Credentials.OrganizationId, nil)
	if err != nil {
		return toolError(ctx, err)
	}

	switch features.Analytics {
	case models.MissingConfiguration:
		return errors.New("analytics is not configured on this server")
	case models.Allowed, models.Test:
		return nil
	default:
		return errors.New("analytics is not included in the license of this organization")
	}
}

func jsonResult(v any) (*mcpsdk.CallToolResult, any, error) {
	out, err := json.Marshal(v)
	if err != nil {
		return nil, nil, errors.New("internal error")
	}

	return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(out)}}}, nil, nil
}

// The error text is sent to the model: it must not leak internals (DuckDB errors can contain database credentials)
// nor the existence of resources of other organizations.
func toolError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, models.BadParameterError):
		return err
	case errors.Is(err, models.NotFoundError), errors.Is(err, models.ForbiddenError):
		return errors.New("scenario not found")
	case repositories.AnalyticsInputError(err) != nil:
		return repositories.AnalyticsInputError(err)
	default:
		utils.LogAndReportSentryError(ctx, err)
		return errors.New("internal error")
	}
}
