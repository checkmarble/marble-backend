package usecases

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/continuous_screening"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/scoring"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type OrgExportUsecase struct {
	executorFactory executor_factory.ExecutorFactory
	security        security.EnforceSecurityOrgImportImpl
	apiVersion      string

	orgRepository             repositories.OrganizationRepository
	dataModelRepository       repositories.DataModelRepository
	dataModelUsecase          usecase
	tagRepository             TagUseCaseRepository
	customListRepository      repositories.CustomListRepository
	scenarioRepository        repositories.ScenarioUsecaseRepository
	iterationRepository       IterationUsecaseRepository
	screeningConfigRepository ScreeningConfigRepository
	inboxRepository           InboxRepository
	workflowRepository        workflowRepository

	continuousScreeningUsecase *continuous_screening.ContinuousScreeningUsecase
	featureAccessReader        PublicationUsecaseFeatureAccessReader
	scoringRepository          scoring.ScoringRepository
	aiSettingRepository        orgAiSettingRepository
}

type orgAiSettingRepository interface {
	GetAiSetting(ctx context.Context, exec repositories.Executor, orgId uuid.UUID) (*models.AiSetting, error)
	PutAiSetting(ctx context.Context, exec repositories.Executor, orgId uuid.UUID,
		setting models.UpsertAiSetting) (models.AiSetting, error)
}

func NewOrgExportUsecase(
	executorFactory executor_factory.ExecutorFactory,
	security security.EnforceSecurityOrgImportImpl,
	apiVersion string,
	orgRepository repositories.OrganizationRepository,
	dataModelRepository repositories.DataModelRepository,
	dataModelUsecase usecase,
	tagRepository TagUseCaseRepository,
	customListRepository repositories.CustomListRepository,
	scenarioRepository repositories.ScenarioUsecaseRepository,
	iterationRepository IterationUsecaseRepository,
	screeningConfigRepository ScreeningConfigRepository,
	inboxRepository InboxRepository,
	workflowRepository workflowRepository,
	continuousScreeningUsecase *continuous_screening.ContinuousScreeningUsecase,
	featureAccessReader PublicationUsecaseFeatureAccessReader,
	scoringRepository scoring.ScoringRepository,
	aiSettingRepository orgAiSettingRepository,
) OrgExportUsecase {
	return OrgExportUsecase{
		executorFactory:           executorFactory,
		security:                  security,
		apiVersion:                apiVersion,
		orgRepository:             orgRepository,
		dataModelRepository:       dataModelRepository,
		dataModelUsecase:          dataModelUsecase,
		tagRepository:             tagRepository,
		customListRepository:      customListRepository,
		scenarioRepository:        scenarioRepository,
		iterationRepository:       iterationRepository,
		screeningConfigRepository: screeningConfigRepository,
		inboxRepository:           inboxRepository,
		workflowRepository:        workflowRepository,

		continuousScreeningUsecase: continuousScreeningUsecase,
		featureAccessReader:        featureAccessReader,
		scoringRepository:          scoringRepository,
		aiSettingRepository:        aiSettingRepository,
	}
}

