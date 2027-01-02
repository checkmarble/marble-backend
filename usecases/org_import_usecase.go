package usecases

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/checkmarble/marble-backend/dto"
	scoringdto "github.com/checkmarble/marble-backend/dto/scoring"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/idp"
	"github.com/checkmarble/marble-backend/usecases/continuous_screening"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/indexes"
	"github.com/checkmarble/marble-backend/usecases/scoring"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type OrgImportUsecase struct {
	transactionWrapper UsecaseTransactionWrapper
	transactionFactory executor_factory.TransactionFactory
	security           security.EnforceSecurityOrgImportImpl

	orgRepository        repositories.OrganizationRepository
	userRepository       repositories.UserRepository
	grantRepository      repositories.GrantRepository
	firebaseAdminer      idp.Adminer
	dataModelRepository  repositories.DataModelRepository
	dataModelUsecase     usecase
	tagRepository        TagUseCaseRepository
	customListRepository repositories.CustomListRepository
	scenarioRepository   repositories.ScenarioUsecaseRepository
	iterationRepository  IterationUsecaseRepository
	screeningRepository  ScreeningConfigRepository
	indexEditor          indexes.ClientDbIndexEditor
	publicationUsecase   *ScenarioPublicationUsecase
	inboxRepository      InboxRepository
	workflowRepository   workflowRepository

	ingestionUsecase IngestionUseCase
	decisionUsecase  DecisionUsecase

	continuousScreeningUsecase *continuous_screening.ContinuousScreeningUsecase
	scoringSettingsUsecase     scoring.ScoringSettingsUsecase
	scoringRulesetsUsecase     scoring.ScoringRulesetsUsecase
	aiSettingRepository        orgAiSettingRepository
}

func NewOrgImportUsecase(
	wrapper UsecaseTransactionWrapper,
	transactionFactory executor_factory.TransactionFactory,
	security security.EnforceSecurityOrgImportImpl,
	organizationRepository repositories.OrganizationRepository,
	userRepository repositories.UserRepository,
	grantRepository repositories.GrantRepository,
	firebaseAdminer idp.Adminer,
	dataModelRepository repositories.DataModelRepository,
	dataModelUsecase usecase,
	tagRepository TagUseCaseRepository,
	customListRepository repositories.CustomListRepository,
	scenarioRepository repositories.ScenarioUsecaseRepository,
	iterationRepository IterationUsecaseRepository,
	screeningRepository ScreeningConfigRepository,
	indexEditor indexes.ClientDbIndexEditor,
	publicationUsecase *ScenarioPublicationUsecase,
	inboxRepository InboxRepository,
	workflowRepository workflowRepository,
	ingestionUsecase IngestionUseCase,
	decisionUsecase DecisionUsecase,
	continuousScreeningUsecase *continuous_screening.ContinuousScreeningUsecase,
	scoringSettingsUsecase scoring.ScoringSettingsUsecase,
	scoringRulesetsUsecase scoring.ScoringRulesetsUsecase,
	aiSettingRepository orgAiSettingRepository,
) OrgImportUsecase {
	return OrgImportUsecase{
		transactionWrapper:   wrapper,
		transactionFactory:   transactionFactory,
		security:             security,
		orgRepository:        organizationRepository,
		userRepository:       userRepository,
		grantRepository:      grantRepository,
		firebaseAdminer:      firebaseAdminer,
		dataModelRepository:  dataModelRepository,
		dataModelUsecase:     dataModelUsecase,
		tagRepository:        tagRepository,
		customListRepository: customListRepository,
		scenarioRepository:   scenarioRepository,
		iterationRepository:  iterationRepository,
		screeningRepository:  screeningRepository,
		indexEditor:          indexEditor,
		publicationUsecase:   publicationUsecase,
		inboxRepository:      inboxRepository,
		workflowRepository:   workflowRepository,
		ingestionUsecase:     ingestionUsecase,
		decisionUsecase:      decisionUsecase,

		continuousScreeningUsecase: continuousScreeningUsecase,
		scoringSettingsUsecase:     scoringSettingsUsecase,
		scoringRulesetsUsecase:     scoringRulesetsUsecase,
		aiSettingRepository:        aiSettingRepository,
	}
}

//go:embed archetypes/*.json
var ARCHETYPES embed.FS

func (uc *OrgImportUsecase) ListArchetypes(ctx context.Context) ([]models.ArchetypeInfo, error) {
	if err := uc.security.ListOrgArchetypes(); err != nil {
		return nil, err
	}

	entries, err := ARCHETYPES.ReadDir("archetypes")
	if err != nil {
		return nil, err
	}

	archetypes := make([]models.ArchetypeInfo, len(entries))
	for i, entry := range entries {
		filename := entry.Name()

		d, err := ARCHETYPES.ReadFile(fmt.Sprintf("archetypes/%s", filename))
		if err != nil {
			return nil, err
		}

		var spec dto.OrgImport
		if err := json.Unmarshal(d, &spec); err != nil {
			return nil, err
		}

		archetypes[i] = models.ArchetypeInfo{
			Name:        filename[:len(filename)-len(".json")],
			Label:       spec.Metadata.Label,
			Description: spec.Metadata.Description,
			AppVersion:  spec.Metadata.AppVersion,
		}
	}

	return archetypes, nil
}

// existingOrgId can be uuid.Nil when called by a marble admin to create a new organization.
// When existingOrgId is set, an org admin is importing data into their existing organization.
func (uc *OrgImportUsecase) ImportFromArchetype(
	ctx context.Context,
	existingOrgId uuid.UUID,
	apply dto.ArchetypeApplyDto,
	seed bool,
) (models.OrgImportResult, error) {
	d, err := ARCHETYPES.ReadFile(fmt.Sprintf("archetypes/%s.json", apply.Name))
	if err != nil {
		return models.OrgImportResult{}, err
	}

	var pattern dto.OrgImport
	if err := json.Unmarshal(d, &pattern); err != nil {
		return models.OrgImportResult{}, err
	}

	if existingOrgId == uuid.Nil {
		if apply.OrgName == "" || len(apply.Admins) == 0 {
			return models.OrgImportResult{}, errors.Wrap(models.BadParameterError,
				"org name and admins are required to create a new organization from archetype")
		}
		pattern.Org.Name = apply.OrgName
		pattern.Admins = apply.Admins
	}

	return uc.Import(ctx, existingOrgId, pattern, seed)
}

// Deal with both case where we want to create a new organization with data and case where we want to import data into an existing organization.
// The first case requires to be Marble Admin
func (uc *OrgImportUsecase) Import(ctx context.Context, existingOrgId uuid.UUID, spec dto.OrgImport, seed bool) (models.OrgImportResult, error) {
	return executor_factory.TransactionReturnValue(ctx, uc.transactionFactory, func(
		tx repositories.Transaction,
	) (models.OrgImportResult, error) {
		var orgId uuid.UUID
		var err error
		// not a field of the usecase, which is replaced once the organization is known
		warnings := &orgImportWarnings{}

		if existingOrgId != uuid.Nil {
			if err := uc.security.ImportIntoOrg(existingOrgId); err != nil {
				return models.OrgImportResult{}, err
			}
			orgId, err = uc.importIntoExistingOrganization(ctx, tx, existingOrgId, spec, warnings)
		} else {
			if err := uc.security.ImportOrg(); err != nil {
				return models.OrgImportResult{}, err
			}
			orgId, err = uc.createOrganization(ctx, tx, spec, warnings)
		}
		if err != nil {
			return models.OrgImportResult{}, err
		}
		result := models.OrgImportResult{OrgId: orgId, Warnings: warnings.list}

		if seed {
			if err := uc.Seed(ctx, spec, orgId); err != nil {
				return result, nil
			}
		}

		return result, nil
	})
}

type orgImportWarnings struct {
	list []models.OrgImportWarning
}

func (w *orgImportWarnings) add(ctx context.Context, code, format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	utils.LoggerFromContext(ctx).WarnContext(ctx, "organization import: "+message, "code", code)
	w.list = append(w.list, models.OrgImportWarning{Code: code, Message: message})
}

func (uc *OrgImportUsecase) importIntoExistingOrganization(ctx context.Context,
	tx repositories.Transaction, existingOrgId uuid.UUID, spec dto.OrgImport, warnings *orgImportWarnings,
) (uuid.UUID, error) {
	emptyOrg, err := uc.isOrganizationEmpty(ctx, tx, existingOrgId)
	if err != nil {
		return uuid.Nil, err
	}
	if !emptyOrg {
		return uuid.Nil, errors.Wrap(models.ConflictError, "organization is not empty")
	}

	org, err := uc.orgRepository.GetOrganizationById(ctx, tx, existingOrgId)
	if err != nil {
		return uuid.Nil, err
	}
	if err := checkScreeningProvider(org, spec.Scenarios); err != nil {
		return uuid.Nil, err
	}

	if uc.security.UserId() == nil {
		return uuid.Nil, errors.Wrap(models.ForbiddenError,
			"user id is required to import into an existing organization")
	}
	user, err := uc.userRepository.UserById(ctx, tx, *uc.security.UserId())
	if err != nil {
		return uuid.Nil, err
	}

	// Need this to stay in the same transaction when calling method which create it own executor
	// Without this, some fetch will not see the changes made by previous method in the same transaction
	// e.g. Creating datamodel -> Creating Navigation options
	*uc = uc.transactionWrapper(tx, org, user).NewOrgImportUsecase()

	if err := uc.createOrganizationResources(ctx, tx, existingOrgId, spec, warnings); err != nil {
		return uuid.Nil, err
	}

	return existingOrgId, nil
}

