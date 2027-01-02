package continuous_screening

import (
	"cmp"
	"context"
	"slices"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type monitoredObjectsReader interface {
	ListMonitoredObjectsByObjectIds(
		ctx context.Context,
		exec repositories.Executor,
		objectType string,
		objectIds []string,
	) ([]models.ContinuousScreeningMonitoredObject, error)
}

// searchCustomersOfConfig searches the organization's index and only returns the customers monitored by the
// config. The index holds the customers of all the configs of the organization and does not know which config
// monitors them, so the customers of other configs are removed after the search.
//
// They would otherwise take places in the match limit and hide customers of this config. So when some are
// removed, the search runs again without the entities already seen, until the limit is reached, a search
// returns no customer of another config, or no match is left out. Each new search excludes at least one more
// entity, so this ends.
func searchCustomersOfConfig(
	ctx context.Context,
	clientDbExec repositories.Executor,
	monitoredObjects monitoredObjectsReader,
	configStableId uuid.UUID,
	query models.OpenSanctionsQuery,
	search func(models.OpenSanctionsQuery) (models.ScreeningRawSearchResponseWithMatches, error),
) (models.ScreeningRawSearchResponseWithMatches, error) {
	limit := query.OrgConfig.MatchLimit

	// Keep the search input of the first search: the next ones only differ by their excluded entities.
	result, err := search(query)
	if err != nil {
		return models.ScreeningRawSearchResponseWithMatches{}, err
	}
	found := result.Matches
	result.Matches = nil

	for {
		kept, err := keepCustomersOfConfig(ctx, clientDbExec, monitoredObjects, configStableId, found)
		if err != nil {
			return models.ScreeningRawSearchResponseWithMatches{}, err
		}
		result.Matches = append(result.Matches, kept...)

		if len(kept) == len(found) || len(result.Matches) >= limit || !result.Partial {
			break
		}

		query.WhitelistedEntityIds = uniqueEntityIds(query.WhitelistedEntityIds,
			pure_utils.Map(found, func(m models.ScreeningMatch) string { return m.EntityId }))
		// A truncated exclude list would return the same customers again.
		query.RequireAllExcludedEntityIds = true

		response, err := search(query)
		if err != nil {
			return models.ScreeningRawSearchResponseWithMatches{}, err
		}
		found = response.Matches
		result.Partial = response.Partial
	}

	slices.SortStableFunc(result.Matches, func(a, b models.ScreeningMatch) int {
		return cmp.Compare(b.Score, a.Score)
	})
	if len(result.Matches) > limit {
		result.Matches = result.Matches[:limit]
		result.Partial = true
	}
	result.Count = len(result.Matches)
	result.InitialHasMatches = len(result.Matches) > 0

	return result, nil
}

func keepCustomersOfConfig(
	ctx context.Context,
	clientDbExec repositories.Executor,
	monitoredObjects monitoredObjectsReader,
	configStableId uuid.UUID,
	matches []models.ScreeningMatch,
) ([]models.ScreeningMatch, error) {
	customers := make([]*models.EntityNoteMetadata, len(matches))
	objectIdsByType := make(map[string][]string)
	for i, match := range matches {
		customers[i] = models.EntityNoteMetadataFromPayload(match.EntityId, match.Payload)
		if customer := customers[i]; customer != nil {
			objectIdsByType[customer.ObjectType] = append(objectIdsByType[customer.ObjectType], customer.ObjectId)
		}
	}

	monitored := make(map[models.EntityNoteMetadata]struct{})
	for objectType, objectIds := range objectIdsByType {
		objects, err := monitoredObjects.ListMonitoredObjectsByObjectIds(ctx, clientDbExec, objectType, objectIds)
		if err != nil {
			return nil, errors.Wrap(err, "failed to list the configs that monitor the matched customers")
		}
		for _, object := range objects {
			if object.ConfigStableId == configStableId {
				monitored[models.EntityNoteMetadata{ObjectType: object.ObjectType, ObjectId: object.ObjectId}] = struct{}{}
			}
		}
	}

	var kept []models.ScreeningMatch
	for i, match := range matches {
		if customers[i] == nil {
			// An extra match is better than a lost one.
			utils.LoggerFromContext(ctx).WarnContext(ctx,
				"Continuous Screening - matched entity has no customer metadata, cannot check that the config monitors it",
				"entity_id", match.EntityId)
			kept = append(kept, match)
			continue
		}
		if _, ok := monitored[*customers[i]]; ok {
			kept = append(kept, match)
		}
	}
	return kept, nil
}
