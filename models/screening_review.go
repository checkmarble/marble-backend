package models

import (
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
	OffsetId       string
	Limit          int
	MaxCases       int
}

type ScreeningReviewCaseMatchCounts struct {
	CaseId         string
	TotalMatches   int
	PendingMatches int
}

type ScreeningReviewCasesPage struct {
	Cases       []Case
	HasNextPage bool
	NextCursor  *string
}
