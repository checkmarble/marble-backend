package ai_agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/checkmarble/llmberjack"
	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/dto/agent_dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

// Rule assist prompts, each tagged with the feature and model tier it needs. Describing an
// existing rule and building one from natural language are distinct features, so they can be
// tuned independently.
var (
	RULE_DESCRIPTION_PROMPT = promptSpec{
		Path:    models.AiAgentRuleDescriptionPromptPath,
		Feature: models.AiFeatureRuleDescription,
		Tier:    models.AiModelTierLight,
	}
	RULE_GENERATION_PROMPT_STEP1 = promptSpec{
		Path:    models.AiAgentRuleGenerationStep1PromptPath,
		Feature: models.AiFeatureRuleBuilder,
		Tier:    models.AiModelTierHeavy,
	}
	RULE_GENERATION_PROMPT_STEP2 = promptSpec{
		Path:    models.AiAgentRuleGenerationStep2PromptPath,
		Feature: models.AiFeatureRuleBuilder,
		Tier:    models.AiModelTierHeavy,
	}
)

// GenerateRule generates a rule AST from a natural language instruction
// Returns AST + validation without persisting to database (frontend controls save)
func (uc *AiAgentUsecase) GenerateRule(
	ctx context.Context,
	orgId uuid.UUID,
	scenarioId string,
	instruction string,
) (dto.GenerateRuleResponse, error) {
	logger := utils.LoggerFromContext(ctx).With("scenario_id", scenarioId)

	featureAccess, err := uc.featureAccessReader.GetOrganizationFeatureAccess(ctx, orgId, nil)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}
	if !featureAccess.AiRuleBuilding.IsAllowed() {
		return dto.GenerateRuleResponse{}, models.ForbiddenError
	}

	exec := uc.executorFactory.NewExecutor()

	org, err := uc.repository.GetOrganizationById(ctx, exec, orgId)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}

	scenario, err := uc.repository.GetScenarioById(ctx, exec, scenarioId, org.GetScreeningProviderFor(models.ScreeningFeatureTransactionMonitoring))
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}
	if err := uc.enforceSecurityScenario.ReadScenario(scenario); err != nil {
		return dto.GenerateRuleResponse{}, err
	}

	customLists, err := uc.customListUsecase.GetCustomLists(ctx, orgId)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}
	customListsDto := pure_utils.Map(customLists, agent_dto.AdaptCustomListDto)

	dataModel, err := uc.dataModelUsecase.GetDataModel(ctx, orgId, models.DataModelReadOptions{
		IncludeEnums: true, IncludeNavigationOptions: true,
	}, true)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}
	dataModelDto := agent_dto.AdaptDataModelDto(dataModel)

	client, err := uc.GetClient(ctx)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}

	databaseAccessors, err := models.GetLinkedDatabaseIdentifiers(scenario, dataModel)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}
	databaseNodes, err := pure_utils.MapErr(databaseAccessors, dto.AdaptNodeDto)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}

	payloadAccessors, err := models.GetPayloadIdentifiers(scenario, dataModel)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}
	payloadNodes, err := pure_utils.MapErr(payloadAccessors, dto.AdaptNodeDto)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}
	ruleGenerationThinkingLevel := llmberjack.ThinkingLevel(utils.GetEnv(
		"AI_RULE_GENERATION_THINKING_LEVEL",
		string(llmberjack.ThinkingLevelLow),
	))

	provider, model, ruleGenerationPrompt, err := uc.preparePromptWithModel(
		RULE_GENERATION_PROMPT_STEP1, map[string]any{
			"data_model":         dataModelDto,
			"custom_list":        customListsDto,
			"instruction":        instruction,
			"trigger_type":       scenario.TriggerObjectType,
			"database_accessors": databaseNodes,
			"payload_accessors":  payloadNodes,
		},
	)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}

	startedAt := time.Now()
	resp, err := DoLLMRequest(ctx, client, llmberjack.NewRequest[string]().
		WithProvider(provider).
		WithModel(model).
		WithThinkingLevel(ruleGenerationThinkingLevel).
		WithPromptCaching(true).
		WithText(llmberjack.RoleUser, ruleGenerationPrompt).
		CreateThread())
	if err != nil {
		return dto.GenerateRuleResponse{}, errors.Errorf(
			"failed to generate rule from LLM: %w", err,
		)
	}
	logger.DebugContext(ctx, "Rule generation LLM request completed",
		"step", 1,
		"attempt", 1,
		"provider", provider,
		"model", resp.Model,
		"duration_ms", time.Since(startedAt).Milliseconds(),
		"input_tokens", resp.Usage.InputTokens,
		"output_tokens", resp.Usage.OutputTokens,
		"cache_write_tokens", resp.Usage.CacheWriteTokens,
		"cache_read_tokens", resp.Usage.CacheReadTokens,
	)

	ruleAsString, err := resp.Get(0)
	if err != nil {
		return dto.GenerateRuleResponse{}, errors.Errorf("failed to get LLM response: %w", err)
	}

	logger.DebugContext(ctx, fmt.Sprintf("LLM response as string:\n%s\n", ruleAsString))

	provider, model, ruleGenerationPrompt, err = uc.preparePromptWithModel(
		RULE_GENERATION_PROMPT_STEP2, nil,
	)
	if err != nil {
		return dto.GenerateRuleResponse{}, err
	}

	astRequest := llmberjack.NewRequest[string]().
		WithProvider(provider).
		WithModel(model).
		WithThinkingLevel(ruleGenerationThinkingLevel).
		WithPromptCaching(true)

	startedAt = time.Now()
	resp, err = DoLLMRequest(ctx, client, astRequest.
		FromCandidate(resp, 0).
		WithText(llmberjack.RoleUser, ruleGenerationPrompt))
	if err != nil {
		logger.WarnContext(ctx, "Rule generation LLM request failed",
			"step", 2, "attempt", 1, "provider", provider, "model", model,
			"duration_ms", time.Since(startedAt).Milliseconds(), "error", err)
		return dto.GenerateRuleResponse{}, errors.Wrap(err, "failed to generate rule from LLM")
	}
	rawAST, err := resp.Get(0)
	if err != nil {
		logger.WarnContext(ctx, "Rule generation LLM response could not be read",
			"step", 2, "attempt", 1, "provider", provider, "model", resp.Model,
			"duration_ms", time.Since(startedAt).Milliseconds(), "error", err)
		return dto.GenerateRuleResponse{}, errors.Wrap(err, "failed to get LLM response")
	}
	var ruleAstDto dto.NodeDto
	parseErr := json.Unmarshal([]byte(rawAST), &ruleAstDto)
	logger.DebugContext(ctx, "Rule generation LLM request completed",
		"step", 2,
		"attempt", 1,
		"provider", provider,
		"model", resp.Model,
		"duration_ms", time.Since(startedAt).Milliseconds(),
		"input_tokens", resp.Usage.InputTokens,
		"output_tokens", resp.Usage.OutputTokens,
		"cache_write_tokens", resp.Usage.CacheWriteTokens,
		"cache_read_tokens", resp.Usage.CacheReadTokens,
		"json_valid", parseErr == nil,
	)
	logger.DebugContext(ctx, "Rule generation LLM response",
		"step", 2, "attempt", 1, "response", rawAST)

	if parseErr != nil {
		logger.WarnContext(ctx, "Generated rule JSON could not be decoded",
			"step", 2, "attempt", 1, "attempts_remaining", 1, "error", parseErr)
		correctionPrompt, err := uc.preparePrompt(
			models.AiAgentRuleGenerationCorrectionPromptPath,
			map[string]any{"parsing_error": parseErr.Error()},
		)
		if err != nil {
			return dto.GenerateRuleResponse{}, errors.Wrap(err, "failed to prepare rule correction prompt")
		}
		startedAt := time.Now()
		resp, err := DoLLMRequest(ctx, client, astRequest.
			FromCandidate(resp, 0).
			WithText(llmberjack.RoleUser, correctionPrompt))
		if err != nil {
			logger.WarnContext(ctx, "Rule generation LLM request failed",
				"step", 2, "attempt", 2, "provider", provider, "model", model,
				"duration_ms", time.Since(startedAt).Milliseconds(), "error", err)
			return dto.GenerateRuleResponse{}, errors.Wrap(err, "failed to generate rule from LLM")
		}
		rawAST, err := resp.Get(0)
		if err != nil {
			logger.WarnContext(ctx, "Rule generation LLM response could not be read",
				"step", 2, "attempt", 2, "provider", provider, "model", resp.Model,
				"duration_ms", time.Since(startedAt).Milliseconds(), "error", err)
			return dto.GenerateRuleResponse{}, errors.Wrap(err, "failed to get LLM response")
		}
		ruleAstDto = dto.NodeDto{}
		parseErr := json.Unmarshal([]byte(rawAST), &ruleAstDto)
		logger.DebugContext(ctx, "Rule generation LLM request completed",
			"step", 2,
			"attempt", 2,
			"provider", provider,
			"model", resp.Model,
			"duration_ms", time.Since(startedAt).Milliseconds(),
			"input_tokens", resp.Usage.InputTokens,
			"output_tokens", resp.Usage.OutputTokens,
			"cache_write_tokens", resp.Usage.CacheWriteTokens,
			"cache_read_tokens", resp.Usage.CacheReadTokens,
			"json_valid", parseErr == nil,
		)
		logger.DebugContext(ctx, "Rule generation LLM response",
			"step", 2, "attempt", 2, "response", rawAST)
		if parseErr != nil {
			logger.WarnContext(ctx, "Generated rule JSON could not be decoded",
				"step", 2, "attempt", 2, "attempts_remaining", 0, "error", parseErr)
			return dto.GenerateRuleResponse{}, errors.Wrap(parseErr, "failed to parse LLM response as JSON")
		}
	}

	ruleAst, err := dto.AdaptASTNode(ruleAstDto)
	if err != nil {
		return dto.GenerateRuleResponse{}, errors.Errorf("failed to adapt AST node: %w", err)
	}

	astValidation, err := uc.scenarioUsecase.ValidateScenarioAst(ctx,
		orgId, scenario.Id, &ruleAst)
	if err != nil {
		return dto.GenerateRuleResponse{}, errors.Errorf(
			"failed to validate generated AST: %w", err,
		)
	}

	// Build response with validation details
	var validationErrors []string

	// Convert ScenarioValidationError to strings
	for _, validErr := range astValidation.Errors {
		validationErrors = append(validationErrors, validErr.Error.Error())
	}

	// Convert evaluation errors to strings
	evaluationErrors := astValidation.Evaluation.FlattenErrors()
	for _, err := range evaluationErrors {
		validationErrors = append(validationErrors, err.Error())
	}

	isValid := len(validationErrors) == 0

	logger.DebugContext(
		ctx, "AST validation result",
		"is_valid", isValid,
		"errors_count", len(validationErrors),
	)

	response := dto.GenerateRuleResponse{
		RuleAST: &ruleAstDto,
		Validation: dto.ASTValidationDetail{
			IsValid:  isValid,
			Errors:   validationErrors,
			Warnings: []string{},
		},
	}

	return response, nil
}

