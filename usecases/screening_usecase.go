package usecases

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"slices"
	"strings"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/feature_access"
	"github.com/checkmarble/marble-backend/usecases/scenarios"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/hashicorp/go-set/v2"
)

type ScreeningEnforceSecurityScenario interface {
	UpdateScenario(models.Scenario) error
}

type ScreeningEnforceSecurityDecision interface {
	ReadDecision(models.Decision) error
}

type ScreeningEnforceSecurityCase interface {
	Permission(models.Permission) error
	ReadOrganization(uuid.UUID) error
	ReadOrUpdateCase(models.CaseMetadata, []uuid.UUID) error
}

type ScreeningEnforceSecurity interface {
	OrgId() uuid.UUID
	UserId() *string
	ReadWhitelist(context.Context) error
	WriteWhitelist(context.Context) error
	PerformFreeformSearch(context.Context) error
	ReadFreeformSearch(s models.FreeformSearch) error
	SaveFreeformSearch(s models.FreeformSearch) error
	SaveScreeningSearch() error
}

type ScreeningProvider interface {
	IsSelfHosted(ctx context.Context) bool
	GetCatalog(ctx context.Context, provider models.ScreeningProvider) (models.OpenSanctionsCatalog, error)
	GetLatestLocalDataset(context.Context) (models.OpenSanctionsDatasetFreshness, error)
	Search(context.Context, models.ScreeningProvider, models.OpenSanctionsQuery) (models.ScreeningRawSearchResponseWithMatches, error)
	EnrichMatch(ctx context.Context, providerName models.ScreeningProvider, match models.ScreeningMatch) ([]byte, error)
	IsConfigured(ctx context.Context, provider models.ScreeningProvider) (bool, error)
	FindAvailableFilters(ctx context.Context, providerName models.ScreeningProvider, feature models.ScreeningFeature) (dto.ScreeningAvailableFilters, error)
}

type ScreeningInboxReader interface {
	ListInboxes(
		ctx context.Context,
		exec repositories.Executor,
		organizationId uuid.UUID,
		withCaseCount bool,
	) ([]models.Inbox, error)
}

type ScreeningRepository interface {
	GetActiveScreeningForDecision(context.Context, repositories.Executor, string) (
		models.ScreeningWithMatches, error)
	ListScreeningsForDecision(ctx context.Context, exec repositories.Executor, decisionId string, initialOnly bool) (
		[]models.ScreeningWithMatches, error)
	GetScreening(context.Context, repositories.Executor, string) (models.ScreeningWithMatches, error)
	GetScreeningWithoutMatches(context.Context, repositories.Executor, string) (models.Screening, error)
	ArchiveScreening(context.Context, repositories.Executor, string) error
	InsertScreening(
		ctx context.Context,
		exec repositories.Executor,
		sc models.ScreeningWithMatches,
	) error
	UpdateScreeningStatus(ctx context.Context, exec repositories.Executor, id string,
		status models.ScreeningStatus) error

	ListScreeningMatches(ctx context.Context, exec repositories.Executor, screeningId string) (
		[]models.ScreeningMatch, error)
	GetScreeningMatch(ctx context.Context, exec repositories.Executor, matchId string) (models.ScreeningMatch, error)
	GetScreeningMatchForUpdate(ctx context.Context, exec repositories.Executor, matchId string) (models.ScreeningMatch, error)
	UpdateScreeningMatchStatus(ctx context.Context, exec repositories.Executor,
		match models.ScreeningMatch, update models.ScreeningMatchUpdate) (models.ScreeningMatch, error)
	ListScreeningCommentsByIds(ctx context.Context, exec repositories.Executor, ids []string) (
		[]models.ScreeningMatchComment, error)
	AddScreeningMatchComment(ctx context.Context, exec repositories.Executor,
		comment models.ScreeningMatchComment) (models.ScreeningMatchComment, error)
	SetScreeningMatchTentativeReview(ctx context.Context, exec repositories.Executor,
		comment models.ScreeningMatchComment) (models.ScreeningMatchComment, error)
	CreateScreeningFile(ctx context.Context, exec repositories.Executor,
		input models.ScreeningFileInput) (models.ScreeningFile, error)
	GetScreeningFile(ctx context.Context, exec repositories.Executor, matchId, fileId string) (models.ScreeningFile, error)
	ListScreeningFiles(ctx context.Context, exec repositories.Executor, matchId string) ([]models.ScreeningFile, error)
	CopyScreeningFiles(ctx context.Context, exec repositories.Executor,
		screeningId, newScreeningId string) error
	AddScreeningMatchWhitelist(ctx context.Context, exec repositories.Executor,
		orgId uuid.UUID, counterpartyId string, entityId string, reviewerId *models.UserId) error
	DeleteScreeningMatchWhitelist(ctx context.Context, exec repositories.Executor,
		orgId uuid.UUID, counterpartyId *string, entityId string, reviewerId *models.UserId) error
	SearchScreeningMatchWhitelist(ctx context.Context, exec repositories.Executor,
		orgId uuid.UUID, counterpartyId, entityId *string) ([]models.ScreeningWhitelist, error)
	UpdateScreeningMatchPayload(ctx context.Context, exec repositories.Executor,
		match models.ScreeningMatch, newPayload []byte) (models.ScreeningMatch, error)
	SetScreeningMatchEnriched(ctx context.Context, exec repositories.Executor,
		matchId string) (models.ScreeningMatch, error)

	InsertFreeformSearch(
		ctx context.Context,
		exec repositories.Executor,
		h models.FreeformSearch,
	) error
	ListFreeformSearches(
		ctx context.Context,
		exec repositories.Executor,
		filters models.ScreeningFreeformSearchFilters,
		pagination models.PaginationAndSorting,
	) ([]models.FreeformSearch, error)
	GetFreeformSearch(
		ctx context.Context,
		exec repositories.Executor,
		id uuid.UUID,
	) (models.FreeformSearch, error)
	SaveFreeformSearchResult(
		ctx context.Context,
		exec repositories.Executor,
		id uuid.UUID,
		result []json.RawMessage,
	) error
}

type ScreeningUsecaseExternalRepository interface {
	CreateCaseEvent(
		ctx context.Context,
		exec repositories.Executor,
		createCaseEventAttributes models.CreateCaseEventAttributes,
	) (models.CaseEvent, error)
	CreateCaseContributor(ctx context.Context, exec repositories.Executor, caseId, userId string) error
	DecisionsById(ctx context.Context, exec repositories.Executor, decisionIds []string) ([]models.Decision, error)
}