// checkScreeningProvider rejects scenarios screening with another provider than the one of the
// organization: their publication fails, and drafts are hidden from the scenario list. The settings of
// the file are only applied to new organizations.
func checkScreeningProvider(org models.Organization, scenarios []dto.ImportScenario) error {
	provider := org.GetScreeningProviderFor(models.ScreeningFeatureTransactionMonitoring)

	for _, scenario := range scenarios {
		for _, config := range scenario.Iteration.ScreeningConfigs {
			// a config without provider is stored with the default one
			if used := cmp.Or(config.Provider, models.DefaultScreeningProvider); used != provider {
				return errors.Wrapf(models.BadParameterError,
					"a screening of scenario %q uses provider %s but the organization uses %s: "+
						"set the transaction_monitoring screening provider of the organization to %s before importing",
					scenario.Scenario.Name, used, provider, used)
			}
		}
	}

	return nil
}

// We consider an empty organization as an org without any table in the data model.
// We can not create scenario, rules without tables
func (uc *OrgImportUsecase) isOrganizationEmpty(ctx context.Context, tx repositories.Transaction, orgId uuid.UUID) (bool, error) {
	dataModel, err := uc.dataModelRepository.GetDataModel(ctx, tx, orgId, false, false)
	if err != nil {
		return false, err
	}

	return len(dataModel.Tables) == 0, nil
}

func (uc *OrgImportUsecase) createOrganizationResources(ctx context.Context,
	tx repositories.Transaction, orgId uuid.UUID, spec dto.OrgImport, warnings *orgImportWarnings,
) error {
	ids := make(map[string]string)

	if err := uc.createDataModel(ctx, tx, orgId, ids, spec.DataModel, warnings); err != nil {
		return err
	}
	if err := uc.createTags(ctx, tx, orgId, ids, spec.Tags); err != nil {
		return err
	}
	if err := uc.createCustomLists(ctx, tx, orgId, ids, spec.CustomLists); err != nil {
		return err
	}
	if err := uc.createScenarios(ctx, tx, orgId, ids, spec.Scenarios, warnings); err != nil {
		return err
	}
	if err := uc.createInboxes(ctx, tx, orgId, ids, spec.Inboxes, warnings); err != nil {
		return err
	}
	if err := uc.createWorkflows(ctx, tx, ids, spec.Workflows); err != nil {
		return err
	}
	if err := uc.createContinuousScreeningConfigs(ctx, tx, orgId, ids,
		spec.ContinuousScreeningConfigs, warnings); err != nil {
		return err
	}
	if err := uc.createScoring(ctx, tx, orgId, ids, spec.Scoring, warnings); err != nil {
		return err
	}
	if err := uc.createAiSettings(ctx, tx, orgId, spec.AiSettings, warnings); err != nil {
		return err
	}
	// Last: the steps above may require active inboxes
	if err := uc.deactivateInboxes(ctx, tx, ids, spec.Inboxes); err != nil {
		return err
	}

	return nil
}

// Create from scratch the organization and all resources defined in the spec.
// This function is used to created a new organization and not for an existing one
func (uc *OrgImportUsecase) createOrganization(ctx context.Context, tx repositories.Transaction,
	spec dto.OrgImport, warnings *orgImportWarnings,
) (uuid.UUID, error) {
	if len(spec.Admins) == 0 {
		return uuid.Nil, errors.Wrap(models.BadParameterError,
			"at least one admin is required to create a new organization")
	}

	orgId := pure_utils.NewId()

	if err := uc.orgRepository.CreateOrganization(ctx, tx, orgId, models.CreateOrganizationInput{
		Name: spec.Org.Name,
	}); err != nil {
		if repositories.IsUniqueViolationError(err) {
			return uuid.Nil, errors.Wrap(
				models.ConflictError,
				"organization with the same name already exists",
			)
		}
		return uuid.Nil, err
	}

	org, err := uc.orgRepository.GetOrganizationById(ctx, tx, orgId)
	if err != nil {
		return uuid.Nil, err
	}

	admins, err := uc.createAdmins(ctx, tx, orgId, spec.Admins)
	if err != nil {
		return uuid.Nil, err
	}
	for _, adminID := range admins {
		if err := uc.grantRepository.EnsureTenantAdminForOrganization(ctx, tx, adminID, orgId); err != nil {
			return uuid.Nil, errors.Wrap(err, "could not create tenant admin grant")
		}
	}
	admin, err := uc.userRepository.UserById(ctx, tx, admins[0])
	if err != nil {
		return uuid.Nil, err
	}

	*uc = uc.transactionWrapper(tx, org, admin).NewOrgImportUsecase()

	if err := checkSessionDuration("session max age", spec.Org.SessionMaxAgeSeconds,
		models.MinSessionMaxAgeSeconds); err != nil {
		return uuid.Nil, err
	}
	if err := checkSessionDuration("session idle timeout", spec.Org.SessionIdleTimeoutSeconds,
		models.MinSessionIdleTimeoutSeconds); err != nil {
		return uuid.Nil, err
	}

	orgSettings, err := dto.AdaptUpdateOrganizationInput(spec.Org.UpdateOrganizationBodyDto)
	if err != nil {
		return uuid.Nil, err
	}
	if err := uc.orgRepository.UpdateOrganization(ctx, tx, orgId, orgSettings); err != nil {
		return uuid.Nil, err
	}

	if err := uc.createOrganizationResources(ctx, tx, orgId, spec, warnings); err != nil {
		return uuid.Nil, err
	}

	return orgId, nil
}

func (uc *OrgImportUsecase) createAdmins(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, admins []dto.CreateUser,
) ([]string, error) {
	users := make([]string, len(admins))

	for idx, admin := range admins {
		userId, err := uc.userRepository.CreateUser(ctx, tx, models.CreateUser{
			OrganizationId: orgId,
			Email:          admin.Email,
			FirstName:      admin.FirstName,
			LastName:       admin.LastName,
			RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
		})
		if err != nil {
			return nil, err
		}

		if uc.firebaseAdminer != nil {
			if err := uc.firebaseAdminer.CreateUser(ctx, admin.Email,
				fmt.Sprintf("%s %s", admin.FirstName, admin.LastName)); err != nil {
				return nil, err
			}
		}

		users[idx] = userId
	}

	return users, nil
}

