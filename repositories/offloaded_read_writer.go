package repositories

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"cloud.google.com/go/storage"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"gocloud.dev/blob"
	"golang.org/x/sync/errgroup"
)

const hydrateMaxConcurrency = 20

type offloadableRepository interface {
	GetOffloadedDecisionRuleKey(orgId uuid.UUID, decisionId, ruleId, outcome string, createdAt time.Time) string
	GetOffloadedDecisionEvaluationKey(orgId uuid.UUID, decision models.Decision) string
	GetScoreComputationEvaluationKey(ruleset models.ScoringRuleset, score models.ScoringScore) string
	GetOffloadedScreeningMatchKey(orgId uuid.UUID, screeningId, matchId string) string
	GetOffloadedContinuousScreeningMatchKey(orgId, continuousScreeningId, matchId uuid.UUID) string
	GetOffloadedContinuousScreeningEntityKey(orgId, continuousScreeningId uuid.UUID) string
	GetOffloadedFreeformSearchResultKey(orgId, searchId uuid.UUID) string
	GetWatermark(
		ctx context.Context,
		exec Executor,
		orgId *uuid.UUID,
		watermarkType models.WatermarkType,
	) (*models.Watermark, error)
}

func (uc OffloadedReadWriter) IsOffloadingEnabled() bool {
	return uc.OffloadingBucketUrl != ""
}

func (uc OffloadedReadWriter) IsScreeningOffloadingEnabled() bool {
	return uc.IsOffloadingEnabled() && uc.ScreeningOffloadingEnabled
}

type OffloadedReadWriter struct {
	Repository                 offloadableRepository
	BlobRepository             BlobRepository
	OffloadingBucketUrl        string
	ScreeningOffloadingEnabled bool
}

func (uc OffloadedReadWriter) OffloadRuleExecutions(
	ctx context.Context,
	orgId uuid.UUID,
	decision models.Decision,
	evaluation []byte,
) error {
	if !uc.IsOffloadingEnabled() {
		return nil
	}

	opts := blob.WriterOptions{}
	opts.BeforeWrite = func(asFunc func(any) bool) error {
		var gcsWriter *storage.Writer

		if asFunc(&gcsWriter) {
			gcsWriter.CustomTime = decision.CreatedAt
			gcsWriter.ChunkSize = 0
		}

		return nil
	}

	wr, err := uc.BlobRepository.OpenStreamWithOptions(ctx,
		uc.OffloadingBucketUrl,
		uc.Repository.GetOffloadedDecisionEvaluationKey(orgId, decision),
		&opts)
	if err != nil {
		return err
	}
	defer wr.Close()

	if _, err := wr.Write(evaluation); err != nil {
		return err
	}

	return nil
}

func (uc OffloadedReadWriter) MutateWithOffloadedDecisionRules(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	decision models.DecisionWithRuleExecutions,
) error {
	if !uc.IsOffloadingEnabled() {
		return nil
	}

	bucket, err := uc.BlobRepository.RawBucket(ctx, uc.OffloadingBucketUrl)
	if err != nil {
		return err
	}

	decisionEvaluationKey := uc.Repository.GetOffloadedDecisionEvaluationKey(orgId, decision.Decision)

	exists, err := bucket.Exists(ctx, decisionEvaluationKey)
	if err != nil {
		return err
	}

	if exists {
		if blob, err := uc.BlobRepository.GetBlob(ctx, uc.OffloadingBucketUrl, decisionEvaluationKey); err == nil {
			defer blob.ReadCloser.Close()

			content, err := io.ReadAll(blob.ReadCloser)
			if err != nil {
				return err
			}

			ruleEvaluations, err := dbmodels.DeserializeDecisionEvaluationDto(content)
			if err != nil {
				return err
			}

			for idx, eval := range ruleEvaluations {
				decision.RuleExecutions[idx].Evaluation = eval
			}

			return nil
		}
	}

	offloadingWatermark, err := uc.Repository.GetWatermark(ctx, exec, &orgId, models.WatermarkTypeDecisionRules)
	if err != nil {
		return err
	}

	if offloadingWatermark == nil {
		return nil
	}
	if decision.CreatedAt.After(offloadingWatermark.WatermarkTime) {
		return nil
	}
	for idx, rule := range decision.RuleExecutions {
		key := uc.Repository.GetOffloadedDecisionRuleKey(orgId, rule.DecisionId,
			rule.Rule.Id, rule.Outcome, decision.CreatedAt)

		blob, err := uc.BlobRepository.GetBlob(ctx, uc.OffloadingBucketUrl, key)
		if err != nil {
			// A missing rule before the watermark means it was null and can be skipped.
			if errors.Is(err, models.NotFoundError) {
				continue
			}

			return err
		}
		defer blob.ReadCloser.Close()

		content, err := io.ReadAll(blob.ReadCloser)
		if err != nil {
			return err
		}

		ruleEvaluation, err := dbmodels.DeserializeNodeEvaluationDto(content)
		if err != nil {
			return err
		}

		decision.RuleExecutions[idx].Evaluation = ruleEvaluation
	}

	return nil
}

