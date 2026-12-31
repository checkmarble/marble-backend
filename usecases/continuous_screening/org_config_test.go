package continuous_screening

import (
	"context"
	"testing"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
)

type OrgConfigTestSuite struct {
	suite.Suite
	enforceSecurity              *mocks.EnforceSecurity
	repository                   *mocks.ContinuousScreeningRepository
	clientDbRepository           *mocks.ContinuousScreeningClientDbRepository
	organizationSchemaRepository *mocks.OrganizationSchemaRepository
	screeningProvider            *mocks.OpenSanctionsRepository
	inboxReader                  *mocks.InboxReader
	inboxEditor                  *mocks.InboxEditor
	executorFactory              executor_factory.ExecutorFactoryStub
	transactionFactory           executor_factory.TransactionFactoryStub
	featureAccessReader          *mocks.FeatureAccessReader

	ctx      context.Context
	orgId    uuid.UUID
	configId uuid.UUID
	stableId uuid.UUID
	inboxId  uuid.UUID
}

func (suite *OrgConfigTestSuite) SetupTest() {
	suite.enforceSecurity = new(mocks.EnforceSecurity)
	suite.repository = new(mocks.ContinuousScreeningRepository)
	suite.clientDbRepository = new(mocks.ContinuousScreeningClientDbRepository)
	suite.organizationSchemaRepository = new(mocks.OrganizationSchemaRepository)
	suite.screeningProvider = new(mocks.OpenSanctionsRepository)
	suite.inboxReader = new(mocks.InboxReader)
	suite.inboxEditor = new(mocks.InboxEditor)
	suite.featureAccessReader = new(mocks.FeatureAccessReader)

	suite.executorFactory = executor_factory.NewExecutorFactoryStub()
	suite.transactionFactory = executor_factory.NewTransactionFactoryStub(suite.executorFactory)

	suite.ctx = context.Background()
	suite.orgId = uuid.MustParse("12345678-1234-1234-1234-123456789012")
	suite.configId = pure_utils.NewId()
	suite.stableId = pure_utils.NewId()
	suite.inboxId = pure_utils.NewId()
}

func (suite *OrgConfigTestSuite) makeUsecase() *ContinuousScreeningUsecase {
	return &ContinuousScreeningUsecase{
		executorFactory:              suite.executorFactory,
		transactionFactory:           suite.transactionFactory,
		enforceSecurity:              suite.enforceSecurity,
		enforceSecurityCase:          suite.enforceSecurity,
		enforceSecurityScreening:     suite.enforceSecurity,
		repository:                   suite.repository,
		clientDbRepository:           suite.clientDbRepository,
		organizationSchemaRepository: suite.organizationSchemaRepository,
		screeningProvider:            suite.screeningProvider,
		inboxReader:                  suite.inboxReader,
		inboxEditor:                  suite.inboxEditor,
		featureAccessReader:          suite.featureAccessReader,
	}
}

func (suite *OrgConfigTestSuite) AssertExpectations() {
	t := suite.T()
	suite.enforceSecurity.AssertExpectations(t)
	suite.repository.AssertExpectations(t)
	suite.clientDbRepository.AssertExpectations(t)
	suite.organizationSchemaRepository.AssertExpectations(t)
	suite.screeningProvider.AssertExpectations(t)
	suite.inboxReader.AssertExpectations(t)
	suite.inboxEditor.AssertExpectations(t)
	suite.featureAccessReader.AssertExpectations(t)
}

func TestOrgConfigTestSuite(t *testing.T) {
	suite.Run(t, new(OrgConfigTestSuite))
}

