package dto

import (
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestScreeningReviewCursor_RoundTripsThroughQuery(t *testing.T) {
	cursor := models.ScreeningReviewCursor{
		BoostIsNull: false,
		CreatedAt:   time.Date(2026, 12, 8, 11, 5, 41, 123456000, time.UTC),
		Id:          uuid.NewString(),
	}
	encoded := AdaptScreeningReviewCasesPageDto(models.ScreeningReviewCasesPage{NextCursor: &cursor}).NextCursor
	require.NotNil(t, encoded)

	params, err := ScreeningReviewCasesQuery{Cursor: *encoded}.Parse(uuid.New(), models.UserId(uuid.NewString()))

	require.NoError(t, err)
	require.NotNil(t, params.Cursor)
	require.Equal(t, cursor.BoostIsNull, params.Cursor.BoostIsNull)
	require.True(t, cursor.CreatedAt.Equal(params.Cursor.CreatedAt))
	require.Equal(t, cursor.Id, params.Cursor.Id)
}

func TestScreeningReviewCasesQuery_CanonicalizesIds(t *testing.T) {
	assigneeId := uuid.New()
	cursor := models.ScreeningReviewCursor{CreatedAt: time.Now().UTC(), Id: uuid.NewString()}
	encoded := AdaptScreeningReviewCasesPageDto(models.ScreeningReviewCasesPage{NextCursor: &cursor}).NextCursor
	require.NotNil(t, encoded)
	decoded, err := DecodeScreeningReviewCursor(*encoded)
	require.NoError(t, err)
	require.Equal(t, cursor.Id, decoded.Id)

	urnCursor := cursor
	urnCursor.Id = "urn:uuid:" + cursor.Id
	encodedUrn := AdaptScreeningReviewCasesPageDto(models.ScreeningReviewCasesPage{NextCursor: &urnCursor}).NextCursor

	params, err := ScreeningReviewCasesQuery{
		AssigneeId: models.UserId("urn:uuid:" + assigneeId.String()),
		Cursor:     *encodedUrn,
	}.Parse(uuid.New(), "")

	require.NoError(t, err)
	require.Equal(t, models.UserId(assigneeId.String()), params.AssigneeId)
	require.Equal(t, cursor.Id, params.Cursor.Id)
}

func TestScreeningReviewCasesQuery_RequiresAssigneeWithoutCallerUser(t *testing.T) {
	_, err := ScreeningReviewCasesQuery{}.Parse(uuid.New(), "")
	require.ErrorIs(t, err, models.BadParameterError)
}

func TestScreeningReviewCasesQuery_RejectsMalformedInput(t *testing.T) {
	for name, query := range map[string]ScreeningReviewCasesQuery{
		"cursor":      {Cursor: "not-a-cursor"},
		"assignee_id": {AssigneeId: "not-a-user"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := query.Parse(uuid.New(), models.UserId(uuid.NewString()))
			require.ErrorIs(t, err, models.BadParameterError)
		})
	}
}