func (uc OffloadedReadWriter) OffloadScoreComputation(
	ctx context.Context,
	ruleset models.ScoringRuleset,
	score models.ScoringScore,
	evaluation []byte,
) error {
	if !uc.IsOffloadingEnabled() {
		return nil
	}

	opts := blob.WriterOptions{}
	opts.BeforeWrite = func(asFunc func(any) bool) error {
		var gcsWriter *storage.Writer

		if asFunc(&gcsWriter) {
			gcsWriter.CustomTime = score.CreatedAt
			gcsWriter.ChunkSize = 0
		}

		return nil
	}

	wr, err := uc.BlobRepository.OpenStreamWithOptions(ctx,
		uc.OffloadingBucketUrl,
		uc.Repository.GetScoreComputationEvaluationKey(ruleset, score),
		&opts)
	if err != nil {
		return err
	}
	defer wr.Close()

	if _, err := wr.Write(evaluation); err != nil {
		return err
	}

	return nil
}

func (uc OffloadedReadWriter) GetOffloadedScoreComputation(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	ruleset models.ScoringRuleset,
	score models.ScoringScore,
) ([]*ast.NodeEvaluationDto, error) {
	if !uc.IsOffloadingEnabled() {
		return nil, nil
	}

	bucket, err := uc.BlobRepository.RawBucket(ctx, uc.OffloadingBucketUrl)
	if err != nil {
		return nil, err
	}

	scoreEvaluationKey := uc.Repository.GetScoreComputationEvaluationKey(ruleset, score)

	exists, err := bucket.Exists(ctx, scoreEvaluationKey)
	if err != nil {
		return nil, err
	}

	if exists {
		if blob, err := uc.BlobRepository.GetBlob(ctx, uc.OffloadingBucketUrl, scoreEvaluationKey); err == nil {
			defer blob.ReadCloser.Close()

			content, err := io.ReadAll(blob.ReadCloser)
			if err != nil {
				return nil, err
			}

			ruleEvaluations, err := dbmodels.DeserializeDecisionEvaluationDto(content)
			if err != nil {
				return nil, err
			}

			return ruleEvaluations, nil
		}
	}

	return nil, nil
}

// writePayload writes a raw payload to the given blob key, overwriting any existing object.
func (uc OffloadedReadWriter) writePayload(ctx context.Context, key string, payload []byte) error {
	wr, err := uc.BlobRepository.OpenStream(ctx, uc.OffloadingBucketUrl, key, key)
	if err != nil {
		return err
	}
	defer wr.Close()

	if _, err := wr.Write(payload); err != nil {
		return err
	}

	return nil
}

