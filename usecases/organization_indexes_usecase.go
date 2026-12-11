package usecases

import (
	"context"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type ClientDbIndexesLister interface {
	ListClientDbIndexes(ctx context.Context, exec repositories.Executor) ([]models.ClientDbIndex, error)
}

type OrganizationIndexesUsecase struct {
	executorFactory executor_factory.ExecutorFactory
	enforceSecurity security.EnforceSecurityOrganization
	indexesLister   ClientDbIndexesLister
}

func NewOrganizationIndexesUsecase(
	executorFactory executor_factory.ExecutorFactory,
	enforceSecurity security.EnforceSecurityOrganization,
	indexesLister ClientDbIndexesLister,
) OrganizationIndexesUsecase {
	return OrganizationIndexesUsecase{
		executorFactory: executorFactory,
		enforceSecurity: enforceSecurity,
		indexesLister:   indexesLister,
	}
}

func (usecase OrganizationIndexesUsecase) ListIndexes(ctx context.Context, organizationId uuid.UUID) ([]models.ClientDbIndex, error) {
	if err := usecase.enforceSecurity.ReadOrganization(organizationId); err != nil {
		return nil, errors.Wrap(err, "cannot read organization indexes")
	}

	exec, err := usecase.executorFactory.NewClientDbExecutor(ctx, organizationId)
	if err != nil {
		return nil, errors.Wrap(err, "cannot get client db executor")
	}

	return usecase.indexesLister.ListClientDbIndexes(ctx, exec)
}
