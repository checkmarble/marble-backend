package dto

import (
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

// StableRuleId identifies a rule across iterations: drafts created from an iteration keep it.
// StableId holds the same value under the key org export/import files use.
type RuleDto struct {
	Id                   string    `json:"id"`
	StableId             string    `json:"stable_id"`
	StableRuleId         string    `json:"stable_rule_id"`
	ScenarioIterationId  string    `json:"scenario_iteration_id"`
	DisplayOrder         int       `json:"display_order"`
	Name                 string    `json:"name"`
	Description          string    `json:"description"`
	AiDescription        string    `json:"ai_description"`
	FormulaAstExpression *NodeDto  `json:"formula_ast_expression"`
	ScoreModifier        int       `json:"score_modifier"`
	CreatedAt            time.Time `json:"created_at"`
	RuleGroup            string    `json:"rule_group"`
}

type RuleMetadataDto struct {
	Id                  string    `json:"id"`
	ScenarioIterationId string    `json:"scenario_iteration_id"`
	DisplayOrder        int       `json:"display_order"`
	Name                string    `json:"name"`
	Description         string    `json:"description"`
	AiDescription       string    `json:"ai_description"`
	ScoreModifier       int       `json:"score_modifier"`
	CreatedAt           time.Time `json:"created_at"`
	RuleGroup           string    `json:"rule_group"`
	StableRuleId        string    `json:"stable_rule_id"`
}

type CreateRuleInputBody struct {
	ScenarioIterationId  string   `json:"scenario_iteration_id"`
	DisplayOrder         int      `json:"display_order"`
	Name                 string   `json:"name"`
	Description          string   `json:"description"`
	FormulaAstExpression *NodeDto `json:"formula_ast_expression"`
	ScoreModifier        int      `json:"score_modifier"`
	RuleGroup            string   `json:"rule_group"`
}

type UpdateRuleBody struct {
	DisplayOrder         *int     `json:"display_order,omitempty"`
	Name                 *string  `json:"name,omitempty"`
	Description          *string  `json:"description,omitempty"`
	FormulaAstExpression *NodeDto `json:"formula_ast_expression"`
	ScoreModifier        *int     `json:"score_modifier,omitempty"`
	RuleGroup            *string  `json:"rule_group"`
}

func AdaptRuleDto(rule models.Rule) (RuleDto, error) {
	var formulaAstExpression *NodeDto
	if rule.FormulaAstExpression != nil {
		nodeDto, err := AdaptNodeDto(*rule.FormulaAstExpression)
		if err != nil {
			return RuleDto{}, err
		}
		formulaAstExpression = &nodeDto
	}

	return RuleDto{
		Id:                   rule.Id,
		StableId:             rule.StableRuleId,
		StableRuleId:         rule.StableRuleId,
		ScenarioIterationId:  rule.ScenarioIterationId,
		DisplayOrder:         rule.DisplayOrder,
		Name:                 rule.Name,
		Description:          rule.Description,
		AiDescription:        rule.AiDescription,
		FormulaAstExpression: formulaAstExpression,
		ScoreModifier:        rule.ScoreModifier,
		CreatedAt:            rule.CreatedAt,
		RuleGroup:            rule.RuleGroup,
	}, nil
}

func AdaptRuleMetadataDto(rule models.RuleMetadata) RuleMetadataDto {
	return RuleMetadataDto{
		Id:                  rule.Id,
		ScenarioIterationId: rule.ScenarioIterationId,
		DisplayOrder:        rule.DisplayOrder,
		Name:                rule.Name,
		Description:         rule.Description,
		AiDescription:       rule.AiDescription,
		ScoreModifier:       rule.ScoreModifier,
		CreatedAt:           rule.CreatedAt,
		RuleGroup:           rule.RuleGroup,
		StableRuleId:        rule.StableRuleId,
	}
}

func AdaptCreateRuleInput(body CreateRuleInputBody, organizationId uuid.UUID) (models.CreateRuleInput, error) {
	createRuleInput := models.CreateRuleInput{
		OrganizationId:       organizationId,
		ScenarioIterationId:  body.ScenarioIterationId,
		DisplayOrder:         body.DisplayOrder,
		Name:                 body.Name,
		Description:          body.Description,
		FormulaAstExpression: nil,
		ScoreModifier:        body.ScoreModifier,
		RuleGroup:            body.RuleGroup,
	}

	if body.FormulaAstExpression != nil {
		node, err := AdaptASTNode(*body.FormulaAstExpression)
		if err != nil {
			return models.CreateRuleInput{}, errors.Wrap(
				errors.Join(err, models.BadParameterError), "could not adapt formula ast expression")
		}
		createRuleInput.FormulaAstExpression = &node
	}

	return createRuleInput, nil
}

func AdaptUpdateRule(ruleId string, body UpdateRuleBody) (models.UpdateRuleInput, error) {
	updateRuleInput := models.UpdateRuleInput{
		Id:                   ruleId,
		DisplayOrder:         body.DisplayOrder,
		Name:                 body.Name,
		Description:          body.Description,
		FormulaAstExpression: nil,
		ScoreModifier:        body.ScoreModifier,
		RuleGroup:            body.RuleGroup,
	}

	if body.FormulaAstExpression != nil {
		node, err := AdaptASTNode(*body.FormulaAstExpression)
		if err != nil {
			return models.UpdateRuleInput{}, errors.Wrap(
				errors.Join(err, models.BadParameterError), "could not adapt formula ast expression")
		}
		updateRuleInput.FormulaAstExpression = &node
	}

	return updateRuleInput, nil
}

type AiRuleDescriptionDto struct {
	Description string `json:"description"`
	IsRuleValid bool   `json:"is_rule_valid"`
}

func AdaptAiRuleDescriptionDto(aiRuleDescription models.AiRuleDescription) AiRuleDescriptionDto {
	return AiRuleDescriptionDto{
		Description: aiRuleDescription.Description,
		IsRuleValid: aiRuleDescription.IsRuleValid,
	}
}

type AiDescriptionASTInputDto struct {
	AST_expression NodeDto `json:"ast_expression"`
}