// readPayload reads a raw payload from the given blob key. It returns (nil, nil) when the object
// does not exist, so callers can fall back to the DB column without treating a miss as an error.
func (uc OffloadedReadWriter) readPayload(ctx context.Context, key string) ([]byte, error) {
	blob, err := uc.BlobRepository.GetBlob(ctx, uc.OffloadingBucketUrl, key)
	if err != nil {
		if errors.Is(err, models.NotFoundError) {
			return nil, nil
		}
		return nil, err
	}
	defer blob.ReadCloser.Close()

	return io.ReadAll(blob.ReadCloser)
}

// OffloadScreeningMatchPayload writes a screening match payload to blob storage at its
// deterministic key. No-op when offloading is disabled.
func (uc OffloadedReadWriter) OffloadScreeningMatchPayload(
	ctx context.Context, orgId uuid.UUID, screeningId, matchId string, payload []byte,
) error {
	if !uc.IsScreeningOffloadingEnabled() {
		return nil
	}
	return uc.writePayload(ctx, uc.Repository.GetOffloadedScreeningMatchKey(orgId, screeningId, matchId), payload)
}

// ReadOffloadedScreeningMatchPayload reads a screening match payload from blob storage. Returns
// (nil, nil) when offloading is disabled or the object is missing.
func (uc OffloadedReadWriter) ReadOffloadedScreeningMatchPayload(
	ctx context.Context, orgId uuid.UUID, screeningId, matchId string,
) ([]byte, error) {
	if !uc.IsOffloadingEnabled() {
		return nil, nil
	}
	return uc.readPayload(ctx, uc.Repository.GetOffloadedScreeningMatchKey(orgId, screeningId, matchId))
}

// OffloadScreeningMatches writes every match payload of a screening to blob storage and returns a
// copy of the matches with their payload blanked, ready to be inserted with an empty `payload`
// column. Match IDs are assigned here (and back-filled onto the input matches) so the blob keys
// line up with the rows the repository will create, while the caller keeps the original matches
// with their payloads intact for the API response.
//
// When offloading is disabled it is a no-op: the input matches are returned unchanged.
func (uc OffloadedReadWriter) OffloadScreeningMatches(
	ctx context.Context, screening models.ScreeningWithMatches,
) ([]models.ScreeningMatch, error) {
	if !uc.IsScreeningOffloadingEnabled() {
		return screening.Matches, nil
	}

	offloaded := make([]models.ScreeningMatch, len(screening.Matches))

	for i := range screening.Matches {
		if screening.Matches[i].Id == "" {
			screening.Matches[i].Id = pure_utils.NewId().String()
		}

		if err := uc.OffloadScreeningMatchPayload(ctx, screening.OrgId, screening.Id,
			screening.Matches[i].Id, screening.Matches[i].Payload); err != nil {
			return nil, err
		}

		offloaded[i] = screening.Matches[i]
		offloaded[i].Payload = nil
	}

	return offloaded, nil
}

// HydrateScreeningMatches fills in, from blob storage, the payload of every match whose DB column
// is empty (the offloaded-payload signal) across the given screenings. It is the read-side
// counterpart of OffloadScreeningMatches, for callers that read screenings outside ScreeningUsecase
// (e.g. the AI case review). No-op when offloading is disabled. A match whose payload is missing
// from both the column and blob storage is logged and left empty rather than failing the read.
func (uc OffloadedReadWriter) HydrateScreeningMatches(
	ctx context.Context, screenings []models.ScreeningWithMatches,
) error {
	if !uc.IsOffloadingEnabled() {
		return nil
	}

	for _, screening := range screenings {
		for i := range screening.Matches {
			if len(screening.Matches[i].Payload) > 0 {
				continue
			}

			payload, err := uc.ReadOffloadedScreeningMatchPayload(ctx, screening.OrgId,
				screening.Matches[i].ScreeningId, screening.Matches[i].Id)
			if err != nil {
				return err
			}

			if len(payload) == 0 {
				utils.LoggerFromContext(ctx).WarnContext(ctx,
					"screening match payload is missing from blob storage",
					"org_id", screening.OrgId,
					"screening_id", screening.Matches[i].ScreeningId,
					"match_id", screening.Matches[i].Id,
				)
				continue
			}

			screening.Matches[i].Payload = payload
		}
	}

	return nil
}