type ScreeningOrganizationRepository interface {
	GetOrganizationById(ctx context.Context, exec repositories.Executor, organizationId uuid.UUID) (models.Organization, error)
}

type ScreeningCaseUsecase interface {
	PerformCaseActionSideEffects(ctx context.Context, tx repositories.Transaction, c models.Case) error
}

type ScreeningUsecase struct {
	enforceSecurityScenario ScreeningEnforceSecurityScenario
	enforceSecurityDecision ScreeningEnforceSecurityDecision
	enforceSecurityCase     ScreeningEnforceSecurityCase
	enforceSecurity         ScreeningEnforceSecurity
	featureAccessReader     feature_access.FeatureAccessReader

	caseUsecase               ScreeningCaseUsecase
	organizationRepository    ScreeningOrganizationRepository
	externalRepository        ScreeningUsecaseExternalRepository
	screeningConfigRepository ScreeningConfigRepository
	taskQueueRepository       repositories.TaskQueueRepository
	repository                ScreeningRepository

	inboxReader           ScreeningInboxReader
	scenarioFetcher       scenarios.ScenarioFetcher
	openSanctionsProvider ScreeningProvider
	blobBucketUrl         string
	blobRepository        repositories.BlobRepository
	offloadedReader       repositories.OffloadedReadWriter

	executorFactory    executor_factory.ExecutorFactory
	transactionFactory executor_factory.TransactionFactory
}

func (uc ScreeningUsecase) CheckDatasetFreshness(ctx context.Context) (models.OpenSanctionsDatasetFreshness, error) {
	return uc.openSanctionsProvider.GetLatestLocalDataset(ctx)
}

func (uc ScreeningUsecase) GetDatasetCatalog(ctx context.Context) (models.OpenSanctionsCatalog, error) {
	return uc.openSanctionsProvider.GetCatalog(ctx, models.ScreeningProviderOpenSanctions) // TODO: only opensanctions uses the catalog so far
}

func (uc ScreeningUsecase) GetScreening(ctx context.Context, id string) (models.ScreeningWithMatches, error) {
	sc, err := uc.repository.GetScreening(ctx, uc.executorFactory.NewExecutor(), id)
	if err != nil {
		return models.ScreeningWithMatches{},
			errors.Wrap(err, "could not retrieve screening")
	}

	decisions, err := uc.externalRepository.DecisionsById(ctx, uc.executorFactory.NewExecutor(), []string{sc.DecisionId})
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}
	if len(decisions) == 0 {
		return models.ScreeningWithMatches{},
			errors.WithDetail(models.NotFoundError, "requested decision does not exist")
	}

	if decisions[0].Case == nil {
		if err := uc.enforceSecurityDecision.ReadDecision(decisions[0]); err != nil {
			return models.ScreeningWithMatches{}, err
		}
	} else {
		if _, err = uc.enforceCanReadOrUpdateCase(ctx, decisions[0].DecisionId.String()); err != nil {
			return models.ScreeningWithMatches{}, err
		}
	}

	if err := uc.hydrateAndSortMatches(ctx, sc.OrgId, sc.Matches); err != nil {
		return models.ScreeningWithMatches{}, err
	}

	return sc, nil
}

// hydrateAndSortMatches loads offloaded match payloads from blob storage (for matches whose DB
// payload column is empty) and sorts the matches by status, then by descending score. The score
// lives inside the payload, so the sort must happen after hydration rather than in SQL.
func (uc ScreeningUsecase) hydrateAndSortMatches(ctx context.Context, orgId uuid.UUID,
	matches []models.ScreeningMatch,
) error {
	if err := uc.offloadedReader.HydrateScreeningMatches(ctx, []models.ScreeningWithMatches{
		{Screening: models.Screening{OrgId: orgId}, Matches: matches},
	}); err != nil {
		return errors.Wrap(err, "failed to hydrate screening matches")
	}

	slices.SortStableFunc(matches, func(a, b models.ScreeningMatch) int {
		// Status drives the primary grouping.
		if n := cmp.Compare(screeningMatchStatusRank(a.Status), screeningMatchStatusRank(b.Status)); n != 0 {
			return n
		}
		return cmp.Compare(b.GetScoreFromPayload(), a.GetScoreFromPayload())
	})

	return nil
}

// screeningMatchStatusRank mirrors the status ordering previously expressed in SQL
// (array['confirmed_hit', 'pending', 'no_hit', 'skipped']).
func screeningMatchStatusRank(s models.ScreeningMatchStatus) int {
	switch s {
	case models.ScreeningMatchStatusConfirmedHit:
		return 0
	case models.ScreeningMatchStatusPending:
		return 1
	case models.ScreeningMatchStatusNoHit:
		return 2
	case models.ScreeningMatchStatusSkipped:
		return 3
	default:
		return 4
	}
}

func (uc ScreeningUsecase) GetAvailableFilters(ctx context.Context, feature models.ScreeningFeature) (dto.ScreeningAvailableFilters, error) {
	org, err := uc.organizationRepository.GetOrganizationById(ctx, uc.executorFactory.NewExecutor(), uc.enforceSecurity.OrgId())
	if err != nil {
		return dto.ScreeningAvailableFilters{}, err
	}

	providerName := org.GetScreeningProviderFor(feature)

	if providerName == models.ScreeningProviderOpenSanctions {
		upstreamCatalog, err := uc.GetDatasetCatalog(ctx)
		if err != nil {
			return dto.ScreeningAvailableFilters{}, err
		}

		catalog := dto.AdaptOpenSanctionsCatalog(upstreamCatalog)

		sanctionsDatasets := []dto.ScreeningAvailableFiltersItem{}
		pepDatasets := []dto.ScreeningAvailableFiltersItem{}
		mediaDatasets := []dto.ScreeningAvailableFiltersItem{}
		otherDatasets := []dto.ScreeningAvailableFiltersItem{}
		customDatasets := []dto.ScreeningAvailableFiltersItem{}

		for _, s := range catalog.Sections {
			for _, d := range s.Datasets {
				if d.Name == "lexisnexis" {
					continue
				}

				switch d.Tag {
				case "sanctions":
					sanctionsDatasets = append(sanctionsDatasets, dto.ScreeningAvailableFiltersItem{Section: s.Name, Name: d.Name, Title: d.Title})
				case "peps":
					pepDatasets = append(pepDatasets, dto.ScreeningAvailableFiltersItem{Section: s.Name, Name: d.Name, Title: d.Title})
				case "adverse-media":
					mediaDatasets = append(mediaDatasets, dto.ScreeningAvailableFiltersItem{Section: s.Name, Name: d.Name, Title: d.Title})
				default:
					switch strings.HasPrefix(d.Name, models.CustomCatalogPrefix) {
					case true:
						customDatasets = append(customDatasets, dto.ScreeningAvailableFiltersItem{Section: "Custom", Name: d.Name, Title: d.Title})
					case false:
						otherDatasets = append(otherDatasets, dto.ScreeningAvailableFiltersItem{Section: s.Name, Name: d.Name, Title: d.Title})
					}
				}
			}
		}

		filters := dto.ScreeningAvailableFilters{
			Provider: models.ScreeningProviderOpenSanctions,
			Sections: dto.ScreeningAvailableFiltersSections{
				Sanctions: dto.ScreeningAvailableFiltersSection{
					Datasets: sanctionsDatasets,
				},
				Peps: dto.ScreeningAvailableFiltersSection{
					Datasets: pepDatasets,
				},
				AdverseMedia: dto.ScreeningAvailableFiltersSection{
					Datasets: mediaDatasets,
				},
				Other: dto.ScreeningAvailableFiltersSection{
					Datasets: otherDatasets,
				},
				Custom: dto.ScreeningAvailableFiltersSection{
					Datasets: customDatasets,
				},
			},
		}

		return filters, nil
	}

	if providerName == models.ScreeningProviderLexisNexis {
		filters, err := uc.openSanctionsProvider.FindAvailableFilters(ctx, models.ScreeningProviderLexisNexis, feature)
		if err != nil {
			return dto.ScreeningAvailableFilters{}, err
		}

		return filters, nil

	}

	return dto.ScreeningAvailableFilters{}, nil
}

