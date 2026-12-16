package sargen

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// MaxConfidenceRatingNoteLength bounds the optional/required note on a section
// confidence rating.
const MaxConfidenceRatingNoteLength = 2000

// PutConfidenceRating records the acting user's confidence rating (high, medium
// or low) for one exported section of the SAR. The role is derived from the
// declaration's status: Pending -> analyst, In review -> validator. Ratings
// never unlock content and never bump the declaration version, so existing
// exports stay valid. Filed and Cancelled SARs are refused with sar_locked.
func (uc *Usecase) PutConfidenceRating(
	ctx context.Context, id uuid.UUID, sectionKey string, rating models.SarConfidenceLevel, note *string,
) (core.DeclarationState, error) {
	if !rating.Valid() {
		return core.DeclarationState{}, models.NewSarErrorf(
			models.BadParameterError, models.SarCodeInvalidRequest, "invalid confidence rating: %s", rating)
	}
	var cleanNote *string
	if note != nil {
		trimmed := strings.TrimSpace(*note)
		if utf8.RuneCountInString(trimmed) > MaxConfidenceRatingNoteLength {
			return core.DeclarationState{}, models.NewSarErrorf(
				models.BadParameterError, models.SarCodeInvalidRequest,
				"the note is longer than %d characters", MaxConfidenceRatingNoteLength)
		}
		if trimmed != "" {
			cleanNote = &trimmed
		}
	}
	if rating == models.SarConfidenceLow && cleanNote == nil {
		return core.DeclarationState{}, models.NewSarError(
			models.BadParameterError, models.SarCodeRatingsIncomplete,
			"a note is required for a low confidence rating")
	}

	exec := uc.executorFactory.NewExecutor()
	if _, err := uc.loadDeclaration(ctx, exec, id); err != nil {
		return core.DeclarationState{}, err
	}

	var state core.DeclarationState
	err := uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		d, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, d); err != nil {
			return err
		}
		role, err := actingRatingRole(d.Status)
		if err != nil {
			return err
		}
		format, err := uc.formatOf(d)
		if err != nil {
			return err
		}
		sections := core.RatingSections(format.Spec())
		if !slices.ContainsFunc(sections, func(s models.SarRatingSection) bool { return s.Key == sectionKey }) {
			return models.NewSarErrorf(
				models.BadParameterError, models.SarCodeInvalidRequest, "unknown rating section: %s", sectionKey)
		}

		r := models.SarConfidenceRating{
			DeclarationId: d.Id,
			SectionKey:    sectionKey,
			Role:          role,
			UserId:        actorId(ctx),
			Rating:        rating,
			Note:          cleanNote,
			UpdatedAt:     uc.now().UTC().Truncate(time.Microsecond),
		}
		if err := uc.repository.UpsertSarConfidenceRating(ctx, tx, r); err != nil {
			return err
		}
		state, err = uc.buildState(ctx, tx, d)
		return err
	})
	if err != nil {
		return core.DeclarationState{}, err
	}
	return state, nil
}

func actingRatingRole(status models.SarDeclarationStatus) (models.SarConfidenceRatingRole, error) {
	switch status {
	case models.SarStatusPending:
		return models.SarRatingRoleAnalyst, nil
	case models.SarStatusInReview:
		return models.SarRatingRoleValidator, nil
	default:
		return "", models.NewSarErrorf(models.ConflictError, models.SarCodeLocked,
			"this SAR is %s: confidence ratings can no longer be changed", statusLabel(status))
	}
}

// checkConfidenceRatingsComplete verifies that every ratable section of the
// format has a rating for role, and that every Low rating includes a non-empty
// note. Refuses with sar_ratings_incomplete when anything is missing.
func (uc *Usecase) checkConfidenceRatingsComplete(
	ctx context.Context, exec repositories.Executor, format core.Format,
	declarationId uuid.UUID, role models.SarConfidenceRatingRole,
) error {
	sections := core.RatingSections(format.Spec())
	if len(sections) == 0 {
		return nil
	}
	ratings, err := uc.repository.ListSarConfidenceRatings(ctx, exec, declarationId)
	if err != nil {
		return err
	}
	bySection := make(map[string]models.SarConfidenceRating, len(ratings))
	for _, r := range ratings {
		if r.Role == role {
			bySection[r.SectionKey] = r
		}
	}
	var missing []string
	var missingNotes []string
	for _, s := range sections {
		r, ok := bySection[s.Key]
		if !ok {
			missing = append(missing, s.Key)
			continue
		}
		if r.Rating == models.SarConfidenceLow && (r.Note == nil || strings.TrimSpace(*r.Note) == "") {
			missingNotes = append(missingNotes, s.Key)
		}
	}
	if len(missing) > 0 || len(missingNotes) > 0 {
		return models.NewSarError(models.ConflictError, models.SarCodeRatingsIncomplete,
			fmt.Sprintf("all sections must be rated before continuing (%d missing, %d low ratings without a note)",
				len(missing), len(missingNotes)))
	}
	return nil
}
