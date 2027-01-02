package continuous_screening

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

// Add an already-ingested object to continuous screening under the given config (idempotent).
// Registers it in the monitoring list within a client-DB transaction. An EnsureDeltaTrack job is enqueued in the same
// transaction as a safety net against partial state between the two databases. Optionally runs an
// immediate OpenSanctions screening
func (uc *ContinuousScreeningUsecase) CreateContinuousScreeningObject(
	ctx context.Context,
	input models.CreateContinuousScreeningObject,
) (models.ContinuousScreeningWithMatches, error) {
	exec := uc.executorFactory.NewExecutor()

	if err := uc.CheckFeatureAccess(ctx, uc.enforceSecurity.OrgId()); err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	var userId *uuid.UUID
	if uc.enforceSecurity.UserId() != nil {
		parsed, err := uuid.Parse(*uc.enforceSecurity.UserId())
		if err != nil {
			return models.ContinuousScreeningWithMatches{}, err
		}
		userId = &parsed
	}

	var apiKeyId *uuid.UUID
	if uc.enforceSecurity.ApiKeyId() != nil {
		parsed, err := uuid.Parse(*uc.enforceSecurity.ApiKeyId())
		if err != nil {
			return models.ContinuousScreeningWithMatches{}, err
		}
		apiKeyId = &parsed
	}

	// Check if the config exists
	config, err := uc.repository.GetContinuousScreeningConfigByStableId(ctx, exec, input.ConfigStableId)
	if err != nil {
		if errors.Is(err, models.NotFoundError) {
			return models.ContinuousScreeningWithMatches{},
				errors.Wrap(models.NotFoundError, "configuration not found")
		}
		return models.ContinuousScreeningWithMatches{}, err
	}

	logger := utils.LoggerFromContext(ctx).With(
		"org_id", config.OrgId,
		"config_stable_id", input.ConfigStableId,
		"object_type", input.ObjectType,
		"object_id", input.ObjectId,
	)
	ctx = utils.StoreLoggerInContext(ctx, logger)

	if err := uc.enforceSecurity.WriteContinuousScreeningObject(config.OrgId); err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	// Check if the object type is configured
	if !slices.Contains(config.ObjectTypes, input.ObjectType) {
		return models.ContinuousScreeningWithMatches{},
			errors.Wrapf(models.BadParameterError, "object type %s is not configured with this config", input.ObjectType)
	}

	clientDbExec, err := uc.executorFactory.NewClientDbExecutor(ctx, config.OrgId)
	if err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	table, mapping, err := uc.GetDataModelTableAndMapping(ctx, exec, config, input.ObjectType)
	if err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	objectId := input.ObjectId

	ingestedObject, ingestedObjectInternalId, err := uc.GetIngestedObject(
		ctx,
		clientDbExec,
		table,
		objectId,
	)
	if err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	err = uc.transactionFactory.TransactionInOrgSchema(ctx, config.OrgId, func(tx repositories.Transaction) error {
		monitoredObjectId, err := uc.clientDbRepository.InsertContinuousScreeningObject(
			ctx,
			tx,
			table.Name,
			objectId,
			input.ConfigStableId,
		)
		if err != nil {
			return err
		}

		if err = uc.clientDbRepository.InsertContinuousScreeningAudit(
			ctx,
			tx,
			models.CreateContinuousScreeningAudit{
				ObjectType:     table.Name,
				ObjectId:       objectId,
				ConfigStableId: input.ConfigStableId,
				Action:         models.ContinuousScreeningAuditActionAdd,
				UserId:         userId,
				ApiKeyId:       apiKeyId,
			},
		); err != nil {
			return err
		}

		// Enqueue a delayed verification job as a safety net: if the delta track insert below
		// commits but the client-DB tx rolled back (or vice versa), the verify worker repairs it.
		return uc.taskQueueRepository.EnqueueContinuousScreeningEnsureDeltaTrackTask(
			ctx,
			models.ContinuousScreeningEnsureDeltaTrackArgs{
				OrgId:             config.OrgId,
				ObjectType:        input.ObjectType,
				ObjectId:          objectId,
				ObjectInternalId:  ingestedObjectInternalId,
				EntityId:          pure_utils.MarbleEntityIdBuilder(input.ObjectType, objectId),
				MonitoredObjectId: monitoredObjectId,
				Operation:         models.DeltaTrackOperationAdd,
			},
		)
	})
	// Ignore unique violation errors, let the screening proceed
	// Multiple call to this function is idempotent
	if err != nil && !repositories.IsUniqueViolationError(err) {
		return models.ContinuousScreeningWithMatches{}, err
	}

	var screeningWithMatches models.ScreeningWithMatches
	var createInput models.CreateContinuousScreening
	if !input.SkipScreen {
		screeningWithMatches, err = uc.DoScreening(ctx, exec, ingestedObject, mapping, config, input.ObjectType, objectId)
		if err != nil {
			logger.WarnContext(ctx, "Continuous Screening - error searching on open sanctions", "error", err.Error())
			return models.ContinuousScreeningWithMatches{}, err
		}

		createInput = models.CreateContinuousScreening{
			Id:               pure_utils.NewId(),
			Screening:        screeningWithMatches,
			Config:           config,
			ObjectType:       &input.ObjectType,
			ObjectId:         &objectId,
			ObjectInternalId: &ingestedObjectInternalId,
			TriggerType:      models.ContinuousScreeningTriggerTypeObjectAdded,
		}

		// Try to offload the match payloads to blob storage
		createInput.Screening.Matches, err = uc.offloadedReader.OffloadContinuousScreeningMatches(
			ctx, config.OrgId, createInput.Id, createInput.Screening.Matches)
		if err != nil {
			return models.ContinuousScreeningWithMatches{}, errors.Wrap(err, "failed to offload continuous screening matches")
		}
	}

	continuousScreening, err := executor_factory.TransactionReturnValue(
		ctx,
		uc.transactionFactory,
		func(tx repositories.Transaction) (models.ContinuousScreeningWithMatches, error) {
			if !input.SkipScreen {
				continuousScreeningWithMatches, err := uc.repository.InsertContinuousScreening(ctx, tx, createInput)
				if err != nil {
					return models.ContinuousScreeningWithMatches{}, err
				}

				if err := uc.taskQueueRepository.EnqueueContinuousScreeningMatchEnrichmentTask(
					ctx,
					tx,
					config.OrgId,
					continuousScreeningWithMatches.Id,
				); err != nil {
					return models.ContinuousScreeningWithMatches{}, err
				}

				if continuousScreeningWithMatches.Status == models.ScreeningStatusInReview {
					// Create and attach to a case
					// Update the continuousScreeningWithMatches with the created case ID
					caseName, err := buildCaseName(ingestedObject, mapping)
					if err != nil {
						logger.WarnContext(ctx, "Continuous Screening - error building case name, falling back to object_id", "error", err)
						caseName = objectId
					}
					caseCreated, err := uc.HandleCaseCreation(
						ctx,
						tx,
						config,
						caseName,
						continuousScreeningWithMatches,
					)
					if err != nil {
						return models.ContinuousScreeningWithMatches{}, err
					}
					caseUuid, err := uuid.Parse(caseCreated.Id)
					if err != nil {
						return models.ContinuousScreeningWithMatches{}, err
					}
					continuousScreeningWithMatches.CaseId = utils.Ptr(caseUuid)
				}

				return continuousScreeningWithMatches, nil
			}
			return models.ContinuousScreeningWithMatches{}, nil
		},
	)
	if err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	// The inserted matches come back with empty payload columns when offloaded; hydrate them from
	// blob storage (and sort) so the create response carries the full match data.
	if err := uc.hydrateContinuousScreening(ctx, &continuousScreening); err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	return continuousScreening, nil
}