func (uc *OrgImportUsecase) createDataModel(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, ids map[string]string, dataModel dto.ImportDataModel, warnings *orgImportWarnings,
) error {
	logger := utils.LoggerFromContext(ctx)

	if err := checkDataModelReferences(dataModel); err != nil {
		return err
	}

	// Step A: Prepare link classification
	fieldIdToName := buildFieldIdToNameMap(dataModel.Tables)
	includedLinks, separateLinks := classifyLinks(dataModel.Links, fieldIdToName)
	linkTypes := resolveLinkTypes(dataModel.Links, dataModel.Pivots)
	// Links closing a cycle (self links included) cannot be created together with their table.
	tableLinks, deferredLinks := breakLinkCycles(dataModel.Tables, includedLinks, linkTypes)
	tableLinksByChild := groupLinksByChildTable(tableLinks)

	// Step B: Topologically sort tables based on link dependencies
	// Only use tableLinks (object_id links created with their table in Step C).
	// deferredLinks and separateLinks are created in Step E after all tables exist,
	// so they must not participate in the sort.
	sortedTables, err := topSortTables(dataModel.Tables, tableLinks)
	if err != nil {
		return errors.Wrap(err, "failed to sort tables by dependency order")
	}

	// Step C: Create each table via CreateDataModelTable (with fields + object_id links)
	for _, table := range sortedTables {
		fields := buildCreateFieldInputs(table)
		links := buildCreateTableLinkInputs(tableLinksByChild[table.ID], fieldIdToName, linkTypes, ids)

		semanticType := table.SemanticType
		if semanticType == "" || semanticType == models.SemanticTypeUnset {
			semanticType = models.SemanticTypeOther
		}

		var ftmEntity *models.FollowTheMoneyEntity
		if table.FTMEntity != nil {
			e := models.FollowTheMoneyEntityFrom(*table.FTMEntity)
			if e != models.FollowTheMoneyEntityUnknown {
				ftmEntity = &e
			}
		}

		if err := dto.ValidateTableLifecycle(table.Lifecycle); err != nil {
			return errors.Wrapf(err, "invalid lifecycle of table %s", table.Name)
		}

		tableId, err := uc.dataModelUsecase.CreateDataModelTable(ctx, orgId, models.CreateTableInput{
			Name:                 table.Name,
			Description:          table.Description,
			Alias:                table.Alias,
			SemanticType:         semanticType,
			FTMEntity:            ftmEntity,
			Metadata:             table.Metadata,
			PrimaryOrderingField: table.PrimaryOrderingField,
			Fields:               fields,
			Links:                links,
			Lifecycle:            table.Lifecycle,
		})
		if err != nil {
			return errors.Wrapf(err, "failed to create table %s", table.Name)
		}
		ids[table.ID] = tableId

		// CreateDataModelTable stores the lifecycle but does not request its indexes, without which
		// the data purge of the whole organization is cancelled.
		if table.Lifecycle.Enabled {
			if err := uc.dataModelUsecase.taskQueueRepository.EnqueueLifecycleIndexProvisionTask(
				ctx, tx, orgId, tableId,
			); err != nil {
				return errors.Wrapf(err, "failed to request the lifecycle indexes of table %s", table.Name)
			}
		}

		if err := uc.createUniqueIndexes(ctx, orgId, table); err != nil {
			return errors.Wrapf(err, "failed to create unique indexes of table %s", table.Name)
		}
	}

	// Step D: Populate field and link IDs in the ids map
	createdDataModel, err := uc.dataModelRepository.GetDataModel(ctx, tx, orgId, false, false)
	if err != nil {
		return errors.Wrap(err, "failed to fetch data model after table creation")
	}
	for _, importTable := range dataModel.Tables {
		createdTable, ok := createdDataModel.Tables[importTable.Name]
		if !ok {
			continue
		}
		for fieldName, importField := range importTable.Fields {
			if createdField, ok := createdTable.Fields[fieldName]; ok {
				ids[importField.ID] = createdField.ID
			}
		}
	}

	createdLinks, err := uc.dataModelRepository.GetLinks(ctx, tx, orgId)
	if err != nil {
		return errors.Wrap(err, "failed to fetch links after table creation")
	}
	// Link names are not unique: a link is identified by the fields it joins.
	createdLinkIds := make(map[[2]string]string, len(createdLinks))
	for _, link := range createdLinks {
		createdLinkIds[[2]string{link.ChildFieldId, link.ParentFieldId}] = link.Id
	}
	for _, importLink := range tableLinks {
		key := [2]string{ids[importLink.ChildFieldId], ids[importLink.ParentFieldId]}
		if createdLinkId, ok := createdLinkIds[key]; ok {
			ids[importLink.Id] = createdLinkId
		}
	}

	// Step E: Create the links left out of the sort, through the same path as the links of
	// Step C so that they get their pivot and their navigation index.
	navIndexes := make([]models.ConcreteIndex, 0, len(deferredLinks))
	for _, link := range deferredLinks {
		linkId, navIndex, err := uc.dataModelUsecase.createDataModelLinkWithExec(ctx, tx,
			models.DataModelLinkCreateInput{
				OrganizationID: orgId,
				Name:           link.Name,
				LinkType:       linkTypes[link.Id],
				ParentTableID:  ids[link.ParentTableId],
				ParentFieldID:  ids[link.ParentFieldId],
				ChildTableID:   ids[link.ChildTableId],
				ChildFieldID:   ids[link.ChildFieldId],
			})
		if err != nil {
			return errors.Wrapf(err, "failed to create link %s", link.Name)
		}
		ids[link.Id] = linkId
		if navIndex != nil {
			navIndexes = append(navIndexes, *navIndex)
		}
	}
	if len(navIndexes) > 0 {
		if err := uc.dataModelUsecase.taskQueueRepository.EnqueueCreateIndexTask(
			ctx, tx, orgId, navIndexes,
		); err != nil {
			return err
		}
	}

	// Create non-object_id links (repository level, preserving original parent field)
	for _, link := range separateLinks {
		linkId := pure_utils.NewId()
		ids[link.Id] = linkId.String()

		logger.DebugContext(ctx, "creating link with non-object_id parent field via repository",
			"link_name", link.Name, "parent_field_name", link.ParentFieldName)

		err := uc.dataModelRepository.CreateDataModelLink(ctx, tx, linkId.String(), models.DataModelLinkCreateInput{
			OrganizationID: orgId,
			Name:           link.Name,
			ParentTableID:  ids[link.ParentTableId],
			ParentFieldID:  ids[link.ParentFieldId],
			ChildTableID:   ids[link.ChildTableId],
			ChildFieldID:   ids[link.ChildFieldId],
		})
		if err != nil {
			return errors.Wrapf(err, "failed to create link %s", link.Name)
		}
	}

	// Step F: Reconcile pivots with the import spec.
	// A table may have several pivots (polymorphic belongs_to: at most one applies per row).
	// CreateDataModelTable / link creation may have auto-created pivots (a default object_id
	// field pivot, or a belongs_to path pivot per link). For every table the spec mentions,
	// the auto-created set is reconciled to exactly the spec set: matching pivots are kept
	// (recording the ID mapping), spec pivots not present are created, and auto-created
	// pivots absent from the spec are deleted (e.g. the default object_id pivot when the
	// spec defines belongs_to pivots instead). Tables the spec does not mention keep their
	// auto-created default, but not a path pivot over a link that is already belongs_to
	// thanks to a longer path. If the file does not declare that link belongs_to (archetypes,
	// older files), such a table gets the object_id pivot instead.
	// Hard delete is safe: import only runs on a new/empty org.
	existingPivots, err := uc.dataModelRepository.ListPivots(ctx, tx, orgId, nil, false, false)
	if err != nil {
		return errors.Wrap(err, "failed to list existing pivots")
	}
	existingPivotsByTable := make(map[string][]models.PivotMetadata, len(existingPivots))
	for _, p := range existingPivots {
		existingPivotsByTable[p.BaseTableId] = append(existingPivotsByTable[p.BaseTableId], p)
	}

	// Resolve the spec pivots into create inputs grouped by (resolved) base table id.
	type resolvedPivot struct {
		input  models.CreatePivotInput
		sig    string
		origId string
	}
	specPivotsByTable := make(map[string][]resolvedPivot, len(dataModel.Pivots))
	for _, pivot := range dataModel.Pivots {
		var fieldId *string
		if pivot.FieldId != nil {
			fieldId = utils.Ptr(ids[*pivot.FieldId])
		}
		pathLinkIds := pure_utils.Map(pivot.PathLinkIds, func(id string) string {
			return ids[id]
		})
		baseTableId := ids[pivot.BaseTableId]
		specPivotsByTable[baseTableId] = append(specPivotsByTable[baseTableId], resolvedPivot{
			input: models.CreatePivotInput{
				OrganizationId: orgId,
				BaseTableId:    baseTableId,
				FieldId:        fieldId,
				PathLinkIds:    pathLinkIds,
			},
			sig:    pivotSignature(baseTableId, fieldId, pathLinkIds),
			origId: pivot.Id.String(),
		})
	}

	linksInSpecPaths := make(map[string]bool)
	for _, specPivots := range specPivotsByTable {
		for _, sp := range specPivots {
			for _, linkId := range sp.input.PathLinkIds {
				linksInSpecPaths[linkId] = true
			}
		}
	}
	declaredBelongsTo := make(map[string]bool)
	for _, link := range dataModel.Links {
		if models.LinkType(link.LinkType) == models.LinkTypeBelongsTo {
			declaredBelongsTo[ids[link.Id]] = true
		}
	}
	createdTables := createdDataModel.AllTablesAsMap()
	for baseTableId, existing := range existingPivotsByTable {
		if _, ok := specPivotsByTable[baseTableId]; ok {
			continue
		}
		needsDefaultPivot := false
		for _, ex := range existing {
			// a path pivot which is the only reason for its link to be belongs_to is kept
			if len(ex.PathLinkIds) != 1 || !linksInSpecPaths[ex.PathLinkIds[0]] {
				continue
			}
			if err := uc.dataModelRepository.DeleteDataModelPivot(ctx, tx, ex.Id.String()); err != nil {
				return errors.Wrapf(err, "failed to delete auto-created pivot for table %s", baseTableId)
			}
			if !declaredBelongsTo[ex.PathLinkIds[0]] {
				needsDefaultPivot = true
			}
		}
		if needsDefaultPivot {
			objectId := createdTables[baseTableId].Fields["object_id"].ID
			if err := uc.dataModelUsecase.ensureTableHasPivot(ctx, tx, orgId, baseTableId,
				map[string]string{"object_id": objectId}); err != nil {
				return errors.Wrapf(err, "failed to create the default pivot of table %s", baseTableId)
			}
		}
	}

	for baseTableId, specPivots := range specPivotsByTable {
		specSigs := make(map[string]struct{}, len(specPivots))
		for _, sp := range specPivots {
			specSigs[sp.sig] = struct{}{}
		}

		existingBySig := make(map[string]models.PivotMetadata, len(existingPivotsByTable[baseTableId]))
		for _, ex := range existingPivotsByTable[baseTableId] {
			sig := pivotSignature(ex.BaseTableId, ex.FieldId, ex.PathLinkIds)
			existingBySig[sig] = ex
			// Delete auto-created pivots that the spec does not define for this table.
			if _, ok := specSigs[sig]; !ok {
				if err := uc.dataModelRepository.DeleteDataModelPivot(ctx, tx, ex.Id.String()); err != nil {
					return errors.Wrapf(err, "failed to delete auto-created pivot for table %s", baseTableId)
				}
			}
		}

		for _, sp := range specPivots {
			if existing, ok := existingBySig[sp.sig]; ok {
				// Auto-created pivot already matches the spec; keep it but record the
				// ID mapping so downstream references resolve correctly.
				ids[sp.origId] = existing.Id.String()
				continue
			}

			pivotId := pure_utils.NewId()
			ids[sp.origId] = pivotId.String()
			if err := uc.dataModelRepository.CreatePivot(ctx, tx, pivotId.String(), sp.input); err != nil {
				return errors.Wrapf(err, "failed to create pivot for table %s", baseTableId)
			}
		}
	}

	// Step G: Create the navigation options that are not already covered by an index
	// scheduled in step C (see navOptionsToCreate).
	for _, navOption := range navOptionsToCreate(dataModel.Tables, includedLinks, dataModel.NavigationOptions) {
		err := uc.dataModelUsecase.CreateNavigationOption(ctx, models.CreateNavigationOptionInput{
			Blocking:        true,
			SourceTableId:   ids[navOption.sourceTableId],
			SourceFieldId:   ids[navOption.option.SourceFieldId],
			TargetTableId:   ids[navOption.option.TargetTableId],
			FilterFieldId:   ids[navOption.option.FilterFieldId],
			OrderingFieldId: ids[navOption.option.OrderingFieldId],
		})
		if err != nil {
			// Navigation options are checked for duplication, we want to ignore that
			if !errors.Is(err, models.ConflictError) {
				return err
			}
		}
	}

	// Step H: Captions, set through the usecase so that their search index is requested. This
	// runs last because the usecase validates the semantic types, which needs all the links.
	for _, table := range sortedTables {
		if table.CaptionField == "" {
			continue
		}
		// Files written before captions were imported may name a field that cannot be one.
		if field, ok := table.Fields[table.CaptionField]; !ok || models.DataTypeFrom(field.DataType) != models.String {
			warnings.add(ctx, models.OrgImportWarningCaptionFieldIgnored,
				"caption field %q of table %q ignored: it is not a string field of the table",
				table.CaptionField, table.Name)
			continue
		}
		if err := uc.dataModelUsecase.UpdateDataModelTable(ctx, ids[table.ID], nil,
			pure_utils.Null[models.FollowTheMoneyEntity]{}, pure_utils.Null[string]{},
			pure_utils.Null[models.SemanticType]{}, pure_utils.NullFrom(table.CaptionField),
			pure_utils.Null[string]{}); err != nil {
			return errors.Wrapf(err, "failed to set the caption field of table %s", table.Name)
		}
	}

	// Step I: Display options of the tables
	newId := func(id string) string { return ids[id] }
	for tableId, options := range dataModel.Options {
		_, err := uc.dataModelRepository.UpsertDataModelOptions(ctx, tx, models.UpdateDataModelOptionsRequest{
			TableId:         ids[tableId],
			DisplayedFields: pure_utils.Map(options.DisplayedFields, newId),
			FieldOrder:      pure_utils.Map(options.FieldOrder, newId),
		})
		if err != nil {
			return errors.Wrap(err, "failed to create data model options")
		}
	}

	return nil
}