func (uc ScreeningUsecase) ListScreenings(ctx context.Context, decisionId string,
	initialOnly bool,
) ([]models.ScreeningWithMatches, error) {
	exec := uc.executorFactory.NewExecutor()
	decisions, err := uc.externalRepository.DecisionsById(ctx, exec, []string{decisionId})
	if err != nil {
		return nil, err
	}
	if len(decisions) == 0 {
		return nil, errors.WithDetail(models.NotFoundError, "requested decision does not exist")
	}
	if err := uc.enforceSecurityCase.ReadOrganization(decisions[0].OrganizationId); err != nil {
		return nil, errors.WithDetail(err, "requested decision does not exist")
	}

	if decisions[0].Case == nil {
		if err := uc.enforceSecurityDecision.ReadDecision(decisions[0]); err != nil {
			return nil, err
		}
	} else {
		if _, err = uc.enforceCanReadOrUpdateCase(ctx, decisions[0].DecisionId.String()); err != nil {
			return nil, err
		}
	}

	scs, err := uc.repository.ListScreeningsForDecision(ctx, exec,
		decisions[0].DecisionId.String(), initialOnly)
	if err != nil {
		return nil, err
	}

	matchIds := set.New[string](0)
	matchIdToMatch := make(map[string]*models.ScreeningMatch)

	for sidx, sc := range scs {
		for midx, match := range sc.Matches {
			matchIds.Insert(match.Id)
			matchIdToMatch[match.Id] = &scs[sidx].Matches[midx]
		}
	}

	comments, err := uc.repository.ListScreeningCommentsByIds(ctx, exec, matchIds.Slice())
	if err != nil {
		return nil, err
	}

	for _, comment := range comments {
		if _, ok := matchIdToMatch[comment.MatchId]; ok {
			matchIdToMatch[comment.MatchId].Comments = append(matchIdToMatch[comment.MatchId].Comments, comment)
		}
	}

	for sidx := range scs {
		if err := uc.hydrateAndSortMatches(ctx, scs[sidx].OrgId, scs[sidx].Matches); err != nil {
			return nil, err
		}
	}

	return scs, nil
}

func (uc ScreeningUsecase) Execute(
	ctx context.Context,
	orgId uuid.UUID,
	query models.OpenSanctionsQuery,
) (models.ScreeningWithMatches, error) {
	org, err := uc.organizationRepository.GetOrganizationById(ctx,
		uc.executorFactory.NewExecutor(), orgId)
	if err != nil {
		return models.ScreeningWithMatches{},
			errors.Wrap(err, "could not retrieve organization")
	}

	query.OrgConfig = org.OpenSanctionsConfig

	matches, err := uc.openSanctionsProvider.Search(ctx, query.Config.Provider, query)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	return matches.AdaptScreeningFromSearchResponse(query), nil
}

func (uc ScreeningUsecase) Refine(ctx context.Context, refine models.ScreeningRefineRequest,
	requestedBy *models.UserId,
) (models.ScreeningWithMatches, error) {
	decision, sc, err := uc.enforceCanRefineScreening(ctx, refine.ScreeningId)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	scc, err := uc.screeningConfigRepository.GetScreeningConfig(ctx,
		uc.executorFactory.NewExecutor(), decision.ScenarioIterationId.String(), sc.ScreeningConfigId)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	counterpartyIdentifier := getScreeningCounterpartyIdentifier(sc)
	whitelist, err := uc.getWhitelistFromScreening(ctx, uc.executorFactory.NewExecutor(),
		decision.OrganizationId, counterpartyIdentifier)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	query := models.OpenSanctionsQuery{
		IsRefinement:         true,
		OrgConfig:            sc.OrgConfig,
		Config:               scc,
		Queries:              models.AdaptRefineRequestToMatchable(refine),
		WhitelistedEntityIds: whitelist,
	}

	screening, err := uc.Execute(ctx, decision.OrganizationId, query)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}
	screening = models.MergeScreeningExecWithDefaults(decision.DecisionId,
		decision.OrganizationId, counterpartyIdentifier)(screening)

	var requester *string

	if requestedBy != nil {
		requester = utils.Ptr(string(*requestedBy))
	}

	screening.IsManual = true
	screening.RequestedBy = requester

	screening, err = executor_factory.TransactionReturnValue(ctx, uc.transactionFactory, func(
		tx repositories.Transaction,
	) (models.ScreeningWithMatches, error) {
		oldScreening, err := uc.repository.GetActiveScreeningForDecision(ctx, tx, sc.Id)
		if err != nil {
			return models.ScreeningWithMatches{}, err
		}

		if err := uc.repository.ArchiveScreening(ctx, tx, sc.Id); err != nil {
			return models.ScreeningWithMatches{}, err
		}

		screeningToInsert := screening
		screeningToInsert.Matches, err = uc.offloadedReader.OffloadScreeningMatches(ctx, screening)
		if err != nil {
			return models.ScreeningWithMatches{}, errors.Wrap(err,
				"could not offload screening match payloads")
		}

		if err = uc.repository.InsertScreening(ctx, tx, screeningToInsert); err != nil {
			return models.ScreeningWithMatches{}, err
		}

		if uc.openSanctionsProvider.IsSelfHosted(ctx) {
			if err := uc.taskQueueRepository.EnqueueMatchEnrichmentTask(ctx,
				tx, decision.OrganizationId, screening.Id); err != nil {
				utils.LogAndReportSentryError(ctx, errors.Wrap(err,
					"could not enqueue screening for refinement"))
			}
		}

		if err := uc.repository.CopyScreeningFiles(ctx, tx, oldScreening.Id, screening.Id); err != nil {
			return screening, errors.Wrap(err,
				"could not copy screening uploaded files for refinement")
		}

		return screening, err
	})
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	return screening, nil
}