// OffloadContinuousScreeningMatchPayload writes a continuous screening match payload to blob
// storage. No-op when offloading is disabled.
func (uc OffloadedReadWriter) OffloadContinuousScreeningMatchPayload(
	ctx context.Context, orgId, continuousScreeningId, matchId uuid.UUID, payload []byte,
) error {
	if !uc.IsScreeningOffloadingEnabled() {
		return nil
	}
	return uc.writePayload(ctx,
		uc.Repository.GetOffloadedContinuousScreeningMatchKey(orgId, continuousScreeningId, matchId), payload)
}

// ReadOffloadedContinuousScreeningMatchPayload reads a continuous screening match payload from
// blob storage. Returns (nil, nil) when offloading is disabled or the object is missing.
func (uc OffloadedReadWriter) ReadOffloadedContinuousScreeningMatchPayload(
	ctx context.Context, orgId, continuousScreeningId, matchId uuid.UUID,
) ([]byte, error) {
	if !uc.IsOffloadingEnabled() {
		return nil, nil
	}
	return uc.readPayload(ctx,
		uc.Repository.GetOffloadedContinuousScreeningMatchKey(orgId, continuousScreeningId, matchId))
}

// OffloadContinuousScreeningEntityPayload writes the OpenSanctions entity payload attached to a
// continuous screening to blob storage. No-op when offloading is disabled.
func (uc OffloadedReadWriter) OffloadContinuousScreeningEntityPayload(
	ctx context.Context, orgId, continuousScreeningId uuid.UUID, payload []byte,
) error {
	if !uc.IsScreeningOffloadingEnabled() {
		return nil
	}
	return uc.writePayload(ctx,
		uc.Repository.GetOffloadedContinuousScreeningEntityKey(orgId, continuousScreeningId), payload)
}

// ReadOffloadedContinuousScreeningEntityPayload reads the continuous screening entity payload
// from blob storage. Returns (nil, nil) when offloading is disabled or the object is missing.
func (uc OffloadedReadWriter) ReadOffloadedContinuousScreeningEntityPayload(
	ctx context.Context, orgId, continuousScreeningId uuid.UUID,
) ([]byte, error) {
	if !uc.IsOffloadingEnabled() {
		return nil, nil
	}
	return uc.readPayload(ctx,
		uc.Repository.GetOffloadedContinuousScreeningEntityKey(orgId, continuousScreeningId))
}

// OffloadContinuousScreeningEntity offloads the OpenSanctions entity payload of a continuous
// screening to blob storage (keyed by the screening id) and returns the value to store in the
// `opensanction_entity_payload` column: nil once offloaded, or the payload unchanged when
// offloading is disabled (or there is no payload).
func (uc OffloadedReadWriter) OffloadContinuousScreeningEntity(
	ctx context.Context, orgId, continuousScreeningId uuid.UUID, payload []byte,
) ([]byte, error) {
	if !uc.IsScreeningOffloadingEnabled() || len(payload) == 0 {
		return payload, nil
	}

	if err := uc.OffloadContinuousScreeningEntityPayload(ctx, orgId, continuousScreeningId, payload); err != nil {
		return nil, errors.Wrap(err, "failed to offload continuous screening entity payload")
	}

	return nil, nil
}