// createUniqueIndexes builds the unicity indexes of a table which has just been created:
// CreateDataModelTable only builds the one on object_id.
func (uc *OrgImportUsecase) createUniqueIndexes(ctx context.Context, orgId uuid.UUID, table dto.Table) error {
	for _, name := range slices.Sorted(maps.Keys(table.Fields)) {
		if name == "object_id" || !isUniqueField(table.Fields[name]) {
			continue
		}
		// the table is empty, so building the index now costs nothing
		if err := uc.indexEditor.CreateUniqueIndex(ctx, nil, orgId,
			getFieldUniqueIndex(table.Name, name)); err != nil {
			return err
		}
	}
	return nil
}

func isUniqueField(field dto.Field) bool {
	return models.UnicityConstraintFromString(field.UnicityConstraint) != models.NoUnicityConstraint
}

// checkDataModelReferences verifies that every ID referenced in the data model designates a
// table, field or link of the file itself: only those can be mapped to new IDs.
func checkDataModelReferences(dataModel dto.ImportDataModel) error {
	tables := make(map[string]bool, len(dataModel.Tables))
	fields := make(map[string]bool)
	for _, table := range dataModel.Tables {
		tables[table.ID] = true
		for _, field := range table.Fields {
			fields[field.ID] = true
		}
	}
	links := make(map[string]bool, len(dataModel.Links))
	for _, link := range dataModel.Links {
		links[link.Id] = true
	}

	var err error
	check := func(kind string, known map[string]bool, referenced ...string) {
		for _, id := range referenced {
			if err == nil && !known[id] {
				err = errors.Wrapf(models.BadParameterError, "unknown %s ID %q in data model", kind, id)
			}
		}
	}

	for _, link := range dataModel.Links {
		check("table", tables, link.ParentTableId, link.ChildTableId)
		check("field", fields, link.ParentFieldId, link.ChildFieldId)
	}
	for _, pivot := range dataModel.Pivots {
		check("table", tables, pivot.BaseTableId)
		check("link", links, pivot.PathLinkIds...)
		if pivot.FieldId != nil {
			check("field", fields, *pivot.FieldId)
		}
	}
	for sourceTableId, options := range dataModel.NavigationOptions {
		check("table", tables, sourceTableId)
		for _, option := range options {
			check("table", tables, option.TargetTableId)
			check("field", fields, option.SourceFieldId, option.FilterFieldId, option.OrderingFieldId)
		}
	}
	for tableId, options := range dataModel.Options {
		check("table", tables, tableId)
		check("field", fields, options.DisplayedFields...)
		check("field", fields, options.FieldOrder...)
	}

	return err
}

// buildFieldIdToNameMap creates a mapping from field IDs to field names across all import tables.
func buildFieldIdToNameMap(tables []dto.Table) map[string]string {
	m := make(map[string]string)
	for _, table := range tables {
		for name, field := range table.Fields {
			m[field.ID] = name
		}
	}
	return m
}

// classifyLinks splits links into two groups: those with object_id as parent field
// (which can be included in CreateDataModelTable) and those with other parent fields
// (which must be created separately via the repository).
func classifyLinks(links []dto.LinkToSingle, fieldIdToName map[string]string) (objectIdLinks, otherLinks []dto.LinkToSingle) {
	for _, link := range links {
		parentFieldName := fieldIdToName[link.ParentFieldId]
		if parentFieldName == "object_id" {
			objectIdLinks = append(objectIdLinks, link)
		} else {
			otherLinks = append(otherLinks, link)
		}
	}
	return
}

func groupLinksByChildTable(links []dto.LinkToSingle) map[string][]dto.LinkToSingle {
	m := make(map[string][]dto.LinkToSingle)
	for _, link := range links {
		m[link.ChildTableId] = append(m[link.ChildTableId], link)
	}
	return m
}

// resolveLinkTypes determines the LinkType of each link, which drives the pivot creation in
// CreateDataModelTable. A link is belongs_to when a pivot path goes through it, or when the
// file says so (link_type is absent from older files).
func resolveLinkTypes(links []dto.LinkToSingle, pivots []dto.PivotMetadata) map[string]models.LinkType {
	belongsToLinkIds := make(map[string]struct{})
	for _, pivot := range pivots {
		for _, linkId := range pivot.PathLinkIds {
			belongsToLinkIds[linkId] = struct{}{}
		}
	}

	result := make(map[string]models.LinkType, len(links))
	for _, link := range links {
		_, inPivotPath := belongsToLinkIds[link.Id]
		if inPivotPath || models.LinkType(link.LinkType) == models.LinkTypeBelongsTo {
			result[link.Id] = models.LinkTypeBelongsTo
		} else {
			result[link.Id] = models.LinkTypeRelated
		}
	}
	return result
}

// breakLinkCycles splits the links between those which can be created with their table and
// those which close a cycle, self links included, and have to be created once all tables
// exist. Links are accepted in order of importance, so that the deferred ones are the related
// links whenever possible.
func breakLinkCycles(
	tables []dto.Table,
	links []dto.LinkToSingle,
	linkTypes map[string]models.LinkType,
) (tableLinks, deferredLinks []dto.LinkToSingle) {
	tableById := make(map[string]dto.Table, len(tables))
	for _, table := range tables {
		tableById[table.ID] = table
	}
	rank := func(link dto.LinkToSingle) int {
		if linkTypes[link.Id] != models.LinkTypeBelongsTo {
			return 2
		}
		switch tableById[link.ChildTableId].SemanticType {
		// those tables cannot be created without their belongs_to link
		case models.SemanticTypeAccount, models.SemanticTypeTransaction, models.SemanticTypeEvent:
			return 0
		}
		return 1
	}

	// Cutting the direction which holds the fewest links defers fewer of them.
	sameDirection := make(map[[2]string]int, len(links))
	for _, link := range links {
		sameDirection[[2]string{link.ChildTableId, link.ParentTableId}]++
	}

	ordered := slices.Clone(links)
	slices.SortFunc(ordered, func(a, b dto.LinkToSingle) int {
		return cmp.Or(
			cmp.Compare(rank(a), rank(b)),
			cmp.Compare(sameDirection[[2]string{b.ChildTableId, b.ParentTableId}],
				sameDirection[[2]string{a.ChildTableId, a.ParentTableId}]),
			cmp.Compare(a.Name, b.Name),
			cmp.Compare(tableById[a.ChildTableId].Name, tableById[b.ChildTableId].Name),
			cmp.Compare(tableById[a.ParentTableId].Name, tableById[b.ParentTableId].Name),
		)
	})

	parents := make(map[string][]string, len(tables))
	var reaches func(from, to string, visited map[string]bool) bool
	reaches = func(from, to string, visited map[string]bool) bool {
		if from == to {
			return true
		}
		visited[from] = true
		return slices.ContainsFunc(parents[from], func(parent string) bool {
			return !visited[parent] && reaches(parent, to, visited)
		})
	}

	for _, link := range ordered {
		if reaches(link.ParentTableId, link.ChildTableId, map[string]bool{}) {
			deferredLinks = append(deferredLinks, link)
			continue
		}
		parents[link.ChildTableId] = append(parents[link.ChildTableId], link.ParentTableId)
		tableLinks = append(tableLinks, link)
	}

	return tableLinks, deferredLinks
}