func (uc ScreeningUsecase) Search(ctx context.Context, refine models.ScreeningRefineRequest) (models.ScreeningWithMatches, error) {
	decision, sc, err := uc.enforceCanRefineScreening(ctx, refine.ScreeningId)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	scc, err := uc.screeningConfigRepository.GetScreeningConfig(ctx,
		uc.executorFactory.NewExecutor(), decision.ScenarioIterationId.String(), sc.ScreeningConfigId)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	whitelist, err := uc.getWhitelistFromScreening(ctx, uc.executorFactory.NewExecutor(),
		decision.OrganizationId, getScreeningCounterpartyIdentifier(sc))
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	query := models.OpenSanctionsQuery{
		IsRefinement:         true,
		OrgConfig:            sc.OrgConfig,
		Config:               scc,
		Queries:              models.AdaptRefineRequestToMatchable(refine),
		WhitelistedEntityIds: whitelist,
	}

	screening, err := uc.Execute(ctx, decision.OrganizationId, query)
	if err != nil {
		return models.ScreeningWithMatches{}, err
	}

	return screening, nil
}

func (uc ScreeningUsecase) FreeformSearch(
	ctx context.Context,
	orgId uuid.UUID,
	config models.FreeformSearchConfig,
	searchQuery models.ScreeningRefineRequest,
) (uuid.UUID, models.ScreeningWithMatches, error) {
	exec := uc.executorFactory.NewExecutor()

	features, err := uc.featureAccessReader.GetOrganizationFeatureAccess(ctx, orgId, nil)
	if err != nil {
		return uuid.Nil, models.ScreeningWithMatches{}, err
	}

	if !features.Sanctions.IsAllowed() && !features.ContinuousScreening.IsAllowed() {
		return uuid.Nil, models.ScreeningWithMatches{}, models.ForbiddenError
	}
	if features.Sanctions == models.MissingConfiguration {
		return uuid.Nil, models.ScreeningWithMatches{}, models.MissingRequirementError{
			Requirement: models.REQUIREMENT_OPEN_SANCTIONS,
			Reason:      models.REQUIREMENT_REASON_MISSING_CONFIGURATION,
			Err:         errors.New("screening provider not configured"),
		}
	}

	if err := uc.enforceSecurity.PerformFreeformSearch(ctx); err != nil {
		return uuid.Nil, models.ScreeningWithMatches{}, err
	}

	org, err := uc.organizationRepository.GetOrganizationById(ctx,
		uc.executorFactory.NewExecutor(), orgId)
	if err != nil {
		return uuid.Nil, models.ScreeningWithMatches{},
			errors.Wrap(err, "could not retrieve organization")
	}

	config.Provider = org.GetScreeningProviderFor(models.ScreeningFeatureManualSearch)

	query := freeformSearchToOpenSanctionsQuery(config, searchQuery)

	screening, err := uc.Execute(ctx, orgId, query)
	if err != nil {
		return uuid.Nil, models.ScreeningWithMatches{}, err
	}
	searchId, err := uc.persistFreeformSearch(ctx, exec, orgId, config, searchQuery, screening)
	if err != nil {
		return uuid.Nil, models.ScreeningWithMatches{}, err
	}

	return searchId, screening, nil
}

func freeformSearchToOpenSanctionsQuery(c models.FreeformSearchConfig, q models.ScreeningRefineRequest) models.OpenSanctionsQuery {
	// Leave LimitOverride nil for an unset limit so the provider falls back to the org default
	// instead of forcing an explicit limit of 0.
	var limitOverride *int
	if c.Limit > 0 {
		limitOverride = &c.Limit
	}

	return models.OpenSanctionsQuery{
		IsRefinement: false,
		Config: models.ScreeningConfig{
			Filters:   c.Filters,
			Threshold: c.Threshold,
			Provider:  c.Provider,
		},
		Queries:       models.AdaptRefineRequestToMatchable(q),
		LimitOverride: limitOverride,
	}
}

func (uc ScreeningUsecase) persistFreeformSearch(
	ctx context.Context,
	exec repositories.Executor,
	orgId uuid.UUID,
	config models.FreeformSearchConfig,
	refine models.ScreeningRefineRequest,
	screening models.ScreeningWithMatches,
) (uuid.UUID, error) {
	var (
		userId   *uuid.UUID
		apiKeyId *uuid.UUID
	)
	if creds, ok := utils.CredentialsFromCtx(ctx); ok {
		if id := string(creds.ActorIdentity.UserId); id != "" {
			if parsed, err := uuid.Parse(id); err == nil {
				userId = &parsed
			}
		}
		if creds.ActorIdentity.ApiKeyId != "" {
			if parsed, err := uuid.Parse(creds.ActorIdentity.ApiKeyId); err == nil {
				apiKeyId = &parsed
			}
		}
	}

	resultHash := hashFreeformSearchResult(screening.Matches)

	row := models.FreeformSearch{
		Id:           pure_utils.NewId(),
		OrgId:        orgId,
		UserId:       userId,
		ApiKeyId:     apiKeyId,
		Provider:     config.Provider,
		SearchInput:  refine,
		SearchConfig: config,
		ResultHash:   resultHash,
		NbHits:       screening.NumberOfMatches,
	}

	if err := uc.repository.InsertFreeformSearch(ctx, exec, row); err != nil {
		return uuid.Nil, errors.Wrap(err, "could not persist freeform search")
	}

	return row.Id, nil
}

// hashFreeformSearchResult computes a stable hash over the set of entity ids matched by a freeform
// search. Ids are deduplicated and sorted so the hash depends only on which entities matched, not
// on their order or on volatile payload metadata (scores, dataset crawl timestamps). It is used to
// verify that re-running a stored search produces the same set of matches before saving them.
func hashFreeformSearchResult(matches []models.ScreeningMatch) []byte {
	entityIds := pure_utils.Map(matches, func(m models.ScreeningMatch) string {
		return m.EntityId
	})
	slices.Sort(entityIds)
	entityIds = slices.Compact(entityIds)

	h := sha256.New()
	for _, id := range entityIds {
		h.Write([]byte(id))
		h.Write([]byte{0}) // separator to avoid ambiguity between concatenated ids
	}

	return h.Sum(nil)
}

