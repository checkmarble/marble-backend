package models

import (
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type ScreeningReviewFilter string

const (
	ScreeningReviewFilterToReview  ScreeningReviewFilter = "to_review"
	ScreeningReviewFilterAll       ScreeningReviewFilter = "all"
	ScreeningReviewFilterValidated ScreeningReviewFilter = "validated"
)

const (
	DefaultScreeningReviewLimit    = 50
	MaxScreeningReviewLimit        = 100
	DefaultScreeningReviewMaxCases = 100
	MaxScreeningReviewMaxCases     = 100
)

func ValidateScreeningReviewFilter(raw string) (ScreeningReviewFilter, error) {
	if raw == "" {
		return ScreeningReviewFilterToReview, nil
	}
	switch ScreeningReviewFilter(raw) {
	case ScreeningReviewFilterToReview, ScreeningReviewFilterAll, ScreeningReviewFilterValidated:
		return ScreeningReviewFilter(raw), nil
	default:
		return "", errors.Wrapf(BadParameterError, "invalid screening review filter: %s", raw)
	}
}

type ScreeningReviewCasesParams struct {
	OrganizationId uuid.UUID
	AssigneeId     UserId
	InboxIds       []uuid.UUID
	Filter         ScreeningReviewFilter
	Name           string
	Cursor         *ScreeningReviewCursor
	Limit          int
	MaxCases       int
}

// ScreeningReviewCursor is the (boost IS NULL, created_at, id) ordering tuple of the last case on a page.
// It is captured when the page is served: reviewing a case unboosts it, so the tuple cannot be rebuilt
// from the case row later without skipping boosted cases that follow it.
type ScreeningReviewCursor struct {
	BoostIsNull bool      `json:"boost_is_null"`
	CreatedAt   time.Time `json:"created_at"`
	Id          string    `json:"id"`
}

func NewScreeningReviewCursor(c Case) ScreeningReviewCursor {
	return ScreeningReviewCursor{BoostIsNull: c.Boost == nil, CreatedAt: c.CreatedAt, Id: c.Id}
}

type ScreeningReviewCaseMatchCounts struct {
	CaseId         string
	TotalMatches   int
	PendingMatches int
}

type ScreeningReviewCasesPage struct {
	Cases       []Case
	HasNextPage bool
	NextCursor  *ScreeningReviewCursor
}