// topSortTables performs a topological sort of tables based on link dependencies.
// A child table depends on its parent table (from links) being created first.
func topSortTables(tables []dto.Table, links []dto.LinkToSingle) ([]dto.Table, error) {
	tableById := make(map[string]dto.Table, len(tables))
	for _, t := range tables {
		tableById[t.ID] = t
	}

	// Build adjacency: deps[childTableId] = set of parentTableIds
	deps := make(map[string]map[string]struct{})
	for _, link := range links {
		// Only add dependency if parent table is in the import (it might reference an external table)
		if _, ok := tableById[link.ParentTableId]; !ok {
			continue
		}
		// Skip self-links
		if link.ChildTableId == link.ParentTableId {
			continue
		}
		if deps[link.ChildTableId] == nil {
			deps[link.ChildTableId] = make(map[string]struct{})
		}
		deps[link.ChildTableId][link.ParentTableId] = struct{}{}
	}

	// Kahn's algorithm. Tables are visited by name so that the same file always gives the same order.
	tables = slices.SortedFunc(slices.Values(tables), func(a, b dto.Table) int {
		return cmp.Compare(a.Name, b.Name)
	})
	inDegree := make(map[string]int, len(tables))
	for _, t := range tables {
		inDegree[t.ID] = len(deps[t.ID])
	}

	var queue []string
	for _, t := range tables {
		if inDegree[t.ID] == 0 {
			queue = append(queue, t.ID)
		}
	}

	var sorted []dto.Table
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		sorted = append(sorted, tableById[id])

		// For each table that depends on this one, decrement in-degree
		for _, child := range tables {
			if _, ok := deps[child.ID][id]; ok {
				inDegree[child.ID]--
				if inDegree[child.ID] == 0 {
					queue = append(queue, child.ID)
				}
			}
		}
	}

	if len(sorted) != len(tables) {
		return nil, errors.New("circular dependency detected among tables")
	}

	return sorted, nil
}

func buildCreateFieldInputs(table dto.Table) []models.CreateFieldInput {
	fields := make([]models.CreateFieldInput, 0, len(table.Fields))
	for name, field := range table.Fields {
		var ftmProperty *models.FollowTheMoneyProperty
		if field.FTMProperty != nil {
			p := models.FollowTheMoneyPropertyFrom(*field.FTMProperty)
			if p != models.FollowTheMoneyPropertyUnknown {
				ftmProperty = &p
			}
		}

		fields = append(fields, models.CreateFieldInput{
			Name:         name,
			Description:  field.Description,
			Alias:        field.Alias,
			SemanticType: models.FieldSemanticType(field.SemanticType),
			DataType:     models.DataTypeFrom(field.DataType),
			Nullable:     field.Nullable,
			IsEnum:       field.IsEnum,
			IsUnique:     isUniqueField(field),
			FTMProperty:  ftmProperty,
			Metadata:     field.Metadata,
		})
	}
	return fields
}

func buildCreateTableLinkInputs(
	links []dto.LinkToSingle,
	fieldIdToName map[string]string,
	linkTypes map[string]models.LinkType,
	ids map[string]string,
) []models.CreateTableLinkInput {
	result := make([]models.CreateTableLinkInput, 0, len(links))
	for _, link := range links {
		result = append(result, models.CreateTableLinkInput{
			Name:           link.Name,
			LinkType:       linkTypes[link.Id],
			ChildFieldName: fieldIdToName[link.ChildFieldId],
			ParentTableID:  ids[link.ParentTableId],
		})
	}
	return result
}

type navOptionToCreate struct {
	sourceTableId string
	option        dto.CreateNavigationOptionInput
}

// navIndexSignature identifies the physical index backing a navigation option: an index
// on the target table over (filter field, ordering field). Several navigation options can
// share the same index, since the source table plays no part in it.
func navIndexSignature(targetTableId, filterFieldId, orderingFieldId string) string {
	return strings.Join([]string{targetTableId, filterFieldId, orderingFieldId}, "|")
}

// navOptionsToCreate returns the navigation options the import has to create explicitly,
// in a deterministic order, leaving out those whose index is already accounted for.
//
// Creating a link creates its navigation index, so every link passed to
// CreateDataModelTable in step C already schedules an index on (child field, ordering
// field) of the child table. That creation goes through the task queue and therefore only
// happens once the import transaction commits, which makes it invisible to the duplicate
// detection of CreateNavigationOption: recreating those navigation options here would
// create each index a second time, under a different name.
func navOptionsToCreate(
	tables []dto.Table,
	includedLinks []dto.LinkToSingle,
	navOptions map[string][]dto.CreateNavigationOptionInput,
) []navOptionToCreate {
	tableById := make(map[string]dto.Table, len(tables))
	for _, table := range tables {
		tableById[table.ID] = table
	}

	covered := make(map[string]struct{}, len(includedLinks))
	for _, link := range includedLinks {
		childTable, ok := tableById[link.ChildTableId]
		if !ok {
			continue
		}
		orderingField, ok := childTable.Fields[cmp.Or(childTable.PrimaryOrderingField, "updated_at")]
		if !ok {
			continue
		}
		covered[navIndexSignature(link.ChildTableId, link.ChildFieldId, orderingField.ID)] = struct{}{}
	}

	toCreate := make([]navOptionToCreate, 0, len(navOptions))
	for _, sourceTableId := range slices.Sorted(maps.Keys(navOptions)) {
		for _, option := range navOptions[sourceTableId] {
			sig := navIndexSignature(option.TargetTableId, option.FilterFieldId, option.OrderingFieldId)
			if _, ok := covered[sig]; ok {
				continue
			}
			covered[sig] = struct{}{}
			toCreate = append(toCreate, navOptionToCreate{sourceTableId: sourceTableId, option: option})
		}
	}

	return toCreate
}

// pivotSignature creates a string key to identify a pivot by its structure.
func pivotSignature(baseTableId string, fieldId *string, pathLinkIds []string) string {
	fid := ""
	if fieldId != nil {
		fid = *fieldId
	}
	parts := make([]string, 0, 2+len(pathLinkIds))
	parts = append(parts, baseTableId, fid)
	parts = append(parts, pathLinkIds...)
	return strings.Join(parts, "|")
}

func (uc *OrgImportUsecase) createTags(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, ids map[string]string, tags []dto.ImportTag,
) error {
	for _, tag := range tags {
		tagId := pure_utils.NewId()
		ids[tag.Id] = tagId.String()

		// Use a subtransaction (savepoint) so that a unique violation doesn't abort the outer transaction
		subTx, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		err = uc.tagRepository.CreateTag(ctx, subTx, models.CreateTagAttributes{
			OrganizationId: orgId,
			Name:           tag.Name,
			Color:          tag.Color,
			Target:         models.TagTarget(tag.Target),
		}, tagId.String())
		if err != nil && !repositories.IsUniqueViolationError(err) {
			_ = subTx.Rollback(ctx)
			return err
		}
		if repositories.IsUniqueViolationError(err) {
			_ = subTx.Rollback(ctx)
			// Need to fetch the tag ID and replace it in `ids`. We can use these IDs in other resources
			existingTag, err := uc.tagRepository.GetTagByName(ctx, tx, orgId, tag.Name)
			if err != nil {
				return err
			}
			// names are unique across targets: a tag of the other target would match nothing
			if existingTag.Target != models.TagTarget(tag.Target) {
				return errors.Wrapf(models.ConflictError,
					"tag %q already exists with another target", tag.Name)
			}
			ids[tag.Id] = existingTag.Id
		} else {
			if err := subTx.Commit(ctx); err != nil {
				return err
			}
		}
	}

	return nil
}