func (uc *OrgExportUsecase) Export(ctx context.Context, orgId uuid.UUID) (dto.OrgImport, error) {
	if err := uc.security.ExportOrg(orgId); err != nil {
		return dto.OrgImport{}, err
	}

	exec := uc.executorFactory.NewExecutor()

	// Fetch organization
	org, err := uc.orgRepository.GetOrganizationById(ctx, exec, orgId)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch organization")
	}

	// Fetch data model with navigation options and unicity constraints
	dataModel, err := uc.dataModelUsecase.GetDataModel(ctx, orgId, models.DataModelReadOptions{
		IncludeNavigationOptions:  true,
		IncludeUnicityConstraints: true,
	}, false)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch data model")
	}

	// Fetch links
	links, err := uc.dataModelRepository.GetLinks(ctx, exec, orgId)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch links")
	}

	// Fetch pivots
	pivotMetadatas, err := uc.dataModelRepository.ListPivots(ctx, exec, orgId, nil, false, false)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch pivots")
	}

	dataModelOptions := make(map[string]models.DataModelOptions)
	for _, table := range dataModel.Tables {
		options, err := uc.dataModelRepository.GetDataModelOptionsForTable(ctx, exec, table.ID)
		if err != nil {
			return dto.OrgImport{}, errors.Wrapf(err, "failed to fetch data model options of table %s", table.Name)
		}
		if options != nil {
			dataModelOptions[table.ID] = *options
		}
	}

	// Fetch tags (both case and object targets)
	caseTags, err := uc.tagRepository.ListOrganizationTags(ctx, exec, orgId, models.TagTargetCase, false, nil)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch case tags")
	}
	objectTags, err := uc.tagRepository.ListOrganizationTags(ctx, exec, orgId, models.TagTargetObject, false, nil)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch object tags")
	}
	allTags := append(caseTags, objectTags...)

	// Every custom list read by an exported piece of configuration, deleted ones included
	referencedLists := make(customListReferences)

	// Fetch the latest version of each scenario
	scenarios, err := uc.scenarioRepository.ListScenariosOfOrganization(ctx, exec, orgId, "")
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch scenarios")
	}
	importScenarios := make([]dto.ImportScenario, 0, len(scenarios))
	for _, scenario := range scenarios {
		iteration, draft, err := uc.latestIteration(ctx, exec, orgId, scenario)
		if err != nil {
			return dto.OrgImport{}, errors.Wrapf(err,
				"failed to fetch iteration for scenario %s", scenario.Id)
		}

		if iteration.Id != "" {
			iteration.ScreeningConfigs, err = uc.screeningConfigRepository.ListScreeningConfigs(
				ctx, exec, iteration.Id, false)
			if err != nil {
				return dto.OrgImport{}, errors.Wrapf(err,
					"failed to fetch screening configs for iteration %s", iteration.Id)
			}
		}

		// the import assigns the display order from the position in the file
		slices.SortStableFunc(iteration.Rules, func(a, b models.Rule) int {
			return cmp.Compare(a.DisplayOrder, b.DisplayOrder)
		})
		referencedLists.addIteration(iteration)

		iterationWithBody, err := dto.AdaptScenarioIterationWithBodyDto(iteration)
		if err != nil {
			return dto.OrgImport{}, errors.Wrapf(err,
				"failed to adapt iteration for scenario %s", scenario.Id)
		}

		importScenarios = append(importScenarios, dto.AdaptImportScenarioDto(
			scenario, iterationWithBody.Body, iteration.ScreeningConfigs, draft))
	}

	// Fetch workflows
	workflows, err := uc.workflowRepository.ListAllOrgWorkflows(ctx, exec, orgId)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch workflows")
	}
	// Build set of all exported rule stable IDs (rules + screening configs), to filter out workflow conditions referencing removed rules
	exportedRuleStableIds := make(map[string]struct{})
	for _, importScenario := range importScenarios {
		for _, rule := range importScenario.Iteration.Rules {
			exportedRuleStableIds[rule.StableId] = struct{}{}
		}
		for _, scc := range importScenario.Iteration.ScreeningConfigs {
			exportedRuleStableIds[scc.StableId] = struct{}{}
		}
	}
	exportedTagIds := make(map[string]bool, len(allTags))
	for _, tag := range allTags {
		exportedTagIds[tag.Id] = true
	}

	// Every scenario is exported, so only the conditions can rule a workflow out: those reading
	// rules which are not in the exported iteration.
	filteredWorkflows := make([]models.Workflow, 0, len(workflows))
	referencedInboxes := make([]uuid.UUID, 0)
	for _, workflow := range workflows {
		cleanedConditions, valid := filterWorkflowConditions(ctx, workflow, exportedRuleStableIds)
		if !valid {
			continue
		}
		workflow.Conditions = cleanedConditions

		if err := referencedLists.addWorkflowConditions(workflow.Conditions); err != nil {
			return dto.OrgImport{}, errors.Wrapf(err, "failed to read workflow %s", workflow.Id)
		}
		for i, action := range workflow.Actions {
			if action.Action != models.WorkflowCreateCase && action.Action != models.WorkflowAddToCaseIfPossible {
				continue
			}
			spec, err := models.ParseWorkflowAction[dto.WorkflowActionCaseParams](action)
			if err != nil {
				return dto.OrgImport{}, errors.Wrapf(err, "failed to read workflow %s", workflow.Id)
			}
			params := spec.Params

			if params.TitleTemplate != nil {
				if err := referencedLists.addNodeDto(*params.TitleTemplate); err != nil {
					return dto.OrgImport{}, errors.Wrapf(err, "failed to read workflow %s", workflow.Id)
				}
			}
			referencedInboxes = append(referencedInboxes, params.InboxId)

			// deleted tags are not exported: the action is kept without them
			tagCount := len(params.TagsToAdd)
			params.TagsToAdd = slices.DeleteFunc(params.TagsToAdd, func(id uuid.UUID) bool {
				return !exportedTagIds[id.String()]
			})
			if len(params.TagsToAdd) < tagCount {
				if workflow.Actions[i].Params, err = json.Marshal(params); err != nil {
					return dto.OrgImport{}, err
				}
			}
		}

		filteredWorkflows = append(filteredWorkflows, workflow)
	}

	// Sort workflows rules by priority to keep the same order as in the original workflow
	// It is not necessary to sort by scenario ID but it makes the exported file easier to read and debug since workflows will be grouped by scenario then priority
	slices.SortFunc(filteredWorkflows, func(a, b models.Workflow) int {
		if cmp := bytes.Compare(a.ScenarioId[:], b.ScenarioId[:]); cmp != 0 {
			return cmp
		}
		return a.Priority - b.Priority
	})

	continuousScreeningConfigs, err := uc.exportContinuousScreeningConfigs(ctx, orgId)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch continuous screening configs")
	}
	for _, config := range continuousScreeningConfigs {
		referencedInboxes = append(referencedInboxes, config.InboxId)
	}

	scoringConfig, err := uc.exportScoring(ctx, exec, orgId, referencedLists)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch user scoring configuration")
	}

	aiSettings, err := uc.aiSettingRepository.GetAiSetting(ctx, exec, orgId)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch AI settings")
	}
	var aiSettingsDto *dto.AiSettingDto
	if aiSettings != nil {
		aiSettingsDto = utils.Ptr(dto.AdaptAiSettingDto(*aiSettings))
	}

	inboxes, err := uc.exportInboxes(ctx, exec, orgId, referencedInboxes)
	if err != nil {
		return dto.OrgImport{}, errors.Wrap(err, "failed to fetch inboxes")
	}

	// Last: the lists to export depend on everything which may read one
	importCustomLists, err := uc.exportCustomLists(ctx, exec, orgId, referencedLists)
	if err != nil {
		return dto.OrgImport{}, err
	}

	return dto.OrgImport{
		Metadata: dto.OrgImportMetadata{
			AppVersion: uc.apiVersion,
		},
		Org:         dto.AdaptImportOrgDto(org),
		DataModel:   dto.AdaptImportDataModelDto(dataModel, links, pivotMetadatas, dataModelOptions),
		Tags:        pure_utils.Map(allTags, dto.AdaptImportTagDto),
		CustomLists: importCustomLists,
		Scenarios:   importScenarios,
		Inboxes:     pure_utils.Map(inboxes, dto.AdaptInboxDto),
		Workflows:   pure_utils.Map(filteredWorkflows, dto.AdaptImportWorkflowDto),

		ContinuousScreeningConfigs: pure_utils.Map(continuousScreeningConfigs,
			dto.AdaptImportContinuousScreeningConfigDto),
		Scoring:    scoringConfig,
		AiSettings: aiSettingsDto,
	}, nil
}