// SaveFreeformSearch re-runs a previously performed freeform search with its stored input and
// config, verifies that the results still hash to the same value, then persists the results. The
// frontend only provides the search id: it cannot control what is saved. Only the actor who
// performed the search may save it.
func (uc ScreeningUsecase) SaveFreeformSearch(ctx context.Context, id uuid.UUID) error {
	exec := uc.executorFactory.NewExecutor()

	search, err := uc.repository.GetFreeformSearch(ctx, exec, id)
	if err != nil {
		return err
	}

	if search.IsSaved {
		return nil
	}

	if err := uc.enforceSecurity.SaveFreeformSearch(search); err != nil {
		return err
	}

	query := freeformSearchToOpenSanctionsQuery(search.SearchConfig, search.SearchInput)

	screening, err := uc.Execute(ctx, search.OrgId, query)
	if err != nil {
		return err
	}

	resultHash := hashFreeformSearchResult(screening.Matches)

	if !bytes.Equal(resultHash, search.ResultHash) {
		return errors.WithDetail(models.ConflictError,
			"the search results have changed since the search was performed, it cannot be saved")
	}

	result := pure_utils.Map(screening.Matches, func(m models.ScreeningMatch) json.RawMessage {
		return m.Payload
	})

	toStore, err := uc.offloadedReader.OffloadFreeformSearchResult(ctx, search.OrgId, id, result)
	if err != nil {
		return errors.Wrap(err, "could not offload freeform search result")
	}

	if err := uc.repository.SaveFreeformSearchResult(ctx, exec, id, toStore); err != nil {
		return errors.Wrap(err, "could not save freeform search result")
	}

	return nil
}

func (uc ScreeningUsecase) GetFreeformSearch(ctx context.Context, id uuid.UUID) (models.FreeformSearch, error) {
	search, err := uc.repository.GetFreeformSearch(ctx, uc.executorFactory.NewExecutor(), id)
	if err != nil {
		return models.FreeformSearch{}, err
	}

	if err := uc.enforceSecurity.ReadFreeformSearch(search); err != nil {
		return models.FreeformSearch{}, err
	}

	if err := uc.offloadedReader.HydrateFreeformSearchResult(ctx, &search); err != nil {
		return models.FreeformSearch{}, err
	}

	return search, nil
}

func (uc ScreeningUsecase) UpdateMatchStatus(
	ctx context.Context,
	update models.ScreeningMatchUpdate,
) (models.ScreeningMatch, error) {
	data, err := uc.enforceCanReadOrUpdateScreeningMatch(ctx, update.MatchId)
	if err != nil {
		return models.ScreeningMatch{}, err
	}

	if update.Status != models.ScreeningMatchStatusConfirmedHit &&
		update.Status != models.ScreeningMatchStatusNoHit {
		return data.match, errors.Wrap(models.BadParameterError,
			"invalid status received for screening match, should be 'confirmed_hit' or 'no_hit'")
	}

	if !data.sanction.Status.IsReviewable() {
		return data.match, errors.WithDetail(models.UnprocessableEntityError,
			"this sanction is not pending review")
	}

	if data.match.Status != models.ScreeningMatchStatusPending {
		return data.match, errors.WithDetail(models.UnprocessableEntityError, "this match is not pending review")
	}

	var updatedMatch models.ScreeningMatch
	err = uc.transactionFactory.Transaction(
		ctx,
		func(tx repositories.Transaction) error {
			allMatches, err := uc.repository.ListScreeningMatches(ctx, tx, data.sanction.Id)
			if err != nil {
				return err
			}
			pendingMatchesExcludingThis := utils.Filter(allMatches, func(m models.ScreeningMatch) bool {
				return m.Id != data.match.Id && m.Status == models.ScreeningMatchStatusPending
			})

			updatedMatch, err = uc.repository.UpdateScreeningMatchStatus(ctx, tx, data.match, update)
			if err != nil {
				return err
			}

			if update.Comment != nil {
				comment, err := uc.MatchAddComment(ctx, data.match.Id, *update.Comment)
				if err != nil {
					return errors.Wrap(err, "could not add comment while updating match status")
				}

				// For now, there can be only one comment, added while reviewing, so we can directly add it.
				updatedMatch.Comments = []models.ScreeningMatchComment{comment}
			}

			if data.decision.Case != nil {
				if err := uc.caseUsecase.PerformCaseActionSideEffects(ctx, tx, *data.decision.Case); err != nil {
					return err
				}
			}

			// If the match is confirmed, all other pending matches should be set to "skipped" and the screening to "confirmed_hit"
			if update.Status == models.ScreeningMatchStatusConfirmedHit {
				for _, m := range pendingMatchesExcludingThis {
					_, err = uc.repository.UpdateScreeningMatchStatus(ctx, tx, m, models.ScreeningMatchUpdate{
						MatchId:    m.Id,
						Status:     models.ScreeningMatchStatusSkipped,
						ReviewerId: update.ReviewerId,
					})
					if err != nil {
						return err
					}

				}

				err = uc.repository.UpdateScreeningStatus(ctx, tx, data.sanction.Id, models.ScreeningStatusConfirmedHit)
				if err != nil {
					return err
				}

				if data.decision.Case != nil {
					var reviewerId *string

					if update.ReviewerId != nil && len(*update.ReviewerId) > 0 {
						reviewerId = utils.Ptr(string(*update.ReviewerId))
					}

					_, err = uc.externalRepository.CreateCaseEvent(ctx, tx, models.CreateCaseEventAttributes{
						OrgId:        data.decision.OrganizationId,
						CaseId:       data.decision.Case.Id,
						UserId:       reviewerId,
						EventType:    models.ScreeningReviewed,
						ResourceId:   utils.Ptr(data.decision.DecisionId.String()),
						ResourceType: utils.Ptr(models.DecisionResourceType),
						NewValue:     utils.Ptr(models.ScreeningMatchStatusConfirmedHit.String()),
					})
					if err != nil {
						return err
					}
				}
			}

			// else, if it is the last match pending and it is not a hit, the screening should be set to "no_hit"
			if !data.sanction.Partial && update.Status == models.ScreeningMatchStatusNoHit && len(pendingMatchesExcludingThis) == 0 {
				err = uc.repository.UpdateScreeningStatus(ctx, tx,
					data.sanction.Id, models.ScreeningStatusNoHit)
				if err != nil {
					return err
				}

				if data.decision.Case != nil {
					var reviewerId *string

					if update.ReviewerId != nil && len(*update.ReviewerId) > 0 {
						reviewerId = utils.Ptr(string(*update.ReviewerId))
					}

					_, err = uc.externalRepository.CreateCaseEvent(ctx, tx, models.CreateCaseEventAttributes{
						OrgId:        data.decision.OrganizationId,
						CaseId:       data.decision.Case.Id,
						UserId:       reviewerId,
						EventType:    models.ScreeningReviewed,
						ResourceId:   utils.Ptr(data.decision.DecisionId.String()),
						ResourceType: utils.Ptr(models.DecisionResourceType),
						NewValue:     utils.Ptr(models.ScreeningMatchStatusNoHit.String()),
					})
					if err != nil {
						return err
					}
				}
			}

			if update.Status == models.ScreeningMatchStatusNoHit && update.Whitelist &&
				data.sanction.UniqueCounterpartyIdentifier != nil {
				if err := uc.CreateWhitelist(ctx, tx,
					data.decision.OrganizationId,
					*data.sanction.UniqueCounterpartyIdentifier,
					data.match.EntityId, update.ReviewerId); err != nil {
					return errors.Wrap(err, "could not whitelist match")
				}
			}

			return nil
		},
	)
	if err != nil {
		return models.ScreeningMatch{}, err
	}

	matches := []models.ScreeningMatch{updatedMatch}
	if err := uc.hydrateAndSortMatches(ctx, data.decision.OrganizationId, matches); err != nil {
		return models.ScreeningMatch{}, err
	}
	return matches[0], nil
}