func (uc *OrgImportUsecase) createCustomLists(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, ids map[string]string, lists []dto.ImportCustomList,
) error {
	for _, list := range lists {
		listId := pure_utils.NewId()
		ids[list.Id] = listId.String()

		kind := models.CustomListKindFromString(list.Kind)
		if kind == models.CustomListUnknown {
			return errors.Wrap(models.BadParameterError,
				fmt.Sprintf("unknown custom list kind: %s", list.Kind))
		}

		// A deleted list must never be merged with an active one of the same name: names are only
		// unique among active lists, so it is created under a unique name and renamed once deleted.
		name := list.Name
		if list.Deleted {
			name = listId.String()
		}

		alreadyInList := map[string]bool{}

		// Use a subtransaction (savepoint) so that a unique violation doesn't abort the outer transaction
		subTx, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		err = uc.customListRepository.CreateCustomList(ctx, subTx, models.CreateCustomListInput{
			OrganizationId: orgId,
			Name:           name,
			Description:    list.Description,
			Kind:           kind,
		}, listId.String())
		if err != nil && !repositories.IsUniqueViolationError(err) {
			_ = subTx.Rollback(ctx)
			return err
		}
		if repositories.IsUniqueViolationError(err) {
			_ = subTx.Rollback(ctx)
			// Need to fetch the list ID and replace it in `ids`. We can use these IDs in other resources
			existingList, err := uc.customListRepository.GetCustomListByName(ctx, tx, orgId, list.Name)
			if err != nil {
				return err
			}
			// values of another kind would be stored as empty ones, which rules cannot read
			if existingList.Kind != kind {
				return errors.Wrapf(models.ConflictError,
					"custom list %q already exists with another kind", list.Name)
			}
			ids[list.Id] = existingList.Id
			listId = uuid.MustParse(existingList.Id)

			// e.g. the default list, which every organization created from the backoffice has
			existingValues, err := uc.customListRepository.GetCustomListValues(ctx, tx,
				models.GetCustomListValuesInput{Id: existingList.Id})
			if err != nil {
				return err
			}
			for _, value := range existingValues {
				switch {
				case value.Value != nil:
					alreadyInList[*value.Value] = true
				case value.CidrValue != nil:
					alreadyInList[value.CidrValue.String()] = true
				}
			}
		} else {
			if err := subTx.Commit(ctx); err != nil {
				return err
			}
		}

		newValues := slices.DeleteFunc(slices.Clone(list.Values), func(v string) bool { return alreadyInList[v] })
		err = uc.customListRepository.BatchInsertCustomListValues(ctx, tx,
			kind, listId.String(), pure_utils.Map(
				newValues, func(v string) models.BatchInsertCustomListValue {
					valueId := pure_utils.NewId()
					return models.BatchInsertCustomListValue{Id: valueId.String(), Value: v}
				}), nil)
		if err != nil {
			return err
		}

		if list.Deleted {
			if err := uc.customListRepository.SoftDeleteCustomList(ctx, tx, listId.String()); err != nil {
				return err
			}
			if err := uc.customListRepository.UpdateCustomList(ctx, tx, models.UpdateCustomListInput{
				Id:   listId.String(),
				Name: &list.Name,
			}); err != nil {
				return err
			}
		}
	}

	return nil
}

func (uc *OrgImportUsecase) createScenarios(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, ids map[string]string, scenarios []dto.ImportScenario, warnings *orgImportWarnings,
) error {
	for _, scenario := range scenarios {
		exists, err := uc.dataModelRepository.DataModelTableExistsByName(ctx, tx, orgId, scenario.Scenario.TriggerObjectType)
		if err != nil {
			return err
		}
		if !exists {
			return errors.Wrapf(models.BadParameterError,
				"trigger object type %q does not exist in the data model", scenario.Scenario.TriggerObjectType)
		}

		scenarioId := pure_utils.NewId()
		ids[scenario.Scenario.Id] = scenarioId.String()

		err = uc.scenarioRepository.CreateScenario(ctx, tx, orgId, models.CreateScenarioInput{
			OrganizationId:    orgId,
			Name:              scenario.Scenario.Name,
			Description:       scenario.Scenario.Description,
			TriggerObjectType: scenario.Scenario.TriggerObjectType,
		}, scenarioId.String())
		if err != nil {
			return err
		}

		var triggerCondition *ast.Node
		if scenario.Iteration.TriggerConditionAstExpression != nil {
			tc, err := dto.AdaptASTNode(*scenario.Iteration.TriggerConditionAstExpression)
			if err != nil {
				return err
			}

			triggerCondition = &tc

			if err := uc.adaptAstNodeIds(ctx, ids, &tc); err != nil {
				return err
			}
		}

		rules := make([]models.CreateRuleInput, len(scenario.Iteration.Rules))

		for idx, rule := range scenario.Iteration.Rules {
			stableId := pure_utils.NewId()
			ids[rule.StableId] = stableId.String()

			var ruleAst *ast.Node

			if rule.FormulaAstExpression != nil {
				r, err := dto.AdaptASTNode(*rule.FormulaAstExpression)
				if err != nil {
					return err
				}

				ruleAst = &r

				if err := uc.adaptAstNodeIds(ctx, ids, &r); err != nil {
					return err
				}
			}

			rules[idx] = models.CreateRuleInput{
				StableRuleId:         stableId.String(),
				OrganizationId:       orgId,
				Name:                 rule.Name,
				Description:          rule.Description,
				AiDescription:        rule.AiDescription,
				DisplayOrder:         idx,
				FormulaAstExpression: ruleAst,
				ScoreModifier:        rule.ScoreModifier,
				RuleGroup:            rule.RuleGroup,
			}
		}

		iteration, err := uc.iterationRepository.CreateScenarioIterationAndRules(ctx, tx,
			orgId, models.CreateScenarioIterationInput{
				ScenarioId: scenarioId.String(),
				Body: models.CreateScenarioIterationBody{
					TriggerConditionAstExpression: triggerCondition,
					ScoreReviewThreshold:          scenario.Iteration.ScoreReviewThreshold,
					ScoreBlockAndReviewThreshold:  scenario.Iteration.ScoreBlockAndReviewThreshold,
					ScoreDeclineThreshold:         scenario.Iteration.ScoreDeclineThreshold,
					Schedule:                      scenario.Iteration.Schedule,
					Rules:                         rules,
				},
			})
		if err != nil {
			return err
		}

		if err := uc.scenarioRepository.UpdateScenario(ctx, tx, models.UpdateScenarioInput{
			Id:                      scenarioId.String(),
			DeduplicateBatchObjects: &scenario.Scenario.DeduplicateBatchObjects,
		}); err != nil {
			return err
		}

		for _, sc := range scenario.Iteration.ScreeningConfigs {
			var (
				triggerRule, counterpartyIdExpr *ast.Node
				queries                         map[string]ast.Node
				forcedOutcome                   *models.Outcome
			)

			if sc.TriggerRule != nil {
				tr, err := dto.AdaptASTNode(*sc.TriggerRule)
				if err != nil {
					return err
				}

				triggerRule = &tr

				if err := uc.adaptAstNodeIds(ctx, ids, &tr); err != nil {
					return err
				}
			}
			if sc.CounterpartyIdExpression != nil {
				c, err := dto.AdaptASTNode(*sc.CounterpartyIdExpression)
				if err != nil {
					return err
				}

				counterpartyIdExpr = &c

				if err := uc.adaptAstNodeIds(ctx, ids, &c); err != nil {
					return err
				}
			}

			// a draft may have no query yet, which is not the same as an empty one
			if sc.Query != nil {
				queries = make(map[string]ast.Node, len(sc.Query))
				for key, value := range sc.Query {
					query, err := dto.AdaptASTNode(value)
					if err != nil {
						return err
					}
					if err := uc.adaptAstNodeIds(ctx, ids, &query); err != nil {
						return err
					}
					queries[key] = query
				}
			}

			if sc.ForcedOutcome != nil {
				forcedOutcome = utils.Ptr(models.OutcomeFrom(*sc.ForcedOutcome))
			}

			var preprocessing *models.ScreeningConfigPreprocessing
			if sc.Preprocessing != nil {
				preprocessing = utils.Ptr(*sc.Preprocessing)
				if oldId := preprocessing.IgnoreListId; oldId != "" {
					// older files name lists which they do not contain
					preprocessing.IgnoreListId = ids[canonicalId(oldId)]
					if preprocessing.IgnoreListId == "" {
						warnings.add(ctx, models.OrgImportWarningIgnoreListIgnored,
							"ignore list of a screening of scenario %q removed: list %q is not in the file",
							scenario.Scenario.Name, oldId)
					}
				}
			}

			extras := scenario.ScreeningConfigExtras[sc.Id]
			datasets := sc.Datasets
			if datasets == nil && extras.EmptyDatasets {
				datasets = []string{}
			}

			newStableId := pure_utils.NewId()
			if sc.StableId != "" {
				ids[sc.StableId] = newStableId.String()
			}

			_, err = uc.screeningRepository.CreateScreeningConfig(ctx, tx, iteration.Id, models.UpdateScreeningConfigInput{
				StableId:                 utils.Ptr(newStableId.String()),
				Name:                     sc.Name,
				Description:              sc.Description,
				RuleGroup:                sc.RuleGroup,
				Provider:                 utils.Ptr(sc.Provider),
				Datasets:                 datasets,
				Filters:                  &sc.Filters,
				Weights:                  extras.Weights,
				Threshold:                sc.Threshold,
				TriggerRule:              triggerRule,
				EntityType:               sc.EntityType,
				Query:                    queries,
				CounterpartyIdExpression: counterpartyIdExpr,
				ForcedOutcome:            forcedOutcome,
				Preprocessing:            preprocessing,
				ConfigVersion:            "v2",
			})
			if err != nil {
				return err
			}
		}

		draft := scenario.Draft
		if !draft && len(scenario.Iteration.ScreeningConfigs) > 0 {
			// same rule as the publication, which would otherwise fail the whole import
			org, err := uc.orgRepository.GetOrganizationById(ctx, tx, orgId)
			if err != nil {
				return err
			}
			blocker, err := uc.publicationUsecase.screeningBlocker(ctx, org)
			if err != nil {
				return err
			}
			if blocker != nil {
				draft = true
				warnings.add(ctx, models.OrgImportWarningScenarioImportedAsDraft,
					"scenario %q imported as a draft: %s", scenario.Scenario.Name, blocker)
			}
		}

		if !draft {
			if err := uc.publishImportedIteration(ctx, tx, orgId, iteration.Id); err != nil {
				return err
			}
		}

		if scenario.Scenario.Archived {
			if err := uc.scenarioRepository.UpdateScenario(ctx, tx, models.UpdateScenarioInput{
				Id:       scenarioId.String(),
				Archived: &scenario.Scenario.Archived,
			}); err != nil {
				return err
			}
		}
	}

	return nil
}