// exportContinuousScreeningConfigs returns the enabled configs, none if the feature is not allowed.
func (uc *OrgExportUsecase) exportContinuousScreeningConfigs(
	ctx context.Context,
	orgId uuid.UUID,
) ([]models.ContinuousScreeningConfig, error) {
	// checked here: the usecase answers ForbiddenError for a missing permission too
	features, err := uc.featureAccessReader.GetOrganizationFeatureAccess(ctx, orgId, nil)
	if err != nil {
		return nil, err
	}
	if !features.ContinuousScreening.IsAllowed() {
		return nil, nil
	}

	return uc.continuousScreeningUsecase.GetContinuousScreeningConfigsByOrgId(ctx, orgId)
}

// exportScoring returns the settings and, per record type, the committed ruleset if there is one,
// else the draft. It returns nil for an organization without user scoring.
func (uc *OrgExportUsecase) exportScoring(
	ctx context.Context,
	exec repositories.Executor,
	orgId uuid.UUID,
	referencedLists customListReferences,
) (*dto.ImportScoring, error) {
	settings, err := uc.scoringRepository.GetScoringSettings(ctx, exec, orgId)
	if err != nil {
		return nil, err
	}
	// one ruleset per record type, whatever its status
	recordTypes, err := uc.scoringRepository.ListScoringRulesets(ctx, exec, orgId)
	if err != nil {
		return nil, err
	}
	if settings == nil && len(recordTypes) == 0 {
		return nil, nil
	}

	out := &dto.ImportScoring{Rulesets: make([]dto.ImportScoringRuleset, 0, len(recordTypes))}
	if settings != nil {
		out.Settings = &dto.ImportScoringSettings{MaxRiskLevel: settings.MaxRiskLevel}
	}

	for _, latest := range recordTypes {
		ruleset, err := uc.scoringRepository.GetScoringRuleset(ctx, exec, orgId,
			latest.RecordType, models.ScoreRulesetCommitted, 0)
		if errors.Is(err, models.NotFoundError) {
			ruleset, err = uc.scoringRepository.GetScoringRuleset(ctx, exec, orgId,
				latest.RecordType, models.ScoreRulesetDraft, 0)
		}
		if err != nil {
			return nil, err
		}

		for _, rule := range ruleset.Rules {
			referencedLists.add(&rule.Ast)
		}
		rulesetDto, err := dto.AdaptImportScoringRulesetDto(ruleset)
		if err != nil {
			return nil, err
		}
		out.Rulesets = append(out.Rulesets, rulesetDto)
	}

	return out, nil
}

