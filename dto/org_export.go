package dto

import (
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
)

func AdaptImportOrgDto(org models.Organization) ImportOrg {
	var screeningProviders map[string]models.ScreeningProvider
	if len(org.OpenSanctionsConfig.Providers) > 0 {
		screeningProviders = make(map[string]models.ScreeningProvider, len(org.OpenSanctionsConfig.Providers))
		for feature, provider := range org.OpenSanctionsConfig.Providers {
			screeningProviders[string(feature)] = provider
		}
	}

	var environment *string
	if org.Environment != models.OrganizationEnvironmentUnknown {
		environment = utils.Ptr(org.Environment.String())
	}

	return ImportOrg{
		Name: org.Name,
		UpdateOrganizationBodyDto: UpdateOrganizationBodyDto{
			DefaultScenarioTimezone: org.DefaultScenarioTimezone,
			SanctionsThreshold:      utils.Ptr(org.OpenSanctionsConfig.MatchThreshold),
			SanctionsLimit:          utils.Ptr(org.OpenSanctionsConfig.MatchLimit),
			ScreeningProviders:      screeningProviders,
			AutoAssignQueueLimit:    utils.Ptr(org.AutoAssignQueueLimit),
			SentryReplayEnabled:     utils.Ptr(org.SentryReplayEnabled),
			Environment:             environment,
			// NULL is exported too, so an import resets a limit to the instance default.
			SessionMaxAgeSeconds:      pure_utils.NullFromPtr(org.SessionMaxAgeSeconds),
			SessionIdleTimeoutSeconds: pure_utils.NullFromPtr(org.SessionIdleTimeoutSeconds),
		},
	}
}

func AdaptImportDataModelDto(
	dataModel models.DataModel,
	links []models.LinkToSingle,
	pivots []models.PivotMetadata,
	options map[string]models.DataModelOptions,
) ImportDataModel {
	tables := make([]Table, 0, len(dataModel.Tables))
	navigationOptions := make(map[string][]CreateNavigationOptionInput)
	tableOptions := make(map[string]ImportDataModelOptions)

	for _, table := range dataModel.Tables {
		if opts, ok := options[table.ID]; ok {
			tableOptions[table.ID] = adaptImportDataModelOptions(table, opts)
		}

		// Extract navigation options to top-level map keyed by source table ID
		for _, navOption := range table.NavigationOptions {
			navigationOptions[navOption.SourceTableId] = append(
				navigationOptions[navOption.SourceTableId],
				CreateNavigationOptionInput{
					SourceFieldId:   navOption.SourceFieldId,
					TargetTableId:   navOption.TargetTableId,
					FilterFieldId:   navOption.FilterFieldId,
					OrderingFieldId: navOption.OrderingFieldId,
				},
			)
		}

		var ftmEntity *string
		if table.FTMEntity != nil {
			ftmEntity = utils.Ptr(table.FTMEntity.String())
		}

		// Build table without LinksToSingle and NavigationOptions (those go at top level)
		tables = append(tables, Table{
			ID:                   table.ID,
			Name:                 table.Name,
			Description:          table.Description,
			Fields:               pure_utils.MapValues(table.Fields, adaptDataModelField),
			FTMEntity:            ftmEntity,
			Alias:                table.Alias,
			SemanticType:         table.SemanticType,
			CaptionField:         table.CaptionField,
			PrimaryOrderingField: table.PrimaryOrderingField,
			Metadata:             table.Metadata,
			Lifecycle:            table.Lifecycle,
		})
	}

	return ImportDataModel{
		Tables:            tables,
		Links:             pure_utils.Map(links, adaptDataModelLink),
		Pivots:            pure_utils.Map(pivots, AdaptPivotMetadataDto),
		NavigationOptions: navigationOptions,
		Options:           tableOptions,
	}
}