// publishImportedIteration commits the iteration as version 1, builds its indexes and makes it live.
func (uc *OrgImportUsecase) publishImportedIteration(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, iterationId string,
) error {
	if err := uc.iterationRepository.CommitScenarioIterationVersion(ctx, tx, iterationId,
		models.CommitScenarioIterationInput{Version: 1, CommittedBy: uc.security.UserId()}); err != nil {
		return err
	}
	indexes, pending, err := uc.indexEditor.GetIndexesToCreate(ctx, orgId, iterationId)
	if err != nil {
		return err
	}

	if len(indexes) > 0 || pending > 0 {
		if err := uc.indexEditor.CreateIndexesBlocking(ctx, orgId, indexes); err != nil {
			return err
		}
	}

	_, err = uc.publicationUsecase.ExecuteScenarioPublicationAction(ctx, orgId, models.PublishScenarioIterationInput{
		ScenarioIterationId: iterationId,
		PublicationAction:   models.Publish,
	})
	return err
}

func (uc *OrgImportUsecase) createInboxes(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, ids map[string]string, inboxes []dto.InboxDto, warnings *orgImportWarnings,
) error {
	for _, inbox := range inboxes {
		inboxId := pure_utils.NewId()
		ids[inbox.Id.String()] = inboxId.String()

		err := uc.inboxRepository.CreateInbox(ctx, tx, models.CreateInboxInput{
			OrganizationId: orgId,
			Name:           inbox.Name,
		}, inboxId)
		if err != nil {
			return err
		}
	}

	// Second pass: an escalation inbox may come later in the file
	for _, inbox := range inboxes {
		inboxId, err := mappedUuid(ids, "inbox", inbox.Id)
		if err != nil {
			return err
		}

		var escalationInboxId *uuid.UUID
		if inbox.EscalationInboxId != nil {
			// older files only contain the active inboxes
			if id, err := mappedUuid(ids, "inbox", *inbox.EscalationInboxId); err == nil {
				escalationInboxId = &id
			} else {
				warnings.add(ctx, models.OrgImportWarningInboxEscalationIgnored,
					"escalation of inbox %q removed: inbox %s is not in the file", inbox.Name, *inbox.EscalationInboxId)
			}
		}

		if err := uc.inboxRepository.UpdateInbox(ctx, tx, inboxId, models.UpdateInboxInput{
			EscalationInboxId:       pure_utils.NullFromPtr(escalationInboxId),
			AutoAssignEnabled:       &inbox.AutoAssignEnabled,
			CaseReviewManual:        &inbox.CaseReviewManual,
			CaseReviewOnCaseCreated: &inbox.CaseReviewOnCaseCreated,
			CaseReviewOnEscalate:    &inbox.CaseReviewOnEscalate,
			Sla:                     pure_utils.NullFromPtr(inbox.Sla),
		}); err != nil {
			return err
		}
	}

	return nil
}

func (uc *OrgImportUsecase) createContinuousScreeningConfigs(ctx context.Context,
	tx repositories.Transaction, orgId uuid.UUID, ids map[string]string,
	configs []dto.ImportContinuousScreeningConfig, warnings *orgImportWarnings,
) error {
	if len(configs) == 0 {
		return nil
	}

	features, err := uc.publicationUsecase.featureAccessReader.GetOrganizationFeatureAccess(ctx, orgId, nil)
	if err != nil {
		return err
	}
	// read again: the settings of a new organization have been applied since it was created
	org, err := uc.orgRepository.GetOrganizationById(ctx, tx, orgId)
	if err != nil {
		return err
	}
	provider := org.GetScreeningProviderFor(models.ScreeningFeatureContinuousMonitoring)

	for _, config := range configs {
		if !features.ContinuousScreening.IsAllowed() {
			warnings.add(ctx, models.OrgImportWarningContinuousScreeningNotAllowed,
				"continuous screening config %q skipped: feature access is %s",
				config.Name, features.ContinuousScreening)
			continue
		}
		if config.Provider != provider {
			warnings.add(ctx, models.OrgImportWarningContinuousScreeningProviderMismatch,
				"continuous screening config %q skipped: it uses provider %s, the organization uses %s",
				config.Name, config.Provider, provider)
			continue
		}

		// same condition as the repository, whose error cannot be told apart from a failure
		if provider == models.ScreeningProviderOpenSanctions &&
			len(config.Filters.Resolve().ToLegacyDatasets()) == 0 {
			warnings.add(ctx, models.OrgImportWarningContinuousScreeningInvalid,
				"continuous screening config %q skipped: it has no dataset", config.Name)
			continue
		}

		inboxId, err := mappedUuid(ids, "inbox", config.InboxId)
		if err != nil {
			return err
		}

		// the source may have changed its data model since: the checks, which come before any write
		// to the Marble database, then refuse the config
		if _, err := uc.continuousScreeningUsecase.CreateContinuousScreeningConfig(ctx,
			models.CreateContinuousScreeningConfig{
				OrgId:          orgId,
				InboxId:        inboxId,
				Name:           config.Name,
				Description:    config.Description,
				Algorithm:      config.Algorithm,
				Datasets:       config.Datasets,
				Filters:        config.Filters,
				MatchThreshold: config.MatchThreshold,
				MatchLimit:     config.MatchLimit,
				ObjectTypes:    config.ObjectTypes,
				Weights:        config.Weights,
			}); errors.Is(err, models.BadParameterError) {
			warnings.add(ctx, models.OrgImportWarningContinuousScreeningInvalid,
				"continuous screening config %q skipped: %s", config.Name, err)
		} else if err != nil {
			return errors.Wrapf(err, "failed to create continuous screening config %s", config.Name)
		}
	}

	return nil
}

func (uc *OrgImportUsecase) createScoring(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, ids map[string]string, config *dto.ImportScoring, warnings *orgImportWarnings,
) error {
	if config == nil {
		return nil
	}

	features, err := uc.publicationUsecase.featureAccessReader.GetOrganizationFeatureAccess(ctx, orgId, nil)
	if err != nil {
		return err
	}
	if !features.UserScoring.IsAllowed() {
		warnings.add(ctx, models.OrgImportWarningScoringNotAllowed,
			"user scoring configuration skipped: feature access is %s", features.UserScoring)
		return nil
	}

	// first: rulesets are checked against the maximum risk level
	if config.Settings != nil {
		if _, err := uc.scoringSettingsUsecase.UpdateSettings(ctx, models.ScoringSettings{
			MaxRiskLevel: config.Settings.MaxRiskLevel,
		}); err != nil {
			return errors.Wrap(err, "failed to create scoring settings")
		}
	}

	for _, ruleset := range config.Rulesets {
		if err := uc.createScoringRuleset(ctx, tx, orgId, ids, ruleset, warnings); err != nil {
			return errors.Wrapf(err, "failed to create the scoring ruleset of %s", ruleset.RecordType)
		}
	}

	return nil
}

func (uc *OrgImportUsecase) createScoringRuleset(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, ids map[string]string, ruleset dto.ImportScoringRuleset, warnings *orgImportWarnings,
) error {
	rules := make([]scoringdto.CreateRuleRequest, len(ruleset.Rules))
	for idx, rule := range ruleset.Rules {
		if err := uc.adaptAstNodeDtoIds(ctx, ids, &rule.Ast); err != nil {
			return err
		}
		rules[idx] = scoringdto.CreateRuleRequest{
			StableId:    pure_utils.NewId(),
			Name:        rule.Name,
			Description: rule.Description,
			RiskType:    rule.RiskType,
			Ast:         rule.Ast,
		}
	}

	// The source may have changed its data model since. A savepoint, because some checks come after
	// the ruleset has been inserted.
	subTx, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	draft, err := uc.scoringRulesetsUsecase.CreateRulesetVersion(ctx, ruleset.RecordType,
		scoringdto.CreateRulesetRequest{
			Name:                   ruleset.Name,
			Description:            ruleset.Description,
			Thresholds:             ruleset.Thresholds,
			CooldownSeconds:        ruleset.CooldownSeconds,
			ScoringIntervalSeconds: ruleset.ScoringIntervalSeconds,
			Rules:                  rules,
		})
	if err != nil {
		if rollbackErr := subTx.Rollback(ctx); rollbackErr != nil {
			return rollbackErr
		}
		if !errors.Is(err, models.BadParameterError) {
			return err
		}
		warnings.add(ctx, models.OrgImportWarningScoringRulesetInvalid,
			"scoring ruleset of %q skipped: %s", ruleset.RecordType, err)
		return nil
	}
	if err := subTx.Commit(ctx); err != nil {
		return err
	}
	if ruleset.Draft {
		return nil
	}

	// a ruleset can only be committed once its indexes exist
	indexes, _, err := uc.indexEditor.GetIndexesToCreateForScoringRuleset(ctx, orgId, draft)
	if err != nil {
		return err
	}
	if len(indexes) > 0 {
		if err := uc.indexEditor.CreateIndexesBlocking(ctx, orgId, indexes); err != nil {
			return err
		}
	}

	_, err = uc.scoringRulesetsUsecase.CommitRuleset(ctx, ruleset.RecordType)
	return err
}

