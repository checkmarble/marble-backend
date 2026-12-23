package usecases

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/security"
)

func TestUpdateCustomList_ChecksAccessWithoutChanges(t *testing.T) {
	list := models.CustomList{Id: uuid.NewString(), OrganizationId: uuid.New()}
	creds := models.Credentials{
		OrganizationId: uuid.New(),
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
	}

	tx := new(mocks.Transaction)
	transactionFactory := &mocks.TransactionFactory{TxMock: tx}
	transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
	repository := new(mocks.CustomListRepository)
	repository.On("GetCustomListById", tx, list.Id, false).Return(list, nil)

	usecase := CustomListUseCase{
		enforceSecurity: &security.EnforceSecurityCustomListImpl{
			EnforceSecurity: security.NewEnforceSecurity(creds),
			Credentials:     creds,
		},
		transactionFactory:   transactionFactory,
		CustomListRepository: repository,
	}

	_, err := usecase.UpdateCustomList(t.Context(), models.UpdateCustomListInput{Id: list.Id})

	require.ErrorIs(t, err, models.ForbiddenError)
}