// OffloadContinuousScreeningMatches offloads match payloads to blob storage and returns a copy of
// the matches with a pre-assigned id (matching its blob key) and a blanked payload, ready to be
// inserted with empty payload columns. When offloading is disabled the matches are returned
// unchanged.
func (uc OffloadedReadWriter) OffloadContinuousScreeningMatches(
	ctx context.Context, orgId, continuousScreeningId uuid.UUID, matches []models.ScreeningMatch,
) ([]models.ScreeningMatch, error) {
	if !uc.IsScreeningOffloadingEnabled() {
		return matches, nil
	}

	offloaded := make([]models.ScreeningMatch, len(matches))
	for i := range matches {
		match := matches[i]
		if match.Id == "" {
			match.Id = pure_utils.NewId().String()
		}

		matchId, err := uuid.Parse(match.Id)
		if err != nil {
			return nil, errors.Wrap(err, "invalid screening match id")
		}

		if err := uc.OffloadContinuousScreeningMatchPayload(ctx, orgId, continuousScreeningId,
			matchId, match.Payload); err != nil {
			return nil, errors.Wrap(err, "failed to offload continuous screening match payload")
		}

		match.Payload = nil
		offloaded[i] = match
	}

	return offloaded, nil
}

// HydrateContinuousScreeningEntity fills in, from blob storage, the entity payload of a
// dataset-triggered continuous screening when it was offloaded (empty DB column). No-op when
// offloading is disabled or the screening has no entity id. A missing blob is logged and left
// empty rather than failing the read.
func (uc OffloadedReadWriter) HydrateContinuousScreeningEntity(
	ctx context.Context, screening *models.ContinuousScreeningWithMatches,
) error {
	if !uc.IsOffloadingEnabled() {
		return nil
	}

	if screening.OpenSanctionEntityId == nil || len(screening.OpenSanctionEntityPayload) > 0 {
		return nil
	}

	payload, err := uc.ReadOffloadedContinuousScreeningEntityPayload(ctx, screening.OrgId, screening.Id)
	if err != nil {
		return errors.Wrap(err, "failed to read continuous screening entity payload")
	}
	if len(payload) == 0 {
		utils.LoggerFromContext(ctx).WarnContext(ctx,
			"continuous screening entity payload is missing from both the DB column and blob storage",
			"org_id", screening.OrgId,
			"continuous_screening_id", screening.Id,
		)
		return nil
	}

	screening.OpenSanctionEntityPayload = payload
	return nil
}

// ReadOffloadedFreeformSearchResultPayload reads a saved freeform search's result array from blob
// storage. Returns (nil, nil) when offloading is disabled or the object is missing.
func (uc OffloadedReadWriter) ReadOffloadedFreeformSearchResultPayload(
	ctx context.Context, orgId, searchId uuid.UUID,
) ([]byte, error) {
	if !uc.IsOffloadingEnabled() {
		return nil, nil
	}
	return uc.readPayload(ctx, uc.Repository.GetOffloadedFreeformSearchResultKey(orgId, searchId))
}

// OffloadFreeformSearchResult marshals the result array to blob storage and returns the value to
// store in the result column: nil once offloaded, or the result unchanged when offloading is
// disabled.
func (uc OffloadedReadWriter) OffloadFreeformSearchResult(
	ctx context.Context, orgId, searchId uuid.UUID, result []json.RawMessage,
) ([]json.RawMessage, error) {
	if !uc.IsScreeningOffloadingEnabled() {
		return result, nil
	}

	payload, err := json.Marshal(result)
	if err != nil {
		return nil, errors.Wrap(err, "could not marshal freeform search result for offloading")
	}

	if err := uc.writePayload(ctx, uc.Repository.GetOffloadedFreeformSearchResultKey(orgId, searchId), payload); err != nil {
		return nil, errors.Wrap(err, "failed to offload freeform search result")
	}

	return nil, nil
}