func (uc ScreeningUsecase) CreateWhitelist(ctx context.Context, exec repositories.Executor,
	orgId uuid.UUID, counterpartyId, entityId string, reviewerId *models.UserId,
) error {
	if err := uc.enforceSecurity.WriteWhitelist(ctx); err != nil {
		return err
	}

	if exec == nil {
		exec = uc.executorFactory.NewExecutor()
	}

	if err := uc.repository.AddScreeningMatchWhitelist(ctx, exec, orgId, counterpartyId, entityId, reviewerId); err != nil {
		return err
	}

	return nil
}

func (uc ScreeningUsecase) DeleteWhitelist(ctx context.Context, exec repositories.Executor,
	orgId uuid.UUID, counterpartyId *string, entityId string, reviewerId *models.UserId,
) error {
	if err := uc.enforceSecurity.WriteWhitelist(ctx); err != nil {
		return err
	}

	if exec == nil {
		exec = uc.executorFactory.NewExecutor()
	}

	if err := uc.repository.DeleteScreeningMatchWhitelist(ctx, exec, orgId, counterpartyId, entityId, reviewerId); err != nil {
		return err
	}

	return nil
}

func (uc ScreeningUsecase) SearchWhitelist(ctx context.Context, exec repositories.Executor,
	orgId uuid.UUID, counterpartyId, entityId *string, reviewerId *models.UserId,
) ([]models.ScreeningWhitelist, error) {
	if err := uc.enforceSecurity.ReadWhitelist(ctx); err != nil {
		return nil, err
	}

	if exec == nil {
		exec = uc.executorFactory.NewExecutor()
	}

	whitelists, err := uc.repository.SearchScreeningMatchWhitelist(ctx, exec, orgId, counterpartyId, entityId)
	if err != nil {
		return nil, err
	}

	return whitelists, nil
}

func (uc ScreeningUsecase) MatchAddComment(ctx context.Context, matchId string,
	comment models.ScreeningMatchComment,
) (models.ScreeningMatchComment, error) {
	data, err := uc.enforceCanReadOrUpdateScreeningMatch(ctx, matchId)
	if err != nil {
		return models.ScreeningMatchComment{}, err
	}

	userId := uc.enforceSecurity.UserId()
	if userId == nil {
		return models.ScreeningMatchComment{}, errors.Wrap(models.ForbiddenError, "a comment needs an authenticated user")
	}

	comment.CommenterId = models.UserId(*userId)

	if comment.TentativeReview == nil {
		return uc.repository.AddScreeningMatchComment(ctx, uc.executorFactory.NewExecutor(), comment)
	}

	if err := comment.TentativeReview.Validate(); err != nil {
		return models.ScreeningMatchComment{}, err
	}

	if data.decision.Case == nil {
		return models.ScreeningMatchComment{}, errors.WithDetail(models.UnprocessableEntityError,
			"this screening is not attached to a case")
	}

	if !data.sanction.Status.IsReviewable() {
		return models.ScreeningMatchComment{}, errors.WithDetail(models.UnprocessableEntityError,
			"this sanction is not pending review")
	}

	comment.TentativeReview.InboxId = data.decision.Case.InboxId

	var created models.ScreeningMatchComment

	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		// Read under the lock, so a review committed since the authorization check is seen.
		match, err := uc.repository.GetScreeningMatchForUpdate(ctx, tx, matchId)
		if err != nil {
			return err
		}

		if match.Status != models.ScreeningMatchStatusPending {
			return errors.WithDetail(models.UnprocessableEntityError, "this match is not pending review")
		}

		created, err = uc.repository.SetScreeningMatchTentativeReview(ctx, tx, comment)
		if err != nil {
			return err
		}

		caseEvent := created.ToCaseEvent(models.ScreeningMatchResourceType, data.decision.OrganizationId, data.decision.Case.Id)

		_, err = uc.externalRepository.CreateCaseEvent(ctx, tx, caseEvent)

		return err
	})

	return created, err
}

func (uc ScreeningUsecase) EnrichMatch(ctx context.Context, matchId string) (models.ScreeningMatch, error) {
	if _, err := uc.enforceCanReadOrUpdateScreeningMatch(ctx, matchId); err != nil {
		return models.ScreeningMatch{}, err
	}

	return uc.EnrichMatchWithoutAuthorization(ctx, matchId)
}