type payloadObjectID struct {
	ObjectID string `json:"object_id"`
}

// From payload, extract the object ID which is a mandatory field
// Need this ID to retrieve the object, the ingestion doesn't return the object after ingestion
func extractObjectIDFromPayload(payload json.RawMessage) (string, error) {
	var objectID payloadObjectID
	if err := json.Unmarshal(payload, &objectID); err != nil {
		return "", err
	}
	return objectID.ObjectID, nil
}

// Based on data model field mapping, prepare the OpenSanctions Filters
// For each data model field defined with a follow the money property, put them in the OpenSanctions Filters
func prepareScreeningFilters(
	ingestedObject models.DataModelObject,
	dataModelMapping map[string]string,
) (models.OpenSanctionsFilter, error) {
	filters := models.OpenSanctionsFilter{}

	// Sort the keys to ensure deterministic order (since map iteration is randomized in Go)
	keys := make([]string, 0, len(dataModelMapping))
	for key := range dataModelMapping {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	// Iterate in sorted order
	for _, modelField := range keys {
		property := dataModelMapping[modelField]
		if value, ok := ingestedObject.Data[modelField]; ok {
			if s := stringRepresentation(value); s != "" {
				filters[property] = append(filters[property], stringRepresentation(value))
			}
		} else {
			return nil, errors.Newf("field %s not found in ingested object", modelField)
		}
	}

	return filters, nil
}

// Build the OpenSanctions Query
func prepareOpenSanctionsQuery(
	ingestedObject models.DataModelObject,
	dataModelEntityType string,
	dataModelMapping map[string]string,
	config models.ContinuousScreeningConfig,
	whitelistedEntityIds []string,
) (models.OpenSanctionsQuery, error) {
	screeningFilters, err := prepareScreeningFilters(ingestedObject, dataModelMapping)
	if err != nil {
		return models.OpenSanctionsQuery{}, err
	}

	return buildObjectQuery(
		[]models.OpenSanctionsCheckQuery{{Type: dataModelEntityType, Filters: screeningFilters}},
		config,
		whitelistedEntityIds,
	), nil
}

// buildObjectQuery builds the search of an organization's object among the lists. The initial screening and
// load more both use it, so they run the same search.
func buildObjectQuery(
	queries []models.OpenSanctionsCheckQuery,
	config models.ContinuousScreeningConfig,
	whitelistedEntityIds []string,
) models.OpenSanctionsQuery {
	return models.OpenSanctionsQuery{
		OrgConfig: models.OrganizationOpenSanctionsConfig{
			MatchThreshold: config.MatchThreshold,
			MatchLimit:     config.MatchLimit,
		},
		Config: models.ScreeningConfig{
			Datasets: config.Datasets,
			Filters:  config.Filters,
			Weights:  config.Weights,
		},
		Queries:              queries,
		WhitelistedEntityIds: whitelistedEntityIds,
		Explain:              true,
	}
}

// uniqueEntityIds returns the sorted, deduplicated union of the given entity ID lists.
func uniqueEntityIds(lists ...[]string) []string {
	set := make(map[string]struct{})
	for _, list := range lists {
		for _, id := range list {
			set[id] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// loadMoreExcludedEntityIds returns the OpenSanctions entity IDs of the matches already stored for the screening,
// so that a load more only returns matches not already stored.
func loadMoreExcludedEntityIds(continuousScreening models.ContinuousScreeningWithMatches) []string {
	return pure_utils.Map(continuousScreening.Matches, func(m models.ContinuousScreeningMatch) string {
		return m.OpenSanctionEntityId
	})
}

func getIngestedObjectInternalId(ingestedObject models.DataModelObject) (uuid.UUID, error) {
	if _, ok := ingestedObject.Metadata["id"]; !ok {
		return uuid.UUID{}, errors.New(
			"object internal id not found in ingested object",
		)
	}
	// From DB, the object internal id is stored as a [16]byte
	if id, ok := ingestedObject.Metadata["id"].([16]byte); ok {
		return uuid.UUID(id), nil
	}
	return uuid.UUID{}, errors.Newf(
		"unexpected type for object internal id: %T", ingestedObject.Metadata["id"])
}

func (uc *ContinuousScreeningUsecase) ListContinuousScreeningsForOrg(
	ctx context.Context,
	orgId uuid.UUID,
	paginationAndSorting models.PaginationAndSorting,
) ([]models.ContinuousScreeningWithMatches, error) {
	if err := uc.CheckFeatureAccess(ctx, orgId); err != nil {
		return nil, err
	}

	exec := uc.executorFactory.NewExecutor()
	monitorings, err := uc.repository.ListContinuousScreeningsForOrg(ctx, exec, orgId, paginationAndSorting)
	if err != nil {
		return nil, err
	}
	for _, monitoring := range monitorings {
		if err := uc.enforceSecurity.ReadContinuousScreeningHit(monitoring); err != nil {
			return nil, err
		}
	}

	if err := uc.hydrateContinuousScreenings(ctx, monitorings); err != nil {
		return nil, err
	}

	if err := uc.loadMatchComments(ctx, monitorings); err != nil {
		return nil, err
	}

	return monitorings, nil
}

func (uc *ContinuousScreeningUsecase) GetDataModelTableAndMapping(ctx context.Context,
	exec repositories.Executor, config models.ContinuousScreeningConfig, objectType string,
) (models.Table, models.ContinuousScreeningDataModelMapping, error) {
	// Get Data Model Table
	dataModel, err := uc.repository.GetDataModel(ctx, exec, config.OrgId, false, false)
	if err != nil {
		return models.Table{}, models.ContinuousScreeningDataModelMapping{}, err
	}
	table, ok := dataModel.Tables[objectType]
	if !ok {
		return models.Table{}, models.ContinuousScreeningDataModelMapping{},
			errors.Wrapf(models.BadParameterError, "table %s not found in data model", objectType)
	}

	// Check if data model table and fields are well configured for continuous screening and fetch the mapping
	mapping, err := buildDataModelMapping(table)
	if err != nil {
		return models.Table{}, models.ContinuousScreeningDataModelMapping{},
			errors.Wrap(models.BadParameterError, err.Error())
	}
	return table, mapping, nil
}

// Get the ingested object from the client DB and return the object and the internal ID
func (uc *ContinuousScreeningUsecase) GetIngestedObject(ctx context.Context,
	clientDbExec repositories.Executor, table models.Table, objectId string,
) (models.DataModelObject, uuid.UUID, error) {
	ingestedObjects, err := uc.ingestedDataReader.QueryIngestedObject(ctx, clientDbExec, table, objectId, "id", "valid_from")
	if err != nil {
		return models.DataModelObject{}, uuid.UUID{}, err
	}
	if len(ingestedObjects) == 0 {
		return models.DataModelObject{}, uuid.UUID{}, errors.Wrap(
			models.NotFoundError,
			fmt.Sprintf("object %s not found in ingested data", objectId),
		)
	}

	ingestedObject := ingestedObjects[0]
	ingestedObjectInternalId, err := getIngestedObjectInternalId(ingestedObject)
	if err != nil {
		return models.DataModelObject{}, uuid.UUID{}, err
	}
	return ingestedObject, ingestedObjectInternalId, nil
}

// searchWithRetry performs the screening query with retry logic
func (uc *ContinuousScreeningUsecase) searchWithRetry(
	ctx context.Context,
	providerName models.ScreeningProvider,
	query models.OpenSanctionsQuery,
) (models.ScreeningRawSearchResponseWithMatches, error) {
	var screeningResponse models.ScreeningRawSearchResponseWithMatches
	var err error
	err = retry.Do(
		func() error {
			screeningResponse, err = uc.screeningProvider.Search(ctx, providerName, query)
			return err
		},
		retry.Attempts(3),
		retry.LastErrorOnly(true),
		retry.Delay(100*time.Millisecond),
		retry.DelayType(retry.BackOffDelay),
		retry.Context(ctx),
	)
	return screeningResponse, err
}

// DoScreening performs screening for Marble objects against OpenSanction entities (Marble → OpenSanction direction)
// Used for object-triggered screenings (object added/updated)
func (uc *ContinuousScreeningUsecase) DoScreening(
	ctx context.Context,
	exec repositories.Executor,
	ingestedObject models.DataModelObject,
	mapping models.ContinuousScreeningDataModelMapping,
	config models.ContinuousScreeningConfig,
	objectType string,
	objectId string,
) (models.ScreeningWithMatches, error) {
	query, err := prepareOpenSanctionsQuery(ingestedObject, mapping.Entity, mapping.Properties, config, nil)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	return uc.doScreening(ctx, exec, query, config, objectType, objectId, nil, false)
}

// doScreening excludes the whitelisted entities plus extraExcludedIds. With requireAllExcluded, the search
// fails instead of sending a truncated exclude list.
func (uc *ContinuousScreeningUsecase) doScreening(
	ctx context.Context,
	exec repositories.Executor,
	query models.OpenSanctionsQuery,
	config models.ContinuousScreeningConfig,
	objectType string,
	objectId string,
	extraExcludedIds []string,
	requireAllExcluded bool,
) (models.ScreeningWithMatches, error) {
	// Get Whitelist element from DB and add it to the screening parameters
	whitelists, err := uc.repository.SearchScreeningMatchWhitelist(
		ctx,
		exec,
		config.OrgId,
		utils.Ptr(pure_utils.MarbleEntityIdBuilder(objectType, objectId)),
		nil,
	)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}
	whitelistEntityIds := pure_utils.Map(whitelists, func(whitelist models.ScreeningWhitelist) string {
		return whitelist.EntityId
	})

	query.WhitelistedEntityIds = whitelistEntityIds
	if len(extraExcludedIds) > 0 {
		query.WhitelistedEntityIds = uniqueEntityIds(whitelistEntityIds, extraExcludedIds)
	}
	query.RequireAllExcludedEntityIds = requireAllExcluded

	screeningResponse, err := uc.searchWithRetry(ctx, config.Provider, query)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}
	return screeningResponse.AdaptScreeningFromSearchResponse(query), nil
}

// doScreeningForEntity performs screening for OpenSanction entities against Marble data (OpenSanction → Marble direction).
// Used for dataset-triggered screenings (OpenSanction entity added/modified).
// It only returns customers monitored by the config, and excludes the whitelisted entities plus extraExcludedIds.
// With requireAllExcluded, the search fails instead of sending a truncated exclude list.
func (uc *ContinuousScreeningUsecase) doScreeningForEntity(
	ctx context.Context,
	exec repositories.Executor,
	entity models.OpenSanctionsDeltaFileEntity,
	config models.ContinuousScreeningConfig,
	orgId uuid.UUID,
	extraExcludedIds []string,
	requireAllExcluded bool,
) (models.ScreeningWithMatches, error) {
	// Fetch whitelist entries for the entity and all its referent (previous) IDs
	whitelists, err := uc.repository.SearchScreeningMatchWhitelistByIds(
		ctx,
		exec,
		orgId,
		nil,
		append(entity.Referents, entity.Id),
	)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}
	whitelistedEntityIds := make([]string, len(whitelists))
	for i, whitelist := range whitelists {
		whitelistedEntityIds[i] = whitelist.CounterpartyId
	}

	// Create the OpenSanction query to search Marble's custom dataset
	query := models.OpenSanctionsQuery{
		OrgConfig: models.OrganizationOpenSanctionsConfig{
			MatchThreshold: config.MatchThreshold,
			MatchLimit:     config.MatchLimit,
		},
		Config: models.ScreeningConfig{
			Weights: config.Weights,
		},
		Queries: []models.OpenSanctionsCheckQuery{
			{
				Type:    entity.Schema,
				Filters: entity.Properties,
			},
		},
		WhitelistedEntityIds:        whitelistedEntityIds,
		RequireAllExcludedEntityIds: requireAllExcluded,
		Scope:                       orgCustomDatasetName(orgId),
		Partition:                   true,
		ObjectTypes:                 config.ObjectTypes,
		Explain:                     true,
	}

	if len(extraExcludedIds) > 0 {
		query.WhitelistedEntityIds = uniqueEntityIds(whitelistedEntityIds, extraExcludedIds)
	}

	clientDbExec, err := uc.executorFactory.NewClientDbExecutor(ctx, orgId)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	screeningResponse, err := searchCustomersOfConfig(ctx, clientDbExec, uc.clientDbRepository, config.StableId, query,
		func(query models.OpenSanctionsQuery) (models.ScreeningRawSearchResponseWithMatches, error) {
			// The organization's own dataset is always searched with OpenSanctions, whatever the organization's provider.
			return uc.searchWithRetry(ctx, models.ScreeningProviderOpenSanctions, query)
		})
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}
	return screeningResponse.AdaptScreeningFromSearchResponse(query), nil
}