func (suite *OrgConfigTestSuite) TestCreateContinuousScreeningConfig_InvalidAlgorithm() {
	// Setup
	input := models.CreateContinuousScreeningConfig{
		OrgId:       suite.orgId,
		Algorithm:   "invalid-algorithm",
		ObjectTypes: []string{"transactions"},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", mock.Anything).Return(models.OpenSanctionAlgorithms{}, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.CreateContinuousScreeningConfig(suite.ctx, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "bad parameter")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestCreateContinuousScreeningConfig() {
	// Setup
	input := models.CreateContinuousScreeningConfig{
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Name:           "test-config",
		Description:    "test description",
		Algorithm:      "valid-algorithm",
		ObjectTypes:    []string{"transactions"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	ftmEntityValue := models.FollowTheMoneyEntityPerson
	ftmPropertyValue := models.FollowTheMoneyPropertyName
	table := models.Table{
		Name:      "transactions",
		FTMEntity: &ftmEntityValue,
		Fields: map[string]models.Field{
			"object_id": {
				Name:        "object_id",
				FTMProperty: &ftmPropertyValue,
			},
		},
	}

	dataModel := models.DataModel{
		Tables: map[string]models.Table{
			"transactions": table,
		},
	}

	expectedConfig := models.ContinuousScreeningConfig{
		Id:             suite.configId,
		StableId:       suite.stableId,
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Name:           "test-config",
		Description:    "test description",
		Algorithm:      "valid-algorithm",
		ObjectTypes:    []string{"transactions"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	algorithms := models.OpenSanctionAlgorithms{
		Algorithms: []models.OpenSanctionAlgorithm{
			{Name: "valid-algorithm"},
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.repository.On("GetOrganizationById", mock.Anything, mock.Anything, suite.orgId).
		Return(models.Organization{Id: suite.orgId}, nil)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", suite.ctx).Return(algorithms, nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningTable", mock.Anything,
		mock.Anything).Return(nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningAuditTable", mock.Anything,
		mock.Anything).Return(nil)
	suite.inboxReader.On("GetInboxById", mock.Anything, mock.Anything, suite.inboxId).Return(models.Inbox{
		Id: suite.inboxId, OrganizationId: suite.orgId, Status: models.InboxStatusActive,
	}, nil)
	suite.repository.On("CreateContinuousScreeningConfig", mock.Anything, mock.Anything, mock.MatchedBy(func(
		config models.CreateContinuousScreeningConfig,
	) bool {
		return config.OrgId == input.OrgId && config.StableId != uuid.Nil && config.Algorithm == input.Algorithm
	})).Return(expectedConfig, nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.CreateContinuousScreeningConfig(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(expectedConfig, result)
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestCreateContinuousScreeningConfig_EmptyObjectTypes() {
	// Setup
	input := models.CreateContinuousScreeningConfig{
		OrgId:       suite.orgId,
		Algorithm:   "valid-algorithm",
		ObjectTypes: []string{}, // Empty object types
	}

	algorithms := models.OpenSanctionAlgorithms{
		Algorithms: []models.OpenSanctionAlgorithm{
			{Name: "valid-algorithm"},
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", suite.ctx).Return(algorithms, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.CreateContinuousScreeningConfig(suite.ctx, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "object_types cannot be empty")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestCreateContinuousScreeningConfig_NonEmptyObjectTypes() {
	// Setup
	input := models.CreateContinuousScreeningConfig{
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Name:           "test-config-multi",
		Description:    "test description multi",
		Algorithm:      "valid-algorithm",
		ObjectTypes:    []string{"transactions", "customers"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	ftmEntityValue := models.FollowTheMoneyEntityPerson
	ftmPropertyValue := models.FollowTheMoneyPropertyName
	tables := map[string]models.Table{
		"transactions": {
			Name:      "transactions",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
		"customers": {
			Name:      "customers",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
	}

	dataModel := models.DataModel{
		Tables: tables,
	}

	expectedConfig := models.ContinuousScreeningConfig{
		Id:             suite.configId,
		StableId:       suite.stableId,
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Name:           "test-config-multi",
		Description:    "test description multi",
		Algorithm:      "valid-algorithm",
		ObjectTypes:    []string{"transactions", "customers"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	algorithms := models.OpenSanctionAlgorithms{
		Algorithms: []models.OpenSanctionAlgorithm{
			{Name: "valid-algorithm"},
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.repository.On("GetOrganizationById", mock.Anything, mock.Anything, suite.orgId).
		Return(models.Organization{Id: suite.orgId}, nil)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", suite.ctx).Return(algorithms, nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningTable", mock.Anything, mock.Anything).Return(nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningAuditTable", mock.Anything,
		mock.Anything).Return(nil)
	suite.inboxReader.On("GetInboxById", mock.Anything, mock.Anything, suite.inboxId).Return(models.Inbox{
		Id: suite.inboxId, OrganizationId: suite.orgId, Status: models.InboxStatusActive,
	}, nil)
	suite.repository.On("CreateContinuousScreeningConfig", mock.Anything, mock.Anything, mock.MatchedBy(func(
		config models.CreateContinuousScreeningConfig,
	) bool {
		return config.OrgId == input.OrgId && config.StableId != uuid.Nil && config.Algorithm == input.Algorithm
	})).Return(expectedConfig, nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.CreateContinuousScreeningConfig(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(expectedConfig, result)
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestUpdateContinuousScreeningConfig_InvalidAlgorithm() {
	// Setup
	invalidAlgorithm := "invalid-algorithm"
	input := models.UpdateContinuousScreeningConfig{
		Algorithm: &invalidAlgorithm,
	}

	existingConfig := models.ContinuousScreeningConfig{
		Id:          suite.configId,
		OrgId:       suite.orgId,
		Algorithm:   "existing-algorithm",
		ObjectTypes: []string{"transactions"},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.repository.On("GetContinuousScreeningConfigByStableId", mock.Anything, mock.Anything,
		suite.stableId).Return(existingConfig, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", mock.Anything).Return(models.OpenSanctionAlgorithms{}, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.UpdateContinuousScreeningConfig(suite.ctx, suite.stableId, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "bad parameter")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestUpdateContinuousScreeningConfig_ValidAlgorithm() {
	// Setup
	validAlgorithm := "valid-algorithm"
	input := models.UpdateContinuousScreeningConfig{
		Algorithm: &validAlgorithm,
	}

	existingConfig := models.ContinuousScreeningConfig{
		Id:          suite.configId,
		OrgId:       suite.orgId,
		Algorithm:   "existing-algorithm",
		ObjectTypes: []string{"transactions"},
	}

	updatedConfig := models.ContinuousScreeningConfig{
		Id:          suite.configId,
		OrgId:       suite.orgId,
		Algorithm:   "valid-algorithm",
		ObjectTypes: []string{"transactions"},
	}

	algorithms := models.OpenSanctionAlgorithms{
		Algorithms: []models.OpenSanctionAlgorithm{
			{Name: "valid-algorithm"},
		},
	}

	ftmEntityValue := models.FollowTheMoneyEntityPerson
	ftmPropertyValue := models.FollowTheMoneyPropertyName
	table := models.Table{
		Name:      "transactions",
		FTMEntity: &ftmEntityValue,
		Fields: map[string]models.Field{
			"object_id": {
				Name:        "object_id",
				FTMProperty: &ftmPropertyValue,
			},
		},
	}

	dataModel := models.DataModel{
		Tables: map[string]models.Table{
			"transactions": table,
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.repository.On("GetContinuousScreeningConfigByStableId", mock.Anything, mock.Anything,
		suite.stableId).Return(existingConfig, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", suite.ctx).Return(algorithms, nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)
	suite.repository.On("UpdateContinuousScreeningConfig", mock.Anything, mock.Anything,
		suite.configId, models.UpdateContinuousScreeningConfig{Enabled: utils.Ptr(false)}).Return(existingConfig, nil)
	suite.repository.On("CreateContinuousScreeningConfig", mock.Anything, mock.Anything,
		mock.Anything).Return(updatedConfig, nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningConfig(suite.ctx, suite.stableId, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedConfig, result)
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestUpdateContinuousScreeningConfig_RemoveObjectTypes() {
	// Setup - removing object types (should succeed)
	newObjectTypes := []string{"transactions"} // Removing "customers"
	input := models.UpdateContinuousScreeningConfig{
		ObjectTypes: &newObjectTypes,
	}

	existingConfig := models.ContinuousScreeningConfig{
		Id:          suite.configId,
		OrgId:       suite.orgId,
		Algorithm:   "existing-algorithm",
		ObjectTypes: []string{"transactions", "customers"}, // Original has both
	}

	ftmEntityValue := models.FollowTheMoneyEntityPerson
	ftmPropertyValue := models.FollowTheMoneyPropertyName
	tables := map[string]models.Table{
		"transactions": {
			Name:      "transactions",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
		"customers": {
			Name:      "customers",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
	}

	dataModel := models.DataModel{
		Tables: tables,
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.repository.On("GetContinuousScreeningConfigByStableId", mock.Anything, mock.Anything,
		suite.stableId).Return(existingConfig, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.UpdateContinuousScreeningConfig(suite.ctx, suite.stableId, input)

	// Assert
	suite.ErrorContains(err, "removing object types is not allowed during update")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestUpdateContinuousScreeningConfig_AddObjectTypes() {
	// Setup - adding new object types (should succeed)
	newObjectTypes := []string{"transactions", "customers", "accounts"} // Adding "accounts"
	input := models.UpdateContinuousScreeningConfig{
		ObjectTypes: &newObjectTypes,
	}

	existingConfig := models.ContinuousScreeningConfig{
		Id:          suite.configId,
		OrgId:       suite.orgId,
		Algorithm:   "existing-algorithm",
		ObjectTypes: []string{"transactions", "customers"}, // Original has both
	}

	ftmEntityValue := models.FollowTheMoneyEntityPerson
	ftmPropertyValue := models.FollowTheMoneyPropertyName
	tables := map[string]models.Table{
		"transactions": {
			Name:      "transactions",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
		"customers": {
			Name:      "customers",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
		"accounts": {
			Name:      "accounts",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
	}

	dataModel := models.DataModel{
		Tables: tables,
	}

	updatedConfig := models.ContinuousScreeningConfig{
		Id:          suite.configId,
		OrgId:       suite.orgId,
		Algorithm:   "existing-algorithm",
		ObjectTypes: []string{"transactions", "customers", "accounts"},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.repository.On("GetContinuousScreeningConfigByStableId", mock.Anything, mock.Anything,
		suite.stableId).Return(existingConfig, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)
	suite.repository.On("UpdateContinuousScreeningConfig", mock.Anything, mock.Anything,
		suite.configId, models.UpdateContinuousScreeningConfig{Enabled: utils.Ptr(false)}).Return(existingConfig, nil)
	suite.repository.On("CreateContinuousScreeningConfig", mock.Anything, mock.Anything,
		mock.Anything).Return(updatedConfig, nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningConfig(suite.ctx, suite.stableId, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedConfig, result)
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestUpdateContinuousScreeningConfig_PreservesStableId() {
	// Setup - updating config should create new record with same stable ID
	input := models.UpdateContinuousScreeningConfig{
		Name: utils.Ptr("updated name"),
	}

	existingConfig := models.ContinuousScreeningConfig{
		Id:          suite.configId,
		StableId:    suite.stableId,
		OrgId:       suite.orgId,
		Name:        "original name",
		Algorithm:   "existing-algorithm",
		ObjectTypes: []string{"transactions"},
		InboxId:     suite.inboxId,
	}

	// Expected result - new config with same stable ID but new ID
	updatedConfig := models.ContinuousScreeningConfig{
		Id:             pure_utils.NewId(), // New ID
		StableId:       suite.stableId,     // Same stable ID
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Name:           "updated name",
		Algorithm:      "existing-algorithm",
		ObjectTypes:    []string{"transactions"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	ftmEntityValue := models.FollowTheMoneyEntityPerson
	ftmPropertyValue := models.FollowTheMoneyPropertyName
	table := models.Table{
		Name:      "transactions",
		FTMEntity: &ftmEntityValue,
		Fields: map[string]models.Field{
			"object_id": {
				Name:        "object_id",
				FTMProperty: &ftmPropertyValue,
			},
		},
	}

	dataModel := models.DataModel{
		Tables: map[string]models.Table{
			"transactions": table,
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.repository.On("GetContinuousScreeningConfigByStableId", mock.Anything, mock.Anything,
		suite.stableId).Return(existingConfig, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)
	suite.repository.On("UpdateContinuousScreeningConfig", mock.Anything, mock.Anything,
		suite.configId, models.UpdateContinuousScreeningConfig{Enabled: utils.Ptr(false)}).Return(existingConfig, nil)
	suite.repository.On("CreateContinuousScreeningConfig", mock.Anything, mock.Anything, mock.Anything).Return(
		updatedConfig, nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningConfig(suite.ctx, suite.stableId, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedConfig.Id, result.Id)     // New ID
	suite.Equal(suite.stableId, result.StableId) // Same stable ID
	suite.Equal("updated name", result.Name)     // Updated name
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestCreateContinuousScreeningConfig_TableMissingFTMEntity() {
	// Setup - table without FTM entity
	input := models.CreateContinuousScreeningConfig{
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Algorithm:      "valid-algorithm",
		ObjectTypes:    []string{"transactions"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	ftmPropertyValue := models.FollowTheMoneyPropertyName
	table := models.Table{
		Name:      "transactions",
		FTMEntity: nil, // Missing FTM entity
		Fields: map[string]models.Field{
			"object_id": {
				Name:        "object_id",
				FTMProperty: &ftmPropertyValue,
			},
		},
	}

	dataModel := models.DataModel{
		Tables: map[string]models.Table{
			"transactions": table,
		},
	}

	algorithms := models.OpenSanctionAlgorithms{
		Algorithms: []models.OpenSanctionAlgorithm{
			{Name: "valid-algorithm"},
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.repository.On("GetOrganizationById", mock.Anything, mock.Anything, suite.orgId).
		Return(models.Organization{Id: suite.orgId}, nil)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", suite.ctx).Return(algorithms, nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningTable", mock.Anything, mock.Anything).Return(nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningAuditTable", mock.Anything, mock.Anything).Return(nil)
	suite.inboxReader.On("GetInboxById", mock.Anything, mock.Anything, suite.inboxId).Return(models.Inbox{
		Id: suite.inboxId, OrganizationId: suite.orgId, Status: models.InboxStatusActive,
	}, nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.CreateContinuousScreeningConfig(suite.ctx, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "table is not configured for the use case")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestCreateContinuousScreeningConfig_TableMissingFTMProperty() {
	// Setup - table with field missing FTM property
	input := models.CreateContinuousScreeningConfig{
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Algorithm:      "valid-algorithm",
		ObjectTypes:    []string{"transactions"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	ftmEntityValue := models.FollowTheMoneyEntityPerson
	table := models.Table{
		Name:      "transactions",
		FTMEntity: &ftmEntityValue,
		Fields: map[string]models.Field{
			"object_id": {
				Name:        "object_id",
				FTMProperty: nil, // Missing FTM property
			},
		},
	}

	dataModel := models.DataModel{
		Tables: map[string]models.Table{
			"transactions": table,
		},
	}

	algorithms := models.OpenSanctionAlgorithms{
		Algorithms: []models.OpenSanctionAlgorithm{
			{Name: "valid-algorithm"},
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.repository.On("GetOrganizationById", mock.Anything, mock.Anything, suite.orgId).
		Return(models.Organization{Id: suite.orgId}, nil)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", suite.ctx).Return(algorithms, nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningTable", mock.Anything, mock.Anything).Return(nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningAuditTable", mock.Anything, mock.Anything).Return(nil)
	suite.inboxReader.On("GetInboxById", mock.Anything, mock.Anything, suite.inboxId).Return(models.Inbox{
		Id: suite.inboxId, OrganizationId: suite.orgId, Status: models.InboxStatusActive,
	}, nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.CreateContinuousScreeningConfig(suite.ctx, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "table's fields are not configured for the use case")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestCreateContinuousScreeningConfig_ObjectTypeNotFound() {
	// Setup - object type doesn't exist in data model
	input := models.CreateContinuousScreeningConfig{
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Algorithm:      "valid-algorithm",
		ObjectTypes:    []string{"nonexistent_table"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	dataModel := models.DataModel{
		Tables: map[string]models.Table{
			// Empty tables map - the nonexistent_table won't be found
		},
	}

	algorithms := models.OpenSanctionAlgorithms{
		Algorithms: []models.OpenSanctionAlgorithm{
			{Name: "valid-algorithm"},
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.repository.On("GetOrganizationById", mock.Anything, mock.Anything, suite.orgId).
		Return(models.Organization{Id: suite.orgId}, nil)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", suite.ctx).Return(algorithms, nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningTable", mock.Anything, mock.Anything).Return(nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningAuditTable", mock.Anything, mock.Anything).Return(nil)
	suite.inboxReader.On("GetInboxById", mock.Anything, mock.Anything, suite.inboxId).Return(models.Inbox{
		Id: suite.inboxId, OrganizationId: suite.orgId, Status: models.InboxStatusActive,
	}, nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.CreateContinuousScreeningConfig(suite.ctx, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "table nonexistent_table not found in data model")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestCreateContinuousScreeningConfig_InboxNotActive() {
	// Setup
	input := models.CreateContinuousScreeningConfig{
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Name:           "test-config",
		Description:    "test description",
		Algorithm:      "valid-algorithm",
		ObjectTypes:    []string{"transactions"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	algorithms := models.OpenSanctionAlgorithms{
		Algorithms: []models.OpenSanctionAlgorithm{
			{Name: "valid-algorithm"},
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.repository.On("GetOrganizationById", mock.Anything, mock.Anything, suite.orgId).
		Return(models.Organization{Id: suite.orgId}, nil)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", suite.ctx).Return(algorithms, nil)

	// Mock for processObjectTypes
	suite.clientDbRepository.On("CreateInternalContinuousScreeningTable", mock.Anything, mock.Anything).Return(nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningAuditTable", mock.Anything,
		mock.Anything).Return(nil)

	suite.inboxReader.On("GetInboxById", mock.Anything, mock.Anything, suite.inboxId).Return(models.Inbox{
		Id:             suite.inboxId,
		OrganizationId: suite.orgId,
		Status:         models.InboxStatusInactive, // Inbox is not active
	}, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.CreateContinuousScreeningConfig(suite.ctx, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "inbox is not active")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestCreateContinuousScreeningConfig_InboxNotFound() {
	// Setup
	input := models.CreateContinuousScreeningConfig{
		OrgId:          suite.orgId,
		InboxId:        suite.inboxId,
		Name:           "test-config",
		Description:    "test description",
		Algorithm:      "valid-algorithm",
		ObjectTypes:    []string{"transactions"},
		Datasets:       []string{"default"},
		MatchThreshold: 80,
		MatchLimit:     100,
	}

	algorithms := models.OpenSanctionAlgorithms{
		Algorithms: []models.OpenSanctionAlgorithm{
			{Name: "valid-algorithm"},
		},
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.repository.On("GetOrganizationById", mock.Anything, mock.Anything, suite.orgId).
		Return(models.Organization{Id: suite.orgId}, nil)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.screeningProvider.On("GetAlgorithms", suite.ctx).Return(algorithms, nil)

	// Mock for processObjectTypes
	suite.clientDbRepository.On("CreateInternalContinuousScreeningTable", mock.Anything, mock.Anything).Return(nil)
	suite.clientDbRepository.On("CreateInternalContinuousScreeningAuditTable", mock.Anything,
		mock.Anything).Return(nil)

	suite.inboxReader.On("GetInboxById", mock.Anything, mock.Anything, suite.inboxId).Return(models.Inbox{}, models.NotFoundError)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.CreateContinuousScreeningConfig(suite.ctx, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "inbox not found for the organization")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestUpdateContinuousScreeningConfig_AddNonExistentObjectType() {
	// Setup - adding an object type that doesn't exist in data model
	newObjectTypes := []string{"transactions", "nonexistent_table"} // nonexistent_table doesn't exist
	input := models.UpdateContinuousScreeningConfig{
		ObjectTypes: &newObjectTypes,
	}

	existingConfig := models.ContinuousScreeningConfig{
		Id:          suite.configId,
		OrgId:       suite.orgId,
		Algorithm:   "existing-algorithm",
		ObjectTypes: []string{"transactions"},
	}

	ftmEntityValue := models.FollowTheMoneyEntityPerson
	ftmPropertyValue := models.FollowTheMoneyPropertyName
	tables := map[string]models.Table{
		"transactions": {
			Name:      "transactions",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
		// Note: nonexistent_table is not in the tables map
	}

	dataModel := models.DataModel{
		Tables: tables,
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.repository.On("GetContinuousScreeningConfigByStableId", mock.Anything, mock.Anything,
		suite.stableId).Return(existingConfig, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.UpdateContinuousScreeningConfig(suite.ctx, suite.stableId, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "table nonexistent_table not found in data model")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestUpdateContinuousScreeningConfig_AddInvalidTable() {
	// Setup - adding a table that has missing FTM entity
	newObjectTypes := []string{"transactions", "customers", "invalid_table"} // Adding "invalid_table" which has no FTM entity
	input := models.UpdateContinuousScreeningConfig{
		ObjectTypes: &newObjectTypes,
	}

	existingConfig := models.ContinuousScreeningConfig{
		Id:          suite.configId,
		OrgId:       suite.orgId,
		Algorithm:   "existing-algorithm",
		ObjectTypes: []string{"transactions", "customers"},
	}

	ftmEntityValue := models.FollowTheMoneyEntityPerson
	ftmPropertyValue := models.FollowTheMoneyPropertyName
	tables := map[string]models.Table{
		"transactions": {
			Name:      "transactions",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
		"customers": {
			Name:      "customers",
			FTMEntity: &ftmEntityValue,
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
		"invalid_table": {
			Name:      "invalid_table",
			FTMEntity: nil, // Missing FTM entity
			Fields: map[string]models.Field{
				"object_id": {
					Name:        "object_id",
					FTMProperty: &ftmPropertyValue,
				},
			},
		},
	}

	dataModel := models.DataModel{
		Tables: tables,
	}

	// Mock expectations
	suite.enforceSecurity.On("OrgId").Return(suite.orgId)
	suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
		suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
		ContinuousScreening: models.Allowed,
	}, nil)
	suite.repository.On("GetContinuousScreeningConfigByStableId", mock.Anything, mock.Anything,
		suite.stableId).Return(existingConfig, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
	suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).Return(dataModel, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.UpdateContinuousScreeningConfig(suite.ctx, suite.stableId, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "table is not configured for the use case")
	suite.AssertExpectations()
}

func (suite *OrgConfigTestSuite) TestUpdateContinuousScreeningConfig_OnlyFilters() {
	input := models.UpdateContinuousScreeningConfig{
		Filters: &models.ScreeningConfigFilters{
			Sanctions: &models.ScreeningConfigFilter{Enabled: true, Datasets: []string{"ds_1", "ds_2"}},
		},
	}

	tests := []struct {
		name             string
		currentDatasets  []string
		currentFilters   models.ScreeningConfigFilters
		createNewVersion bool
	}{
		{
			name: "different filters",
			currentFilters: models.ScreeningConfigFilters{
				Sanctions: &models.ScreeningConfigFilter{Enabled: true, Datasets: []string{"ds_1", "ds_2"}},
				Peps:      &models.ScreeningConfigFilter{Enabled: true, Datasets: []string{"ds_3"}},
			},
			createNewVersion: true,
		},
		{
			name: "same filters in another order",
			currentFilters: models.ScreeningConfigFilters{
				Sanctions: &models.ScreeningConfigFilter{Enabled: true, Datasets: []string{"ds_2", "ds_1"}},
			},
		},
		{
			name:            "same filters on a legacy config with only datasets",
			currentDatasets: []string{"ds_1", "ds_2"},
		},
	}

	for _, tt := range tests {
		suite.Run(tt.name, func() {
			suite.SetupTest()

			existingConfig := models.ContinuousScreeningConfig{
				Id:       suite.configId,
				StableId: suite.stableId,
				OrgId:    suite.orgId,
				Provider: models.ScreeningProviderOpenSanctions,
				Datasets: tt.currentDatasets,
				Filters:  tt.currentFilters,
			}
			newConfig := models.ContinuousScreeningConfig{Id: pure_utils.NewId()}

			suite.enforceSecurity.On("OrgId").Return(suite.orgId)
			suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
				suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
				ContinuousScreening: models.Allowed,
			}, nil)
			suite.repository.On("GetContinuousScreeningConfigByStableId", mock.Anything, mock.Anything,
				suite.stableId).Return(existingConfig, nil)
			suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
			suite.screeningProvider.On("GetCatalog", mock.Anything, mock.Anything).Return(models.OpenSanctionsCatalog{
				Sections: []models.OpenSanctionsCatalogSection{{
					Datasets: []models.OpenSanctionsCatalogDataset{
						{Name: "ds_1", Tags: []string{"sanction"}},
						{Name: "ds_2", Tags: []string{"sanction"}},
					},
				}},
			}, nil).Maybe()
			suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).
				Return(models.DataModel{}, nil).Maybe()
			suite.repository.On("UpdateContinuousScreeningConfig", mock.Anything, mock.Anything, suite.configId,
				models.UpdateContinuousScreeningConfig{Enabled: utils.Ptr(false)}).Return(existingConfig, nil).Maybe()
			suite.repository.On("CreateContinuousScreeningConfig", mock.Anything, mock.Anything,
				mock.MatchedBy(func(created models.CreateContinuousScreeningConfig) bool {
					return suite.Equal(*input.Filters, created.Filters)
				})).Return(newConfig, nil).Maybe()

			result, err := suite.makeUsecase().UpdateContinuousScreeningConfig(suite.ctx, suite.stableId, input)

			suite.NoError(err)
			if tt.createNewVersion {
				suite.Equal(newConfig.Id, result.Id)
			} else {
				suite.Equal(suite.configId, result.Id)
			}
		})
	}
}

// The mapping is saved in the data model, not in the config, so it never needs a new config version.
func (suite *OrgConfigTestSuite) TestUpdateContinuousScreeningConfig_OnlyMappingConfigs() {
	fieldId := pure_utils.NewId()
	input := models.UpdateContinuousScreeningConfig{
		MappingConfigs: []models.ContinuousScreeningMappingConfig{{
			ObjectType: "transactions",
			FtmEntity:  models.FollowTheMoneyEntityPerson,
			ObjectFieldMappings: []models.ContinuousScreeningMappingField{
				{ObjectFieldId: fieldId, FtmProperty: models.FollowTheMoneyPropertyName},
			},
		}},
	}

	tests := []struct {
		name            string
		currentProperty *models.FollowTheMoneyProperty
		savesMapping    bool
	}{
		{
			name:            "mapping already in the data model",
			currentProperty: utils.Ptr(models.FollowTheMoneyPropertyName),
		},
		{
			name:         "new field mapping",
			savesMapping: true,
		},
	}

	for _, tt := range tests {
		suite.Run(tt.name, func() {
			suite.SetupTest()

			existingConfig := models.ContinuousScreeningConfig{
				Id:          suite.configId,
				StableId:    suite.stableId,
				OrgId:       suite.orgId,
				ObjectTypes: []string{"transactions"},
			}

			suite.enforceSecurity.On("OrgId").Return(suite.orgId)
			suite.featureAccessReader.On("GetOrganizationFeatureAccess", mock.Anything,
				suite.orgId, (*models.UserId)(nil)).Return(models.OrganizationFeatureAccess{
				ContinuousScreening: models.Allowed,
			}, nil)
			suite.repository.On("GetContinuousScreeningConfigByStableId", mock.Anything, mock.Anything,
				suite.stableId).Return(existingConfig, nil)
			suite.enforceSecurity.On("WriteContinuousScreeningConfig", suite.orgId).Return(nil)
			suite.repository.On("GetDataModel", mock.Anything, mock.Anything, suite.orgId, false, false).
				Return(models.DataModel{Tables: map[string]models.Table{
					"transactions": {
						Name:      "transactions",
						FTMEntity: utils.Ptr(models.FollowTheMoneyEntityPerson),
						Fields: map[string]models.Field{
							"name": {ID: fieldId.String(), Name: "name", FTMProperty: tt.currentProperty},
						},
					},
				}}, nil)
			if tt.savesMapping {
				suite.repository.On("UpdateDataModelField", mock.Anything, mock.Anything, fieldId.String(),
					models.UpdateFieldInput{FTMProperty: pure_utils.NullFrom(models.FollowTheMoneyPropertyName)}).Return(nil)
			}
			suite.repository.On("UpdateContinuousScreeningConfig", mock.Anything, mock.Anything, mock.Anything,
				mock.Anything).Return(existingConfig, nil).Maybe()
			suite.repository.On("CreateContinuousScreeningConfig", mock.Anything, mock.Anything, mock.Anything).
				Return(models.ContinuousScreeningConfig{Id: pure_utils.NewId()}, nil).Maybe()

			result, err := suite.makeUsecase().UpdateContinuousScreeningConfig(suite.ctx, suite.stableId, input)

			suite.NoError(err)
			suite.Equal(suite.configId, result.Id)
			suite.AssertExpectations()
		})
	}
}