func (uc ScreeningUsecase) EnrichMatchWithoutAuthorization(ctx context.Context, matchId string) (models.ScreeningMatch, error) {
	match, err := uc.repository.GetScreeningMatch(ctx, uc.executorFactory.NewExecutor(), matchId)
	if err != nil {
		return models.ScreeningMatch{}, err
	}

	screening, err := uc.repository.GetScreening(ctx, uc.executorFactory.NewExecutor(), match.ScreeningId)
	if err != nil {
		return models.ScreeningMatch{}, err
	}

	if match.Enriched {
		return models.ScreeningMatch{}, errors.WithDetail(models.UnprocessableEntityError,
			"this screening match was already enriched")
	}

	// An empty payload column on a bucket-enabled deployment means the original payload was
	// offloaded to blob storage; read it back so we can merge the enrichment into it.
	offloaded := uc.offloadedReader.IsOffloadingEnabled() && len(match.Payload) == 0

	originalPayload := match.Payload
	if offloaded {
		originalPayload, err = uc.offloadedReader.ReadOffloadedScreeningMatchPayload(ctx,
			screening.OrgId, match.ScreeningId, match.Id)
		if err != nil {
			return models.ScreeningMatch{}, errors.Wrap(err,
				"could not read offloaded screening match payload for enrichment")
		}
	}

	newPayload, err := uc.openSanctionsProvider.EnrichMatch(ctx, screening.Provider, match)
	if err != nil {
		return models.ScreeningMatch{}, err
	}

	mergedPayload, err := mergePayloads(originalPayload, newPayload)
	if err != nil {
		return models.ScreeningMatch{}, errors.Wrap(err,
			"could not merge payloads for match enrichment")
	}

	// Offloaded matches keep their payload in blob storage: overwrite the same key and only
	// flip the enriched flag in the DB. Legacy matches keep their payload in the DB column.
	if offloaded {
		if err := uc.offloadedReader.OffloadScreeningMatchPayload(ctx, screening.OrgId,
			match.ScreeningId, match.Id, mergedPayload); err != nil {
			return models.ScreeningMatch{}, errors.Wrap(err,
				"could not write enriched screening match payload")
		}

		newMatch, err := uc.repository.SetScreeningMatchEnriched(ctx,
			uc.executorFactory.NewExecutor(), match.Id)
		if err != nil {
			return models.ScreeningMatch{}, err
		}

		newMatch.Payload = mergedPayload
		return newMatch, nil
	}

	// Legacy match, update the payload and set enriched to true
	newMatch, err := uc.repository.UpdateScreeningMatchPayload(ctx,
		uc.executorFactory.NewExecutor(), match, mergedPayload)
	if err != nil {
		return models.ScreeningMatch{}, err
	}

	return newMatch, nil
}

func (uc ScreeningUsecase) GetEntity(ctx context.Context, entityId string) ([]byte, error) {
	org, err := uc.organizationRepository.GetOrganizationById(ctx, uc.executorFactory.NewExecutor(), uc.enforceSecurity.OrgId())
	if err != nil {
		return nil, errors.Wrap(err, "could not retrieve organization")
	}

	return uc.openSanctionsProvider.EnrichMatch(ctx, org.GetScreeningProviderFor(models.ScreeningFeatureManualSearch), models.ScreeningMatch{EntityId: entityId})
}

func (uc ScreeningUsecase) CreateFiles(ctx context.Context, creds models.Credentials,
	screeningId string, files []multipart.FileHeader,
) ([]models.ScreeningFile, error) {
	sc, err := uc.repository.GetActiveScreeningForDecision(ctx,
		uc.executorFactory.NewExecutor(), screeningId)
	if err != nil {
		return nil, err
	}

	match, err := uc.enforceCanReadOrUpdateCase(ctx, sc.DecisionId)
	if err != nil {
		return nil, err
	}

	for _, fileHeader := range files {
		if err := validateFileType(fileHeader); err != nil {
			return nil, err
		}
	}

	type uploadedFileMetadata struct {
		fileReference string
		fileName      string
	}

	metadata := make([]uploadedFileMetadata, 0, len(files))

	for _, fileHeader := range files {
		newFileReference := fmt.Sprintf("%s/%s/%s", creds.OrganizationId, sc.Id, pure_utils.NewId().String())
		err = writeScreeningFileToBlobStorage(ctx, uc.blobRepository, uc.blobBucketUrl, fileHeader, newFileReference)
		if err != nil {
			break
		}

		metadata = append(metadata, uploadedFileMetadata{
			fileReference: newFileReference,
			fileName:      fileHeader.Filename,
		})
	}

	logger := utils.LoggerFromContext(ctx)

	if err != nil {
		for _, uploadedFile := range metadata {
			if deleteErr := uc.blobRepository.DeleteFile(ctx, uc.blobBucketUrl,
				uploadedFile.fileReference); deleteErr != nil {
				logger.WarnContext(ctx, fmt.Sprintf("failed to clean up blob %s after case file creation failed", uploadedFile.fileReference),
					"bucket", uc.blobBucketUrl,
					"file_reference", uploadedFile.fileReference,
					"error", deleteErr)
			}
		}

		return nil, err
	}

	uploadedFiles := make([]models.ScreeningFile, len(metadata))

	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		for idx, uploadedFile := range metadata {
			file, err := uc.repository.CreateScreeningFile(
				ctx,
				tx,
				models.ScreeningFileInput{
					BucketName:    uc.blobBucketUrl,
					ScreeningId:   sc.Id,
					FileName:      uploadedFile.fileName,
					FileReference: uploadedFile.fileReference,
				},
			)
			if err != nil {
				return err
			}

			uploadedFiles[idx] = file
		}

		if err := uc.externalRepository.CreateCaseContributor(ctx, tx, match.Case.Id,
			string(creds.ActorIdentity.UserId)); err != nil {
			return errors.Wrap(err, "could not create case contributor for screening file upload")
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return uploadedFiles, nil
}

func (uc ScreeningUsecase) ListFiles(ctx context.Context, screeningId string) ([]models.ScreeningFile, error) {
	sc, err := uc.repository.GetActiveScreeningForDecision(ctx,
		uc.executorFactory.NewExecutor(), screeningId)
	if err != nil {
		return nil, err
	}

	if _, err := uc.enforceCanReadOrUpdateCase(ctx, sc.DecisionId); err != nil {
		return nil, err
	}

	files, err := uc.repository.ListScreeningFiles(ctx, uc.executorFactory.NewExecutor(), sc.Id)
	if err != nil {
		return nil, err
	}

	return files, nil
}

func (uc ScreeningUsecase) GetFileDownloadUrl(ctx context.Context, screeningId, fileId string) (string, error) {
	sc, err := uc.repository.GetScreening(ctx, uc.executorFactory.NewExecutor(), screeningId)
	if err != nil {
		return "", err
	}

	if _, err := uc.enforceCanReadOrUpdateCase(ctx, sc.DecisionId); err != nil {
		return "", err
	}

	file, err := uc.repository.GetScreeningFile(ctx, uc.executorFactory.NewExecutor(), sc.Id, fileId)
	if err != nil {
		return "", err
	}

	return uc.blobRepository.GenerateSignedUrl(ctx, uc.blobBucketUrl, file.FileReference)
}

func writeScreeningFileToBlobStorage(ctx context.Context,
	blobRepository repositories.BlobRepository, bucketUrl string,
	fileHeader multipart.FileHeader, newFileReference string,
) error {
	writer, err := blobRepository.OpenStream(ctx, bucketUrl, newFileReference, fileHeader.Filename)
	if err != nil {
		return err
	}
	defer writer.Close() // We should still call Close when we are finished writing to check the error if any - this is a no-op if Close has already been called

	file, err := fileHeader.Open()
	if err != nil {
		return errors.Wrap(models.BadParameterError, err.Error())
	}
	if _, err := io.Copy(writer, file); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}

	return nil
}

