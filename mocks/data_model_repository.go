package mocks

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
)

type DataModelRepository struct {
	mock.Mock
}

func (d *DataModelRepository) GetDataModel(
	ctx context.Context,
	exec repositories.Executor,
	organizationId uuid.UUID,
	fetchEnumValues bool,
	useCache bool,
) (models.DataModel, error) {
	args := d.Called(ctx, exec, organizationId, fetchEnumValues, useCache)
	return args.Get(0).(models.DataModel), args.Error(1)
}

func (d *DataModelRepository) DeleteDataModel(ctx context.Context, exec repositories.Executor, organizationId uuid.UUID) error {
	args := d.Called(ctx, exec, organizationId)
	return args.Error(0)
}

func (d *DataModelRepository) CreateDataModelTable(
	ctx context.Context,
	exec repositories.Executor,
	organizationId uuid.UUID,
	tableID string,
	input models.CreateTableInput,
) error {
	args := d.Called(ctx, exec, organizationId, tableID, input)
	return args.Error(0)
}

func (d *DataModelRepository) UpdateDataModelTable(
	ctx context.Context,
	exec repositories.Executor,
	tableID string,
	description *string,
	ftmEntity pure_utils.Null[models.FollowTheMoneyEntity],
	alias pure_utils.Null[string],
	semanticType pure_utils.Null[models.SemanticType],
	captionField pure_utils.Null[string],
	primaryOrderingField pure_utils.Null[string],
	metadata *json.RawMessage,
	lifecycle *models.TableLifecycle,
) error {
	args := d.Called(ctx, exec, tableID, description, ftmEntity, alias, semanticType, captionField, primaryOrderingField, metadata, lifecycle)
	return args.Error(0)
}

func (d *DataModelRepository) CreateDataModelField(
	ctx context.Context,
	exec repositories.Executor,
	organizationId uuid.UUID,
	tableID string,
	field models.CreateFieldInput,
) error {
	args := d.Called(ctx, exec, organizationId, tableID, field)
	return args.Error(0)
}

func (d *DataModelRepository) GetLinks(ctx context.Context, exec repositories.Executor, organizationID uuid.UUID) ([]models.LinkToSingle, error) {
	args := d.Called(ctx, exec, organizationID)
	return args.Get(0).([]models.LinkToSingle), args.Error(1)
}

func (d *DataModelRepository) GetDataModelTable(ctx context.Context, exec repositories.Executor, tableID string) (models.TableMetadata, error) {
	args := d.Called(ctx, exec, tableID)
	return args.Get(0).(models.TableMetadata), args.Error(1)
}

func (d *DataModelRepository) DataModelTableExistsByName(ctx context.Context, exec repositories.Executor, organizationId uuid.UUID, name string) (bool, error) {
	args := d.Called(ctx, exec, organizationId, name)
	return args.Bool(0), args.Error(1)
}

func (d *DataModelRepository) CreateDataModelLink(ctx context.Context, exec repositories.Executor, id string, link models.DataModelLinkCreateInput) error {
	args := d.Called(ctx, exec, id, link)
	return args.Error(0)
}

func (d *DataModelRepository) UpdateDataModelField(ctx context.Context, exec repositories.Executor,
	fieldID string, input models.UpdateFieldInput,
) error {
	args := d.Called(ctx, exec, fieldID, input)
	return args.Error(0)
}

func (d *DataModelRepository) GetDataModelField(ctx context.Context, exec repositories.Executor, fieldId string) (models.FieldMetadata, error) {
	args := d.Called(ctx, exec, fieldId)
	return args.Get(0).(models.FieldMetadata), args.Error(1)
}

func (d *DataModelRepository) CreatePivot(ctx context.Context, exec repositories.Executor, id string, pivot models.CreatePivotInput) error {
	args := d.Called(ctx, exec, id, pivot)
	return args.Error(0)
}