// latestIteration returns the iteration to export: the live one, else the most recent draft, else the
// highest version. A scenario without any iteration yields an empty draft.
func (uc *OrgExportUsecase) latestIteration(
	ctx context.Context,
	exec repositories.Executor,
	orgId uuid.UUID,
	scenario models.Scenario,
) (models.ScenarioIteration, bool, error) {
	if scenario.LiveVersionID != nil {
		iteration, err := uc.iterationRepository.GetScenarioIteration(ctx, exec, *scenario.LiveVersionID)
		return iteration, false, err
	}

	scenarioId, err := uuid.Parse(scenario.Id)
	if err != nil {
		return models.ScenarioIteration{}, false, err
	}
	// sorted from the most recent to the oldest
	iterations, err := uc.iterationRepository.ListScenarioIterations(ctx, exec, orgId,
		models.GetScenarioIterationFilters{ScenarioId: scenarioId})
	if err != nil {
		return models.ScenarioIteration{}, false, err
	}

	var latest models.ScenarioIteration
	for _, iteration := range iterations {
		// archived when a field or a link it reads was deleted
		if iteration.Archived {
			continue
		}
		if iteration.Version == nil {
			return iteration, true, nil
		}
		if latest.Version == nil || *iteration.Version > *latest.Version {
			latest = iteration
		}
	}

	return latest, true, nil
}