func (uc *ContinuousScreeningUsecase) HandleCaseCreation(
	ctx context.Context,
	tx repositories.Transaction,
	config models.ContinuousScreeningConfig,
	caseName string,
	continuousScreeningWithMatches models.ContinuousScreeningWithMatches,
) (models.Case, error) {
	newCase, err := uc.caseEditor.CreateCase(
		ctx,
		tx,
		pure_utils.PtrValueOrDefault(uc.enforceSecurity.UserId(), ""),
		models.CreateCaseAttributes{
			ContinuousScreeningIds: []uuid.UUID{continuousScreeningWithMatches.Id},
			OrganizationId:         config.OrgId,
			InboxId:                config.InboxId,
			Name:                   caseName,
			Type:                   models.CaseTypeContinuousScreening,
		},
		false,
	)
	if err != nil {
		return models.Case{}, errors.Wrap(err, "create case")
	}

	caseUuid, err := uuid.Parse(newCase.Id)
	if err != nil {
		return models.Case{}, errors.Wrap(err, "parse case UUID")
	}
	continuousScreeningWithMatches.CaseId = utils.Ptr(caseUuid)

	if err := uc.webhookEventsUsecase.CreateWebhookEvent(ctx, tx, models.WebhookEventCreate{
		OrganizationId: newCase.OrganizationId,
		EventContent: models.NewWebhookEventCaseCreatedFromContinuousScreening(
			continuousScreeningWithMatches,
		),
	}); err != nil {
		return models.Case{}, errors.Wrap(err, "send webhook event for case")
	}

	return newCase, nil
}