type aiRuleDescriptionOutput struct {
	Description string `json:"description" jsonschema_description:"The description of the rule"`
}

// AiASTDescription generates a description for a given AST node
// Requires permissions to read the data model and custom lists
// Require permission to read scenario (needed for ast validation)
func (uc *AiAgentUsecase) AiASTDescription(
	ctx context.Context,
	orgId uuid.UUID,
	scenarioId string,
	ruleAST *ast.Node,
) (models.AiRuleDescription, error) {
	// Check if the rule is valid before calling LLM
	astValidation, err := uc.scenarioUsecase.ValidateScenarioAst(ctx, orgId, scenarioId, ruleAST)
	if err != nil {
		return models.AiRuleDescription{}, err
	}
	// Check if the evaluation has errors
	flattenErrors := astValidation.Evaluation.FlattenErrors()
	if len(astValidation.Errors) > 0 || len(flattenErrors) > 0 {
		return models.AiRuleDescription{
			IsRuleValid: false,
		}, nil
	}

	// Get custom list (at least list of custom list with their names and ID)
	customLists, err := uc.customListUsecase.GetCustomLists(ctx, orgId)
	if err != nil {
		return models.AiRuleDescription{}, err
	}
	customListsDto := pure_utils.Map(customLists, agent_dto.AdaptCustomListDto)

	// Get the data model
	dataModel, err := uc.dataModelUsecase.GetDataModel(ctx, orgId, models.DataModelReadOptions{
		IncludeEnums: true, IncludeNavigationOptions: true,
	}, true)
	if err != nil {
		return models.AiRuleDescription{}, err
	}
	dataModelDto := agent_dto.AdaptDataModelDto(dataModel)

	// Get the LLM client and prompt
	client, err := uc.GetClient(ctx)
	if err != nil {
		return models.AiRuleDescription{}, err
	}

	// Execute the LLM prompt and return the result
	provider, model, ruleDescription, err := uc.preparePromptWithModel(
		RULE_DESCRIPTION_PROMPT, map[string]any{
			"data_model":  dataModelDto,
			"custom_list": customListsDto,
			"rule":        ruleAST,
		},
	)
	if err != nil {
		return models.AiRuleDescription{}, err
	}

	aiStudioRequest, err := DoLLMRequest(ctx, client, llmberjack.NewRequest[aiRuleDescriptionOutput]().
		WithProvider(provider).
		WithModel(model).
		WithText(llmberjack.RoleUser, ruleDescription).
		WithThinking(false))
	if err != nil {
		return models.AiRuleDescription{}, err
	}

	ruleDescriptionResponse, err := aiStudioRequest.Get(0)
	if err != nil {
		return models.AiRuleDescription{}, err
	}

	return models.AiRuleDescription{
		Description: ruleDescriptionResponse.Description,
		IsRuleValid: true,
	}, nil
}