// exportInboxes returns the active inboxes, plus the inactive ones which the exported configuration
// still references, directly or as an escalation inbox.
func (uc *OrgExportUsecase) exportInboxes(
	ctx context.Context,
	exec repositories.Executor,
	orgId uuid.UUID,
	referenced []uuid.UUID,
) ([]models.Inbox, error) {
	inboxes, err := uc.inboxRepository.ListInboxes(ctx, exec, orgId, nil, false)
	if err != nil {
		return nil, err
	}

	seen := make(map[uuid.UUID]bool, len(inboxes))
	for _, inbox := range inboxes {
		seen[inbox.Id] = true
		if inbox.EscalationInboxId != nil {
			referenced = append(referenced, *inbox.EscalationInboxId)
		}
	}

	for i := 0; i < len(referenced); i++ {
		id := referenced[i]
		if id == uuid.Nil || seen[id] {
			continue
		}
		seen[id] = true

		inbox, err := uc.inboxRepository.GetInboxById(ctx, exec, id)
		if errors.Is(err, models.NotFoundError) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if inbox.OrganizationId != orgId {
			continue
		}
		inboxes = append(inboxes, inbox)
		if inbox.EscalationInboxId != nil {
			referenced = append(referenced, *inbox.EscalationInboxId)
		}
	}

	for i := range inboxes {
		inboxes[i].InboxUsers = nil // Don't need to export users
	}

	return inboxes, nil
}

// exportCustomLists returns the active lists, plus the deleted ones which the exported configuration
// still reads: rules keep evaluating against a deleted list.
func (uc *OrgExportUsecase) exportCustomLists(
	ctx context.Context,
	exec repositories.Executor,
	orgId uuid.UUID,
	referenced customListReferences,
) ([]dto.ImportCustomList, error) {
	lists, err := uc.customListRepository.AllCustomLists(ctx, exec, orgId)
	if err != nil {
		return nil, errors.Wrap(err, "failed to fetch custom lists")
	}

	active := make(map[string]bool, len(lists))
	for _, list := range lists {
		active[list.Id] = true
	}
	for _, id := range slices.Sorted(maps.Keys(referenced)) {
		// an AST may hold anything here, which the database would refuse to compare to an ID
		if parsed, err := uuid.Parse(id); err != nil || active[parsed.String()] {
			continue
		}
		list, err := uc.customListRepository.GetCustomListById(ctx, exec, id, true)
		if errors.Is(err, models.NotFoundError) {
			continue
		}
		if err != nil {
			return nil, errors.Wrapf(err, "failed to fetch custom list %s", id)
		}
		// an AST may name any ID, including the one of a list of another organization
		if list.OrganizationId != orgId {
			continue
		}
		lists = append(lists, list)
	}

	importCustomLists := make([]dto.ImportCustomList, 0, len(lists))
	for _, list := range lists {
		values, err := uc.customListRepository.GetCustomListValues(ctx, exec,
			models.GetCustomListValuesInput{Id: list.Id})
		if err != nil {
			return nil, errors.Wrapf(err, "failed to fetch custom list values for %s", list.Id)
		}
		importCustomLists = append(importCustomLists, dto.AdaptImportCustomListDto(list, values))
	}

	return importCustomLists, nil
}

// customListReferences collects the IDs of the custom lists read by the exported configuration.
type customListReferences map[string]bool

