package mocks

import (
	"context"

	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

type CaseEditor struct {
	mock.Mock
}

func (m *CaseEditor) CreateCase(
	ctx context.Context,
	tx repositories.Transaction,
	userId string,
	createCaseAttributes models.CreateCaseAttributes,
	fromEndUser bool,
) (models.Case, error) {
	args := m.Called(ctx, tx, userId, createCaseAttributes, fromEndUser)
	return args.Get(0).(models.Case), args.Error(1)
}

func (m *CaseEditor) PerformCaseActionSideEffects(ctx context.Context, tx repositories.Transaction, caseModel models.Case) error {
	args := m.Called(ctx, tx, caseModel)
	return args.Error(0)
}

func (m *CaseEditor) CloseCaseIfScreeningsAllNoHit(
	ctx context.Context,
	tx repositories.Transaction,
	userId, caseId string,
) (*models.CaseClosure, error) {
	args := m.Called(ctx, tx, userId, caseId)
	return args.Get(0).(*models.CaseClosure), args.Error(1)
}

func (m *CaseEditor) TrackCaseClosure(ctx context.Context, closure models.CaseClosure) {
	m.Called(ctx, closure)
}
