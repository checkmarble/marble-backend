package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/utils"
)

const mcpMaxRequestBytes = 1 << 20

func handleMcp(uc usecases.Usecases) gin.HandlerFunc {
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return newAnalyticsMcpServer(r.Context(), usecasesWithCreds(r.Context(), uc))
	}, &mcp.StreamableHTTPOptions{
		// A fresh server (bound to the caller's credentials) is built for each request.
		Stateless: true,
		// The timeout middleware buffers the response, which rules out SSE streams.
		JSONResponse:        true,
		MaxRequestBodyBytes: mcpMaxRequestBytes,
	})

	return gin.WrapH(handler)
}

func newAnalyticsMcpServer(ctx context.Context, ucc *usecases.UsecasesWithCreds) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "marble-analytics"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_scenarios",
		Description: "List the scenarios of the organization. Call this first: every analytics tool needs a scenario_id.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		scenarioUc := ucc.NewScenarioUsecase()
		scenarios, err := scenarioUc.ListScenarios(ctx, ucc.Credentials.OrganizationId)
		if err != nil {
			return nil, nil, mcpToolError(ctx, err)
		}

		return mcpJsonResult(pure_utils.Map(scenarios, dto.AdaptMcpScenario))
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "get_analytics_dimensions",
		Description: "List the custom dimensions (fields of the trigger object or of linked ingested data) that can be used in " +
			"the `filters` of the other tools for a scenario. A dimension is NULL on decisions made before it was configured, " +
			"so filtering on it excludes older decisions.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in dto.McpDimensionsInput) (*mcp.CallToolResult, any, error) {
		req, err := in.ToRequest()
		if err != nil {
			return nil, nil, mcpToolError(ctx, err)
		}
		if err := mcpCheckAnalyticsAccess(ctx, ucc); err != nil {
			return nil, nil, err
		}

		filters, err := ucc.NewAnalyticsMetadataUsecase().GetAvailableFilters(ctx, req)
		if err != nil {
			return nil, nil, mcpToolError(ctx, err)
		}

		return mcpJsonResult(pure_utils.Map(filters, dto.AdaptAnalyticsAvailableFilter))
	})

	queries := ucc.NewAnalyticsQueryUsecase()

	const freshness = " Data is exported from the main database about once an hour, so the most recent decisions may be missing."

	addMcpAnalyticsTool(ctx, server, ucc, "decision_outcomes_per_day",
		"Number of decisions per day and outcome (approve, review, block_and_review, decline)."+freshness,
		queries.DecisionOutcomePerDay)
	addMcpAnalyticsTool(ctx, server, ucc, "decision_score_distribution",
		"Number of decisions for each score value."+freshness,
		queries.DecisionsScoreDistribution)
	addMcpAnalyticsTool(ctx, server, ucc, "rule_hit_stats",
		"Per rule: hit_count, hit_ratio (% of decisions where the rule hit), false_positive_ratio (%), distinct_pivots "+
			"(number of distinct entities hit) and repeat_ratio (% of hits on an entity already hit by the rule)."+freshness,
		queries.RuleHitTable)
	addMcpAnalyticsTool(ctx, server, ucc, "rule_vs_decision_outcome",
		"For each rule, number of decisions where it hit, split by the final decision outcome."+freshness,
		queries.RuleVsDecisionOutcome)
	addMcpAnalyticsTool(ctx, server, ucc, "rule_cooccurrence",
		"Pairs of rules that hit on the same decision, with the number of such decisions (`hits`)."+freshness,
		queries.RuleCoOccurenceMatrix)
	addMcpAnalyticsTool(ctx, server, ucc, "screening_hit_stats",
		"Per screening configuration: number of executions, hits (executions with at least one match), hit_ratio (%) "+
			"and average number of matches per hit."+freshness,
		queries.ScreeningHits)

	return server
}

func addMcpAnalyticsTool[T any](
	ctx context.Context,
	server *mcp.Server,
	ucc *usecases.UsecasesWithCreds,
	name, description string,
	query func(context.Context, dto.AnalyticsQueryFilters) ([]T, error),
) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description},
		func(_ context.Context, _ *mcp.CallToolRequest, in dto.McpAnalyticsQueryInput) (*mcp.CallToolResult, any, error) {
			filters, err := in.ToFilters(ucc.Credentials.OrganizationId)
			if err != nil {
				return nil, nil, mcpToolError(ctx, err)
			}
			if err := mcpCheckAnalyticsAccess(ctx, ucc); err != nil {
				return nil, nil, err
			}

			results, err := query(ctx, filters)
			if err != nil {
				return nil, nil, mcpToolError(ctx, err)
			}

			return mcpJsonResult(results)
		})
}

// Without this check, a missing license or configuration would come back as an empty result,
// which a model would read as "no data".
func mcpCheckAnalyticsAccess(ctx context.Context, ucc *usecases.UsecasesWithCreds) error {
	features, err := ucc.NewFeatureAccessReader().GetOrganizationFeatureAccess(ctx, ucc.Credentials.OrganizationId, nil)
	if err != nil {
		return mcpToolError(ctx, err)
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

func mcpJsonResult(v any) (*mcp.CallToolResult, any, error) {
	out, err := json.Marshal(v)
	if err != nil {
		return nil, nil, errors.New("internal error")
	}

	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(out)}}}, nil, nil
}

// The error text is sent to the model: it must not leak internals (DuckDB errors can contain database credentials)
// nor the existence of resources of other organizations.
func mcpToolError(ctx context.Context, err error) error {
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