// Helper functions for enforcing permissions on screening actions go below

func (uc ScreeningUsecase) enforceCanReadOrUpdateCase(ctx context.Context, decisionId string) (models.Decision, error) {
	creds, _ := utils.CredentialsFromCtx(ctx)

	exec := uc.executorFactory.NewExecutor()
	decision, err := uc.externalRepository.DecisionsById(ctx, exec, []string{decisionId})
	if err != nil {
		return models.Decision{}, err
	}
	if len(decision) == 0 {
		return models.Decision{}, errors.Wrap(models.NotFoundError,
			"could not find the decision linked to the screening")
	}

	if err := uc.enforceSecurityDecision.ReadDecision(decision[0]); err != nil {
		return models.Decision{}, err
	}

	// API keys with access to all inboxes may act on screenings that are not
	// linked to a case. This is checked through the permission, since API
	// keys can hold custom roles.
	if creds.ActorIdentity.ApiKeyId != "" && creds.HasPermission(models.INBOX_EDITOR) {
		if err := errors.Join(uc.enforceSecurityCase.ReadOrganization(decision[0].OrganizationId), uc.enforceSecurityCase.Permission(models.CASE_READ_WRITE)); err != nil {
			return decision[0], err
		}

		return decision[0], nil
	}

	if decision[0].Case == nil {
		return decision[0], errors.Wrap(models.UnprocessableEntityError,
			"this screening is not linked to a case")
	}

	inboxes, err := uc.inboxReader.ListInboxes(ctx, exec,
		decision[0].OrganizationId, false)
	if err != nil {
		return models.Decision{}, errors.Wrap(err,
			"could not retrieve organization inboxes")
	}

	inboxIds := pure_utils.Map(inboxes, func(inbox models.Inbox) uuid.UUID {
		return inbox.Id
	})

	if err := uc.enforceSecurityCase.ReadOrUpdateCase((*decision[0].Case).GetMetadata(), inboxIds); err != nil {
		return decision[0], err
	}

	return decision[0], nil
}

func (uc ScreeningUsecase) enforceCanRefineScreening(
	ctx context.Context,
	screeningId string,
) (models.Decision, models.ScreeningWithMatches, error) {
	sc, err := uc.repository.GetScreening(ctx, uc.executorFactory.NewExecutor(), screeningId)
	if err != nil {
		return models.Decision{}, models.ScreeningWithMatches{},
			errors.WithDetail(err, "screening does not exist")
	}

	if !sc.Status.IsRefinable() {
		return models.Decision{}, sc,
			errors.WithDetail(models.NotFoundError,
				"this sanction is not pending review or error")
	}

	decision, err := uc.enforceCanReadOrUpdateCase(ctx, sc.DecisionId)
	if err != nil {
		return models.Decision{}, models.ScreeningWithMatches{}, err
	}

	return decision, sc, nil
}

type screeningContextData struct {
	decision models.Decision
	sanction models.Screening
	match    models.ScreeningMatch
}

func (uc ScreeningUsecase) enforceCanReadOrUpdateScreeningMatch(
	ctx context.Context,
	matchId string,
) (screeningContextData, error) {
	exec := uc.executorFactory.NewExecutor()
	match, err := uc.repository.GetScreeningMatch(ctx, exec, matchId)
	if err != nil {
		return screeningContextData{}, err
	}

	screening, err := uc.repository.GetScreeningWithoutMatches(ctx, exec, match.ScreeningId)
	if err != nil {
		return screeningContextData{}, err
	}

	dec, err := uc.enforceCanReadOrUpdateCase(ctx, screening.DecisionId)
	if err != nil {
		return screeningContextData{}, err
	}

	if screening.IsArchived {
		return screeningContextData{}, errors.WithDetail(models.UnprocessableEntityError,
			"screening was refined and cannot be reviewed")
	}

	return screeningContextData{
		decision: dec,
		sanction: screening,
		match:    match,
	}, nil
}

func (uc ScreeningUsecase) getWhitelistFromScreening(
	ctx context.Context,
	exec repositories.Executor,
	orgId uuid.UUID,
	counterpartyIdentifier *string,
) ([]string, error) {
	if counterpartyIdentifier == nil {
		return nil, nil
	}

	whitelistEntries, err := uc.repository.SearchScreeningMatchWhitelist(
		ctx,
		exec,
		orgId,
		counterpartyIdentifier,
		nil,
	)
	if err != nil {
		return nil, err
	}

	whitelist := pure_utils.Map(whitelistEntries, func(entry models.ScreeningWhitelist) string {
		return entry.EntityId
	})

	return whitelist, nil
}

func mergePayloads(originalRaw, newRaw []byte) ([]byte, error) {
	var original, new map[string]any

	if err := json.Unmarshal(originalRaw, &original); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(newRaw, &new); err != nil {
		return nil, err
	}

	maps.Copy(original, new)

	out, err := json.Marshal(original)
	if err != nil {
		return nil, err
	}

	return out, nil
}

func getScreeningCounterpartyIdentifier(screening models.ScreeningWithMatches) *string {
	return screening.UniqueCounterpartyIdentifier
}

func (uc ScreeningUsecase) ListFreeformSearch(ctx context.Context, orgId uuid.UUID, filters models.ScreeningFreeformSearchFilters, pagination models.PaginationAndSorting) ([]models.FreeformSearch, bool, error) {
	paginationWithOneMore := pagination
	paginationWithOneMore.Limit++

	searches, err := uc.repository.ListFreeformSearches(ctx, uc.executorFactory.NewExecutor(), filters, paginationWithOneMore)
	if err != nil {
		return nil, false, err
	}

	for _, search := range searches {
		if err := uc.enforceSecurity.ReadFreeformSearch(search); err != nil {
			return nil, false, err
		}
	}

	hasNextPage := len(searches) == paginationWithOneMore.Limit
	if hasNextPage {
		searches = searches[:len(searches)-1]
	}

	return searches, hasNextPage, nil
}
