package continuous_screening

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

// checkQueriesFromSearchInput returns the searches (schema and properties) that a screening ran, read from
// its stored search input, which is the request body sent to Motiva.
//
// Queries with the same schema and properties are returned once: the LexisNexis provider sends one query per
// topic for each search, and would do it again for each of them.
func checkQueriesFromSearchInput(searchInput json.RawMessage) ([]models.OpenSanctionsCheckQuery, error) {
	if len(searchInput) == 0 {
		return nil, errors.Wrap(models.UnprocessableEntityError, "screening search input is empty")
	}

	var request struct {
		Queries map[string]models.OpenSanctionsCheckQuery `json:"queries"`
	}
	if err := json.Unmarshal(searchInput, &request); err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal screening search input")
	}
	if len(request.Queries) == 0 {
		return nil, errors.Wrap(models.UnprocessableEntityError, "screening search input holds no query")
	}

	queries := make([]models.OpenSanctionsCheckQuery, 0, len(request.Queries))
	seen := make(map[string]struct{}, len(request.Queries))
	for _, id := range slices.Sorted(maps.Keys(request.Queries)) {
		query := request.Queries[id]
		// Map keys are sorted when marshaled, so equal queries have the same key.
		key, err := json.Marshal(query)
		if err != nil {
			return nil, errors.Wrap(err, "failed to marshal screening query")
		}
		if _, ok := seen[string(key)]; ok {
			continue
		}
		seen[string(key)] = struct{}{}
		queries = append(queries, query)
	}

	return queries, nil
}

// buildObjectQuery builds the search of an organization's object among the lists (Marble → OpenSanctions
// direction). The initial screening and load more both use it, so they run the same search.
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

// whitelistedEntityIdsForObject returns the list entities whitelisted for an organization's object.
func (uc *ContinuousScreeningUsecase) whitelistedEntityIdsForObject(
	ctx context.Context,
	exec repositories.Executor,
	orgId uuid.UUID,
	objectType, objectId string,
) ([]string, error) {
	whitelists, err := uc.repository.SearchScreeningMatchWhitelist(
		ctx,
		exec,
		orgId,
		utils.Ptr(pure_utils.MarbleEntityIdBuilder(objectType, objectId)),
		nil,
	)
	if err != nil {
		return nil, err
	}

	return pure_utils.Map(whitelists, func(whitelist models.ScreeningWhitelist) string {
		return whitelist.EntityId
	}), nil
}

type whitelistByIdsRepository interface {
	SearchScreeningMatchWhitelistByIds(
		ctx context.Context,
		exec repositories.Executor,
		orgId uuid.UUID,
		counterpartyIds, entityIds []string,
	) ([]models.ScreeningWhitelist, error)
}

// buildDatasetUpdateQuery builds the search of a list entity among the organization's own data
// (OpenSanctions → Marble direction). The delta worker and load more both use it, so they run the same search.
func buildDatasetUpdateQuery(
	ctx context.Context,
	exec repositories.Executor,
	repository whitelistByIdsRepository,
	orgId uuid.UUID,
	config models.ContinuousScreeningConfig,
	entityId string,
	referents []string,
	queries []models.OpenSanctionsCheckQuery,
) (models.OpenSanctionsQuery, error) {
	// Fetch whitelist entries for the entity and all its referent (previous) IDs.
	// We then collect their CounterpartyId values and pass them as WhitelistedEntityIds
	// to exclude those counterparties from screening.
	whitelists, err := repository.SearchScreeningMatchWhitelistByIds(
		ctx,
		exec,
		orgId,
		nil,
		append(slices.Clone(referents), entityId),
	)
	if err != nil {
		return models.OpenSanctionsQuery{}, err
	}
	whitelistedEntityIds := make([]string, len(whitelists))
	for i, whitelist := range whitelists {
		whitelistedEntityIds[i] = whitelist.CounterpartyId
	}

	return models.OpenSanctionsQuery{
		OrgConfig: models.OrganizationOpenSanctionsConfig{
			MatchThreshold: config.MatchThreshold,
			MatchLimit:     config.MatchLimit,
		},
		Config: models.ScreeningConfig{
			Weights: config.Weights,
		},
		Queries:              queries,
		WhitelistedEntityIds: whitelistedEntityIds,
		Scope:                orgCustomDatasetName(orgId),
		Partition:            true,
		ObjectTypes:          config.ObjectTypes,
		Explain:              true,
	}, nil
}