// HydrateFreeformSearchResult fills in, from blob storage, the result of a saved freeform search
// when its DB column is empty (the offloaded-payload signal). No-op when offloading is disabled,
// the search is not yet saved, or the column is already populated (legacy row). A missing blob is
// logged and left empty rather than failing the read.
func (uc OffloadedReadWriter) HydrateFreeformSearchResult(
	ctx context.Context, search *models.FreeformSearch,
) error {
	if !uc.IsOffloadingEnabled() {
		return nil
	}

	if !search.IsSaved || search.Result != nil {
		return nil
	}

	payload, err := uc.ReadOffloadedFreeformSearchResultPayload(ctx, search.OrgId, search.Id)
	if err != nil {
		return errors.Wrap(err, "failed to read freeform search result payload")
	}

	if len(payload) == 0 {
		utils.LoggerFromContext(ctx).WarnContext(ctx,
			"freeform search result is missing from both the DB column and blob storage",
			"org_id", search.OrgId,
			"freeform_search_id", search.Id,
		)
		return nil
	}

	var result []json.RawMessage
	if err := json.Unmarshal(payload, &result); err != nil {
		return errors.Wrap(err, "failed to unmarshal offloaded freeform search result")
	}

	search.Result = result
	return nil
}

// HydrateContinuousScreenings concurrently fills in offloaded entity and match payloads from
// blob storage for a slice of continuous screenings. No-op when offloading is disabled.
func (uc OffloadedReadWriter) HydrateContinuousScreenings(
	ctx context.Context, screenings []models.ContinuousScreeningWithMatches,
) error {
	if !uc.IsOffloadingEnabled() || len(screenings) == 0 {
		return nil
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(hydrateMaxConcurrency)

	for i := range screenings {
		screening := &screenings[i]
		if screening.OpenSanctionEntityId != nil && len(screening.OpenSanctionEntityPayload) == 0 {
			g.Go(func() error {
				return uc.HydrateContinuousScreeningEntity(gctx, screening)
			})
		}

		for j := range screening.Matches {
			if len(screening.Matches[j].Payload) > 0 {
				continue
			}
			match := &screening.Matches[j]
			orgId := screening.OrgId
			screeningId := screening.Id
			g.Go(func() error {
				return uc.hydrateSingleContinuousScreeningMatch(gctx, orgId, screeningId, match)
			})
		}
	}

	return g.Wait()
}

func (uc OffloadedReadWriter) hydrateSingleContinuousScreeningMatch(
	ctx context.Context,
	orgId, screeningId uuid.UUID,
	match *models.ContinuousScreeningMatch,
) error {
	payload, err := uc.ReadOffloadedContinuousScreeningMatchPayload(ctx, orgId, screeningId, match.Id)
	if err != nil {
		return errors.Wrap(err, "failed to read continuous screening match payload")
	}
	if len(payload) == 0 {
		utils.LoggerFromContext(ctx).WarnContext(ctx,
			"continuous screening match payload is missing from both the DB column and blob storage",
			"org_id", orgId,
			"continuous_screening_id", screeningId,
			"match_id", match.Id,
		)
		return nil
	}

	match.Payload = payload
	return nil
}

// HydrateContinuousScreeningMatch fills in, from blob storage, the match payloads that
// were offloaded (empty DB column) for the given screening. No-op when offloading is disabled.
// A missing blob is logged and left empty rather than failing the read.
func (uc OffloadedReadWriter) HydrateContinuousScreeningMatch(
	ctx context.Context, screening *models.ContinuousScreeningWithMatches,
) error {
	if !uc.IsOffloadingEnabled() {
		return nil
	}

	var toHydrate []*models.ContinuousScreeningMatch
	for j := range screening.Matches {
		if len(screening.Matches[j].Payload) == 0 {
			toHydrate = append(toHydrate, &screening.Matches[j])
		}
	}
	if len(toHydrate) == 0 {
		return nil
	}
	if len(toHydrate) == 1 {
		return uc.hydrateSingleContinuousScreeningMatch(ctx, screening.OrgId, screening.Id, toHydrate[0])
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(hydrateMaxConcurrency)
	for _, match := range toHydrate {
		g.Go(func() error {
			return uc.hydrateSingleContinuousScreeningMatch(gctx, screening.OrgId, screening.Id, match)
		})
	}
	return g.Wait()
}