// adaptImportDataModelOptions drops the fields which no longer exist: options are not cleaned up
// when a field is deleted.
func adaptImportDataModelOptions(table models.Table, options models.DataModelOptions) ImportDataModelOptions {
	fieldIds := make(map[string]bool, len(table.Fields))
	for _, field := range table.Fields {
		fieldIds[field.ID] = true
	}
	existing := func(ids []string) []string {
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			if fieldIds[id] {
				out = append(out, id)
			}
		}
		return out
	}

	return ImportDataModelOptions{
		DisplayedFields: existing(options.DisplayedFields),
		FieldOrder:      existing(options.FieldOrder),
	}
}

func AdaptImportTagDto(tag models.Tag) ImportTag {
	return ImportTag{
		CreateTagBody: CreateTagBody{
			Name:   tag.Name,
			Color:  tag.Color,
			Target: string(tag.Target),
		},
		Id: tag.Id,
	}
}

func AdaptImportCustomListDto(list models.CustomList, values []models.CustomListValue) ImportCustomList {
	return ImportCustomList{
		CustomList: AdaptCustomListDto(list),
		Deleted:    list.DeletedAt != nil,
		Values: pure_utils.Map(values, func(v models.CustomListValue) string {
			switch {
			case v.Value != nil:
				return *v.Value
			case v.CidrValue != nil:
				return v.CidrValue.String()
			default:
				return ""
			}
		}),
	}
}

func AdaptImportScenarioDto(
	scenario models.Scenario,
	iterationBody ScenarioIterationBodyDto,
	screeningConfigs []models.ScreeningConfig,
	draft bool,
) ImportScenario {
	extras := make(map[string]ImportScreeningConfigExtras)
	for _, scc := range screeningConfigs {
		extra := ImportScreeningConfigExtras{
			Weights:       scc.Weights,
			EmptyDatasets: scc.Datasets != nil && len(scc.Datasets) == 0,
		}
		if extra.Weights != nil || extra.EmptyDatasets {
			extras[scc.Id] = extra
		}
	}

	return ImportScenario{
		Scenario:              AdaptScenarioDto(scenario),
		Iteration:             iterationBody,
		Draft:                 draft,
		ScreeningConfigExtras: extras,
	}
}

func AdaptImportWorkflowDto(workflow models.Workflow) ImportWorkflow {
	return ImportWorkflow{
		WorkflowRuleDto: AdaptWorkflowRule(workflow.WorkflowRule),
		ScenarioId:      workflow.ScenarioId,
		Conditions:      pure_utils.Map(workflow.Conditions, AdaptWorkflowCondition),
		Actions:         pure_utils.Map(workflow.Actions, AdaptWorkflowAction),
	}
}

func AdaptImportContinuousScreeningConfigDto(config models.ContinuousScreeningConfig) ImportContinuousScreeningConfig {
	return ImportContinuousScreeningConfig{
		Name:           config.Name,
		Description:    config.Description,
		InboxId:        config.InboxId,
		Provider:       config.Provider,
		ObjectTypes:    config.ObjectTypes,
		Algorithm:      config.Algorithm,
		Datasets:       config.Datasets,
		Filters:        config.Filters,
		MatchThreshold: config.MatchThreshold,
		MatchLimit:     config.MatchLimit,
		Weights:        config.Weights,
	}
}

func AdaptImportScoringRulesetDto(ruleset models.ScoringRuleset) (ImportScoringRuleset, error) {
	rules := make([]ImportScoringRule, len(ruleset.Rules))
	for i, rule := range ruleset.Rules {
		node, err := AdaptNodeDto(rule.Ast)
		if err != nil {
			return ImportScoringRuleset{}, err
		}
		rules[i] = ImportScoringRule{
			StableId:    rule.StableId,
			Name:        rule.Name,
			Description: rule.Description,
			RiskType:    string(rule.RiskType),
			Ast:         node,
		}
	}

	return ImportScoringRuleset{
		RecordType:             ruleset.RecordType,
		Name:                   ruleset.Name,
		Description:            ruleset.Description,
		Thresholds:             ruleset.Thresholds,
		CooldownSeconds:        int(ruleset.Cooldown.Seconds()),
		ScoringIntervalSeconds: int(ruleset.ScoringInterval.Seconds()),
		Draft:                  ruleset.Status == models.ScoreRulesetDraft,
		Rules:                  rules,
	}, nil
}