// GenerateAndSaveRuleDescription generates an AI description for the given
// persisted rule and stores it on the rule's AiDescription column. It never
// touches the rule's user-authored Description. Returns the underlying error
// unwrapped-enough for callers to check errors.Is(err, models.LLMRateLimitedError).
func (uc *AiAgentUsecase) GenerateAndSaveRuleDescription(ctx context.Context, ruleId string) error {
	exec := uc.executorFactory.NewExecutor()

	rule, err := uc.repository.GetRuleById(ctx, exec, ruleId)
	if err != nil {
		return errors.Errorf("error while getting rule %s: %w", ruleId, err)
	}

	if rule.FormulaAstExpression == nil {
		return nil
	}

	iteration, err := uc.repository.GetScenarioIteration(ctx, exec, rule.ScenarioIterationId, false)
	if err != nil {
		return errors.Errorf("error while getting scenario iteration %s: %w", rule.ScenarioIterationId, err)
	}

	description, err := uc.AiASTDescription(ctx, rule.OrganizationId, iteration.ScenarioId, rule.FormulaAstExpression)
	if err != nil {
		return err
	}
	if !description.IsRuleValid || description.Description == "" {
		return nil
	}

	// Strip markdown image syntax from the stored description: it is rendered
	// as markdown in the UI, and the prompt embeds data-model content.
	sanitizedDescription := SanitizeLLMMarkdown(description.Description)

	return uc.repository.UpdateRule(ctx, exec, models.UpdateRuleInput{
		Id:            rule.Id,
		AiDescription: &sanitizedDescription,
	})
}