func (refs customListReferences) add(nodes ...*ast.Node) {
	for _, node := range nodes {
		if node == nil {
			continue
		}
		if node.Function == ast.FUNC_CUSTOM_LIST_ACCESS {
			if id, ok := node.NamedChildren["customListId"].Constant.(string); ok && id != "" {
				refs[canonicalId(id)] = true
			}
		}
		for _, child := range node.Children {
			refs.add(&child)
		}
		for _, child := range node.NamedChildren {
			refs.add(&child)
		}
	}
}

func (refs customListReferences) addNodeDto(node dto.NodeDto) error {
	astNode, err := dto.AdaptASTNode(node)
	if err != nil {
		return err
	}
	refs.add(&astNode)
	return nil
}

func (refs customListReferences) addIteration(iteration models.ScenarioIteration) {
	refs.add(iteration.TriggerConditionAstExpression)
	for _, rule := range iteration.Rules {
		refs.add(rule.FormulaAstExpression)
	}
	for _, scc := range iteration.ScreeningConfigs {
		refs.add(scc.TriggerRule, scc.CounterpartyIdExpression)
		for _, query := range scc.Query {
			refs.add(&query)
		}
		if scc.Preprocessing.IgnoreListId != "" {
			refs[canonicalId(scc.Preprocessing.IgnoreListId)] = true
		}
	}
}

func (refs customListReferences) addWorkflowConditions(conditions []models.WorkflowCondition) error {
	for _, condition := range conditions {
		if condition.Function != models.WorkflowPayloadEvaluates {
			continue
		}
		var params dto.WorkflowConditionEvaluatesParams
		if err := json.Unmarshal(condition.Params, &params); err != nil {
			return err
		}
		if err := refs.addNodeDto(params.Expression); err != nil {
			return err
		}
	}
	return nil
}

// filterWorkflowConditions cleans rule_hit conditions by removing rule stable IDs that are
// not present in the exported scenarios. Returns the cleaned conditions and whether the
// workflow should be included in the export.
func filterWorkflowConditions(
	ctx context.Context,
	workflow models.Workflow,
	exportedRuleStableIds map[string]struct{},
) ([]models.WorkflowCondition, bool) {
	logger := utils.LoggerFromContext(ctx)
	cleaned := make([]models.WorkflowCondition, 0, len(workflow.Conditions))

	for _, cond := range workflow.Conditions {
		if cond.Function != models.WorkflowConditionRuleHit {
			cleaned = append(cleaned, cond)
			continue
		}

		var p dto.WorkflowConditionRuleHitParams
		if err := json.Unmarshal(cond.Params, &p); err != nil {
			logger.InfoContext(ctx, "skipping workflow export: could not parse rule_hit condition params",
				"workflow_id", workflow.Id, "condition_id", cond.Id)
			return nil, false
		}

		validIds := make([]uuid.UUID, 0, len(p.RuleId))
		for _, ruleId := range p.RuleId {
			if _, ok := exportedRuleStableIds[ruleId.String()]; ok {
				validIds = append(validIds, ruleId)
			}
		}

		if len(validIds) == 0 {
			logger.InfoContext(ctx, "skipping workflow export: rule_hit condition references only rules not present in the exported iteration",
				"workflow_id", workflow.Id, "condition_id", cond.Id)
			return nil, false
		}

		if len(validIds) < len(p.RuleId) {
			logger.InfoContext(ctx, "removed some rule_id references from rule_hit condition during export: rules not present in the exported iteration",
				"workflow_id", workflow.Id, "condition_id", cond.Id,
				"original_count", len(p.RuleId), "valid_count", len(validIds))
			updatedParams, err := json.Marshal(dto.WorkflowConditionRuleHitParams{RuleId: validIds})
			if err != nil {
				logger.InfoContext(ctx, "skipping workflow export: could not re-marshal rule_hit condition params",
					"workflow_id", workflow.Id, "condition_id", cond.Id)
				return nil, false
			}
			cond.Params = updatedParams
		}

		cleaned = append(cleaned, cond)
	}

	return cleaned, true
}