func (uc *ContinuousScreeningUsecase) DeleteContinuousScreeningObject(
	ctx context.Context,
	input models.DeleteContinuousScreeningObject,
) error {
	if err := uc.CheckFeatureAccess(ctx, uc.enforceSecurity.OrgId()); err != nil {
		return err
	}

	exec := uc.executorFactory.NewExecutor()

	var userId *uuid.UUID
	if uc.enforceSecurity.UserId() != nil {
		parsed, err := uuid.Parse(*uc.enforceSecurity.UserId())
		if err != nil {
			return err
		}
		userId = &parsed
	}
	var apiKeyId *uuid.UUID
	if uc.enforceSecurity.ApiKeyId() != nil {
		parsed, err := uuid.Parse(*uc.enforceSecurity.ApiKeyId())
		if err != nil {
			return err
		}
		apiKeyId = &parsed
	}
	orgId := uc.enforceSecurity.OrgId()

	// Check if the config exists and linked to the right organization
	config, err := uc.repository.GetContinuousScreeningConfigByStableId(ctx, exec, input.ConfigStableId)
	if err != nil {
		return err
	}
	if config.OrgId != orgId {
		return errors.Wrap(models.BadParameterError,
			"config not found for the organization")
	}

	err = uc.enforceSecurity.WriteContinuousScreeningObject(orgId)
	if err != nil {
		return err
	}
	var objectMonitoredInOtherConfigs bool
	err = uc.transactionFactory.TransactionInOrgSchema(ctx, orgId, func(tx repositories.Transaction) error {
		if err := uc.clientDbRepository.DeleteContinuousScreeningObject(ctx, tx, input); err != nil {
			return err
		}

		err := uc.clientDbRepository.InsertContinuousScreeningAudit(
			ctx,
			tx,
			models.CreateContinuousScreeningAudit{
				ObjectType:     input.ObjectType,
				ObjectId:       input.ObjectId,
				ConfigStableId: input.ConfigStableId,
				Action:         models.ContinuousScreeningAuditActionRemove,
				UserId:         userId,
				ApiKeyId:       apiKeyId,
			},
		)
		if err != nil {
			return err
		}

		// Check if the object is monitored in other configs
		// If yes, don't create the DELETE track
		monitoredObjects, err := uc.clientDbRepository.ListMonitoredObjectsByObjectIds(
			ctx,
			tx,
			input.ObjectType,
			[]string{input.ObjectId},
		)
		if err != nil {
			return err
		}
		objectMonitoredInOtherConfigs = len(monitoredObjects) > 0
		return nil
	})
	if err != nil {
		return err
	}

	if !objectMonitoredInOtherConfigs {
		err = uc.repository.CreateContinuousScreeningDeltaTrack(ctx, exec, models.CreateContinuousScreeningDeltaTrack{
			OrgId:            orgId,
			ObjectType:       input.ObjectType,
			ObjectId:         input.ObjectId,
			ObjectInternalId: nil,
			EntityId:         pure_utils.MarbleEntityIdBuilder(input.ObjectType, input.ObjectId),
			Operation:        models.DeltaTrackOperationDelete,
		})
		if err != nil {
			return err
		}
	}

	return nil
}

func (uc *ContinuousScreeningUsecase) ListMonitoredObjects(
	ctx context.Context,
	filters models.ListMonitoredObjectsFilters,
	pagination models.PaginationAndSorting,
) ([]models.ContinuousScreeningMonitoredObject, error) {
	orgId := uc.enforceSecurity.OrgId()
	if err := uc.CheckFeatureAccess(ctx, orgId); err != nil {
		return nil, err
	}

	// Since we fetch data from the client DB, we don't need to test the permission on
	// all objects fetched from the client DB.
	if err := uc.enforceSecurity.ReadContinuousScreeningObject(orgId); err != nil {
		return nil, err
	}

	clientDbExec, err := uc.executorFactory.NewClientDbExecutor(ctx, orgId)
	if err != nil {
		return nil, err
	}

	return uc.clientDbRepository.ListMonitoredObjects(ctx, clientDbExec, filters, pagination)
}
