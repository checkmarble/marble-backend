package dto

import (
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type ScreeningReviewCasesQuery struct {
	InboxIds   []string      `form:"inbox_id[]"`
	AssigneeId models.UserId `form:"assignee_id"`
	Filter     string        `form:"filter"`
	Name       string        `form:"name"`
	Cursor     string        `form:"cursor"`
	Limit      int           `form:"limit"`
}

func (q ScreeningReviewCasesQuery) Parse(organizationId uuid.UUID, callerUserId models.UserId) (models.ScreeningReviewCasesParams, error) {
	inboxIds, err := utils.ParseSliceUUID(q.InboxIds)
	if err != nil {
		return models.ScreeningReviewCasesParams{}, errors.Wrap(models.BadParameterError, "failed to parse inbox IDs")
	}

	filter, err := models.ValidateScreeningReviewFilter(q.Filter)
	if err != nil {
		return models.ScreeningReviewCasesParams{}, err
	}

	var cursor *models.ScreeningReviewCursor
	if q.Cursor != "" {
		decoded, err := DecodeScreeningReviewCursor(q.Cursor)
		if err != nil {
			return models.ScreeningReviewCasesParams{}, err
		}
		cursor = &decoded
	}

	limit := q.Limit
	if limit == 0 {
		limit = models.DefaultScreeningReviewLimit
	}
	if limit < 1 || limit > models.MaxScreeningReviewLimit {
		return models.ScreeningReviewCasesParams{}, errors.Wrapf(
			models.BadParameterError,
			"limit must be between 1 and %d",
			models.MaxScreeningReviewLimit,
		)
	}

	assigneeId := callerUserId
	if q.AssigneeId != "" {
		parsed, err := uuid.Parse(string(q.AssigneeId))
		if err != nil {
			return models.ScreeningReviewCasesParams{}, errors.Wrap(models.BadParameterError, "invalid assignee_id")
		}
		assigneeId = models.UserId(parsed.String())
	}
	if assigneeId == "" {
		// API keys carry no user to default to.
		return models.ScreeningReviewCasesParams{}, errors.Wrap(models.BadParameterError, "assignee_id is required")
	}

	return models.ScreeningReviewCasesParams{
		OrganizationId: organizationId,
		AssigneeId:     assigneeId,
		InboxIds:       inboxIds,
		Filter:         filter,
		Name:           q.Name,
		Cursor:         cursor,
		Limit:          limit,
		MaxCases:       models.DefaultScreeningReviewMaxCases,
	}, nil
}

type ScreeningReviewCaseDto struct {
	Id                   string                   `json:"id"`
	Type                 string                   `json:"type"`
	CreatedAt            time.Time                `json:"created_at"`
	Name                 string                   `json:"name"`
	Status               string                   `json:"status"`
	Outcome              string                   `json:"outcome"`
	InboxId              uuid.UUID                `json:"inbox_id"`
	AssignedTo           *string                  `json:"assigned_to,omitempty"`
	SnoozedUntil         *time.Time               `json:"snoozed_until,omitempty"`
	Boost                string                   `json:"boost,omitempty"`
	ContinuousScreenings []ContinuousScreeningDto `json:"continuous_screenings"`
}

type ScreeningReviewCasesPageDto struct {
	Items       []ScreeningReviewCaseDto `json:"items"`
	HasNextPage bool                     `json:"has_next_page"`
	NextCursor  *string                  `json:"next_cursor,omitempty"`
}

func AdaptScreeningReviewCaseDto(c models.Case) ScreeningReviewCaseDto {
	out := ScreeningReviewCaseDto{
		Id:                   c.Id,
		Type:                 c.Type.String(),
		CreatedAt:            c.CreatedAt,
		Name:                 c.Name,
		Status:               c.Status.EnrichedStatus(c.SnoozedUntil, c.Boost),
		Outcome:              string(c.Outcome),
		InboxId:              c.InboxId,
		Boost:                c.Boost.String(),
		ContinuousScreenings: pure_utils.Map(c.ContinuousScreenings, AdaptContinuousScreeningDto),
	}

	if c.SnoozedUntil != nil && c.SnoozedUntil.After(time.Now()) {
		out.SnoozedUntil = c.SnoozedUntil
	}
	if c.AssignedTo != nil {
		out.AssignedTo = utils.Ptr(string(*c.AssignedTo))
	}

	return out
}

func AdaptScreeningReviewCasesPageDto(page models.ScreeningReviewCasesPage) ScreeningReviewCasesPageDto {
	return ScreeningReviewCasesPageDto{
		Items:       pure_utils.Map(page.Cases, AdaptScreeningReviewCaseDto),
		HasNextPage: page.HasNextPage,
		NextCursor:  encodeScreeningReviewCursor(page.NextCursor),
	}
}

func encodeScreeningReviewCursor(cursor *models.ScreeningReviewCursor) *string {
	if cursor == nil {
		return nil
	}
	raw, err := json.Marshal(cursor)
	if err != nil {
		// Marshalling a bool, a time and a string cannot fail.
		panic(err)
	}
	return utils.Ptr(base64.RawURLEncoding.EncodeToString(raw))
}

func DecodeScreeningReviewCursor(encoded string) (models.ScreeningReviewCursor, error) {
	invalid := errors.Wrap(models.BadParameterError, "invalid cursor")
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return models.ScreeningReviewCursor{}, invalid
	}
	var cursor models.ScreeningReviewCursor
	if err := json.Unmarshal(raw, &cursor); err != nil {
		return models.ScreeningReviewCursor{}, invalid
	}
	id, err := uuid.Parse(cursor.Id)
	if err != nil || cursor.CreatedAt.IsZero() {
		return models.ScreeningReviewCursor{}, invalid
	}
	cursor.Id = id.String()
	return cursor, nil
}