func (d *DataModelRepository) ListPivots(
	ctx context.Context,
	exec repositories.Executor,
	organizationId uuid.UUID,
	tableId *string,
	useCache bool,
	includeDeleted bool,
) ([]models.PivotMetadata, error) {
	args := d.Called(ctx, exec, organizationId, tableId, useCache, includeDeleted)
	if args.Error(1) != nil {
		return nil, args.Error(1)
	}
	if args.Get(0) == nil {
		return []models.PivotMetadata{}, nil
	}
	return args.Get(0).([]models.PivotMetadata), args.Error(1)
}

func (d *DataModelRepository) GetPivot(ctx context.Context, exec repositories.Executor, pivotId string) (models.PivotMetadata, error) {
	args := d.Called(ctx, exec, pivotId)
	return args.Get(0).(models.PivotMetadata), args.Error(1)
}

func (d *DataModelRepository) BatchInsertEnumValues(ctx context.Context, exec repositories.Executor, enumValues models.EnumValues, table models.Table) error {
	args := d.Called(ctx, exec, enumValues, table)
	return args.Error(0)
}

func (d *DataModelRepository) GetDataModelOptionsForTable(ctx context.Context,
	exec repositories.Executor, tableId string,
) (*models.DataModelOptions, error) {
	args := d.Called(ctx, exec, tableId)
	return args.Get(0).(*models.DataModelOptions), args.Error(1)
}

func (d *DataModelRepository) UpsertDataModelOptions(ctx context.Context, exec repositories.Executor,
	req models.UpdateDataModelOptionsRequest,
) (models.DataModelOptions, error) {
	args := d.Called(ctx, exec, req)
	return args.Get(0).(models.DataModelOptions), args.Error(1)
}

func (d *DataModelRepository) ArchiveDataModelTable(ctx context.Context, exec repositories.Executor, table models.TableMetadata) error {
	args := d.Called(ctx, exec, table)
	return args.Error(1)
}

func (d *DataModelRepository) DeleteDataModelTable(ctx context.Context, exec repositories.Executor, table models.TableMetadata) error {
	args := d.Called(ctx, exec, table)
	return args.Error(0)
}

func (d *DataModelRepository) ArchiveDataModelField(ctx context.Context, exec repositories.Executor,
	table models.TableMetadata, field models.FieldMetadata,
) error {
	args := d.Called(ctx, exec, table, field)
	return args.Error(1)
}

func (d *DataModelRepository) DeleteDataModelField(ctx context.Context, exec repositories.Executor,
	table models.TableMetadata, field models.FieldMetadata,
) error {
	args := d.Called(ctx, exec, table, field)
	return args.Error(0)
}

func (d *DataModelRepository) DeleteDataModelLink(ctx context.Context, exec repositories.Executor, id string) error {
	args := d.Called(ctx, exec, id)
	return args.Error(0)
}

func (d *DataModelRepository) DeleteDataModelPivot(ctx context.Context, exec repositories.Executor, id string) error {
	args := d.Called(ctx, exec, id)
	return args.Error(0)
}

func (d *DataModelRepository) SoftDeletePivot(ctx context.Context, exec repositories.Executor, id string) error {
	args := d.Called(ctx, exec, id)
	return args.Error(0)
}

func (d *DataModelRepository) RestorePivot(ctx context.Context, exec repositories.Executor, id string) error {
	args := d.Called(ctx, exec, id)
	return args.Error(0)
}

func (d *DataModelRepository) GetEntityAnnotations(ctx context.Context, exec repositories.Executor, req models.EntityAnnotationRequest) ([]models.EntityAnnotation, error) {
	args := d.Called(ctx, exec, req)
	return args.Get(0).([]models.EntityAnnotation), args.Error(1)
}

func (d *DataModelRepository) GetEntityAnnotationsForObjects(ctx context.Context, exec repositories.Executor,
	req models.EntityAnnotationRequestForObjects,
) (map[string][]models.EntityAnnotation, error) {
	args := d.Called(ctx, exec, req)
	return args.Get(0).(map[string][]models.EntityAnnotation), args.Error(1)
}
