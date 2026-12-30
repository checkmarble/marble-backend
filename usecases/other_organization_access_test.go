package usecases

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	ops "github.com/go-faker/faker/v4/pkg/options"
	"github.com/google/uuid"
	"github.com/pashagolub/pgxmock/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/checkmarble/marble-backend/utils"
)

type caseDecisionsStub struct {
	repositories.DecisionRepository
	getter decisionGetter
}

func (s caseDecisionsStub) DecisionsById(ctx context.Context, exec repositories.Executor, ids []string) ([]models.Decision, error) {
	return s.getter.DecisionsById(ctx, exec, ids)
}

// Resources of another organization are refused before looking at their state, with the same public
// details as resources that do not exist. Otherwise, the public API reveals that they exist.
func TestResourcesOfAnotherOrganizationLookMissing(t *testing.T) {
	creds := models.Credentials{
		ActorIdentity:  models.Identity{ApiKeyId: uuid.NewString()},
		OrganizationId: uuid.New(),
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.API_CLIENT}),
	}
	enforceSecurity := security.NewEnforceSecurity(creds)
	ctx := context.WithValue(t.Context(), utils.ContextKeyCredentials, creds)

	// The decision has no case and no pivot value.
	decision := models.Decision{DecisionId: uuid.New(), OrganizationId: uuid.New()}
	decisionId := decision.DecisionId.String()
	decisions := new(mocks.CaseRepository)
	decisions.On("DecisionsById", mock.Anything, mock.Anything, []string{decisionId}).
		Return([]models.Decision{decision}, nil)

	screeningUsecase, exec := buildScreeningUsecaseMock()
	screeningUsecase.enforceSecurityDecision = &security.EnforceSecurityDecisionImpl{
		EnforceSecurity: enforceSecurity, Credentials: creds,
	}
	screeningUsecase.enforceSecurityCase = &security.EnforceSecurityCaseImpl{
		EnforceSecurity: enforceSecurity, Credentials: creds,
	}

	tests := []struct {
		name    string
		access  func() error
		details []string
	}{
		{
			"add a decision to a case",
			func() error {
				usecase := CaseUseCase{decisionRepository: caseDecisionsStub{getter: decisions}}
				return usecase.validateDecisions(ctx, nil, creds.OrganizationId, []string{decisionId})
			},
			[]string{"some of the provided decisions do not exist"},
		},
		{
			"snooze a decision without a pivot value",
			func() error {
				usecase := RuleSnoozeUsecase{
					decisionGetter:  decisions,
					executorFactory: executor_factory.NewExecutorFactoryStub(),
					enforceSecurity: enforceSecurity,
				}
				_, err := usecase.SnoozeDecisionWithoutCase(ctx, models.SnoozeDecisionInput{DecisionId: decisionId, Duration: "1h"})
				return err
			},
			[]string{"decision " + decisionId + " not found"},
		},
		{
			"list the screenings of a decision",
			func() error {
				_, err := screeningUsecase.ListScreenings(ctx, decisionId, false)
				return err
			},
			[]string{"requested decision does not exist"},
		},
		{
			"review a match of an archived screening",
			func() error {
				_, screeningRow := utils.FakeStruct[dbmodels.DBScreeningAndConfig](
					ops.WithCustomFieldProvider("IsArchived", func() (any, error) { return true, nil }))
				exec.Mock.ExpectQuery("SELECT .* FROM screening_matches").WithArgs("matchid").
					WillReturnRows(pgxmock.NewRows(dbmodels.SelectScreeningMatchesColumn).
						AddRow(mockScreeningMatchRow("pending")...))
				exec.Mock.ExpectQuery("SELECT .* FROM screenings").WithArgs("screening_id").
					WillReturnRows(pgxmock.NewRows(dbmodels.SelectScreeningAndConfigColumn).AddRow(screeningRow...))
				_, err := screeningUsecase.UpdateMatchStatus(ctx, models.ScreeningMatchUpdate{MatchId: "matchid"})
				return err
			},
			nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.access()

			assert.ErrorIs(t, err, models.OtherOrganizationError)
			assert.Equal(t, tt.details, errors.GetAllDetails(err))
		})
	}
}