func (uc *OrgImportUsecase) createAiSettings(ctx context.Context, tx repositories.Transaction,
	orgId uuid.UUID, settings *dto.AiSettingDto, warnings *orgImportWarnings,
) error {
	if settings == nil {
		return nil
	}

	input := dto.PutAiSettingDto(*settings)
	if err := input.Validate(); err != nil {
		return errors.Wrapf(models.BadParameterError, "invalid AI settings: %s", err)
	}

	// an organization without tables may already have settings
	existing, err := uc.aiSettingRepository.GetAiSetting(ctx, tx, orgId)
	if err != nil {
		return err
	}
	if existing != nil {
		warnings.add(ctx, models.OrgImportWarningAiSettingsReplaced,
			"the AI settings of the organization have been replaced by the ones of the file")
	}

	_, err = uc.aiSettingRepository.PutAiSetting(ctx, tx, orgId, dto.AdaptPutAiSetting(input))
	return errors.Wrap(err, "failed to create AI settings")
}

// deactivateInboxes archives the inboxes which are exported only because they are still referenced.
func (uc *OrgImportUsecase) deactivateInboxes(ctx context.Context, tx repositories.Transaction,
	ids map[string]string, inboxes []dto.InboxDto,
) error {
	for _, inbox := range inboxes {
		if models.InboxStatus(inbox.Status) != models.InboxStatusInactive {
			continue
		}
		inboxId, err := mappedUuid(ids, "inbox", inbox.Id)
		if err != nil {
			return err
		}
		if err := uc.inboxRepository.SoftDeleteInbox(ctx, tx, inboxId); err != nil {
			return err
		}
	}

	return nil
}

func (uc OrgImportUsecase) createWorkflows(
	ctx context.Context,
	tx repositories.Transaction,
	ids map[string]string,
	workflows []dto.ImportWorkflow,
) error {
	for _, workflow := range workflows {
		scenarioId, err := mappedUuid(ids, "scenario", workflow.ScenarioId)
		if err != nil {
			return err
		}
		rule, err := uc.workflowRepository.InsertWorkflowRule(ctx, tx, models.WorkflowRule{
			ScenarioId: scenarioId, Name: workflow.Name, Fallthrough: workflow.Fallthrough,
		})
		if err != nil {
			return err
		}

		ids[workflow.Id.String()] = rule.Id.String()

		for _, cond := range workflow.Conditions {
			params := cond.Params

			switch cond.Function {
			case models.WorkflowConditionRuleHit:
				var p dto.WorkflowConditionRuleHitParams

				if err := json.Unmarshal(cond.Params, &p); err != nil {
					return err
				}

				p.RuleId, err = pure_utils.MapErr(p.RuleId, func(id uuid.UUID) (uuid.UUID, error) {
					return mappedUuid(ids, "rule", id)
				})
				if err != nil {
					return err
				}

				params, err = json.Marshal(p)
				if err != nil {
					return err
				}

			case models.WorkflowPayloadEvaluates:
				var p dto.WorkflowConditionEvaluatesParams

				if err := json.Unmarshal(cond.Params, &p); err != nil {
					return err
				}

				if err := uc.adaptAstNodeDtoIds(ctx, ids, &p.Expression); err != nil {
					return err
				}

				params, err = json.Marshal(p)
				if err != nil {
					return err
				}
			}

			if _, err := uc.workflowRepository.InsertWorkflowCondition(ctx, tx, models.WorkflowCondition{
				RuleId: rule.Id, Function: cond.Function, Params: params,
			}); err != nil {
				return err
			}
		}

		for _, action := range workflow.Actions {
			actionType := models.WorkflowTypeFromString(action.Action)
			params := action.Params

			switch actionType {
			case models.WorkflowCreateCase, models.WorkflowAddToCaseIfPossible:
				spec, err := models.ParseWorkflowAction[dto.WorkflowActionCaseParams](models.WorkflowAction{
					Action: actionType, Params: action.Params,
				})
				if err != nil {
					return err
				}

				if spec.Params.InboxId != uuid.Nil {
					spec.Params.InboxId, err = mappedUuid(ids, "inbox", spec.Params.InboxId)
					if err != nil {
						return err
					}
				}
				spec.Params.TagsToAdd, err = pure_utils.MapErr(spec.Params.TagsToAdd, func(id uuid.UUID) (uuid.UUID, error) {
					return mappedUuid(ids, "tag", id)
				})
				if err != nil {
					return err
				}
				if spec.Params.TitleTemplate != nil {
					if err := uc.adaptAstNodeDtoIds(ctx, ids, spec.Params.TitleTemplate); err != nil {
						return err
					}
				}

				params, err = json.Marshal(spec.Params)
				if err != nil {
					return err
				}
			}

			if _, err := uc.workflowRepository.InsertWorkflowAction(ctx, tx, models.WorkflowAction{
				RuleId: rule.Id, Action: models.WorkflowType(action.Action), Params: params,
			}); err != nil {
				return err
			}
		}
	}

	return nil
}

// canonicalId rewrites the UUIDs written in another of their accepted forms, as ASTs may hold them.
func canonicalId(id string) string {
	if parsed, err := uuid.Parse(id); err == nil {
		return parsed.String()
	}
	return id
}

// mappedId returns the new ID of a resource of the file. IDs of the file must never be written as
// is: they could designate a resource of another organization.
func mappedId(ids map[string]string, kind, id string) (string, error) {
	newId, ok := ids[id]
	if !ok {
		return "", errors.Wrapf(models.BadParameterError, "unknown %s ID %q", kind, id)
	}
	return newId, nil
}

func mappedUuid(ids map[string]string, kind string, id uuid.UUID) (uuid.UUID, error) {
	newId, err := mappedId(ids, kind, id.String())
	if err != nil {
		return uuid.Nil, err
	}
	return uuid.Parse(newId)
}

func (uc *OrgImportUsecase) adaptAstNodeIds(ctx context.Context, ids map[string]string, node *ast.Node) error {
	switch node.Function {
	case ast.FUNC_CUSTOM_LIST_ACCESS:
		// left empty in an incomplete draft
		constant := node.NamedChildren["customListId"].Constant
		if constant == nil || constant == "" {
			break
		}
		listId, ok := constant.(string)
		if !ok {
			return errors.Wrap(models.BadParameterError,
				"FUNC_CUSTOM_LIST_ACCESS requires a `customListId` named parameter")
		}
		newId, err := mappedId(ids, "custom list", canonicalId(listId))
		if err != nil {
			return err
		}
		node.NamedChildren["customListId"] = ast.Node{Constant: newId}

	// MonitoringListCheck shares this configuration, but its topic filters are not IDs
	case ast.FUNC_RECORD_HAS_TAGS:
		adaptTagFilterIds(ids, node)
	}

	for i := range node.Children {
		if err := uc.adaptAstNodeIds(ctx, ids, &node.Children[i]); err != nil {
			return err
		}
	}

	for key, namedChild := range node.NamedChildren {
		if err := uc.adaptAstNodeIds(ctx, ids, &namedChild); err != nil {
			return err
		}
		node.NamedChildren[key] = namedChild
	}

	return nil
}

// adaptTagFilterIds remaps the tag IDs of a RecordHasTags node. A tag absent from the file was
// deleted in the source organization: it is replaced by an ID matching nothing, the same one for
// every occurrence.
func adaptTagFilterIds(ids map[string]string, node *ast.Node) {
	config, ok := node.NamedChildren["config"].Constant.(map[string]any)
	if !ok {
		return
	}
	filters, ok := config["topicFilters"].([]any)
	if !ok {
		return
	}

	newFilters := slices.Clone(filters)
	for i, filter := range filters {
		tagId, ok := filter.(string)
		if !ok || tagId == "" {
			continue
		}
		newId, ok := ids[canonicalId(tagId)]
		if !ok {
			// a key of its own: other references to this tag must still be rejected as unknown
			key := "deleted tag " + tagId
			if ids[key] == "" {
				ids[key] = uuid.NewString()
			}
			newId = ids[key]
		}
		newFilters[i] = newId
	}

	// the configuration is shared with the file, which is left untouched
	newConfig := maps.Clone(config)
	newConfig["topicFilters"] = newFilters
	node.NamedChildren["config"] = ast.Node{Constant: newConfig}
}

func (uc OrgImportUsecase) adaptAstNodeDtoIds(ctx context.Context, ids map[string]string, node *dto.NodeDto) error {
	astNode, err := dto.AdaptASTNode(*node)
	if err != nil {
		return err
	}

	if err := uc.adaptAstNodeIds(ctx, ids, &astNode); err != nil {
		return err
	}

	*node, err = dto.AdaptNodeDto(astNode)
	if err != nil {
		return err
	}

	return nil
}
