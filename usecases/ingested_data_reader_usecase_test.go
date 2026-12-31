package usecases

import (
	"context"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

type dataModelUsecaseStub models.DataModel

func (d dataModelUsecaseStub) GetDataModel(context.Context, uuid.UUID, models.DataModelReadOptions, bool) (models.DataModel, error) {
	return models.DataModel(d), nil
}

// Filters must be validated before any DB access, and the repository must receive the typed values
func TestReadIngestedClientObjectsFilters(t *testing.T) {
	ctx := context.Background()
	orgId := uuid.New()
	transactions := models.Table{
		Name: "transactions",
		Fields: map[string]models.Field{
			"object_id":  {Name: "object_id", DataType: models.String},
			"account_id": {Name: "account_id", DataType: models.String},
			"created_at": {Name: "created_at", DataType: models.Timestamp},
			"count":      {Name: "count", DataType: models.Int},
		},
	}
	dataModel := dataModelUsecaseStub{Tables: map[string]models.Table{
		"transactions": transactions,
		"accounts": {
			Name: "accounts",
			NavigationOptions: []models.NavigationOption{{
				TargetTableName: "transactions", FilterFieldName: "account_id", OrderingFieldName: "created_at",
			}},
		},
	}}
	input := func(filter models.ExplorationFilter) models.ClientDataListRequestBody {
		return models.ClientDataListRequestBody{
			ExplorationOptions: models.ExplorationOptions{
				SourceTableName:   "accounts",
				FilterFieldName:   "account_id",
				FilterFieldValue:  models.NewStringOrNumberFromString("acc_1"),
				OrderingFieldName: "created_at",
				Filters:           []models.ExplorationFilter{filter},
			},
			Limit: 10,
		}
	}

	t.Run("valid filter", func(t *testing.T) {
		exec := new(mocks.Executor)
		executorFactory := new(mocks.ExecutorFactory)
		clientDbRepository := new(mocks.IngestedDataReader)
		usecase := NewIngestedDataReaderUsecase(clientDbRepository, nil, executorFactory, dataModel)

		executorFactory.On("NewClientDbExecutor", ctx, orgId).Return(exec, nil)
		clientDbRepository.On("GatherFieldStatistics", ctx, exec, transactions, orgId).
			Return([]models.FieldStatistics{}, nil)
		clientDbRepository.On("ListIngestedObjects", ctx, exec, transactions,
			mock.MatchedBy(func(params models.ExplorationOptions) bool {
				return assert.ObjectsAreEqual([]models.ExplorationFilter{{
					FieldName: "count",
					Operator:  models.ExplorationFilterGreaterOrEqual, Values: []any{int64(11)},
				}}, params.Filters)
			}), (*string)(nil), 11, []string(nil)).
			Return([]models.DataModelObject{}, nil)

		objects, _, pagination, err := usecase.ReadIngestedClientObjects(ctx, orgId, "transactions",
			input(models.ExplorationFilter{
				FieldName: "count",
				Operator:  models.ExplorationFilterGreaterOrEqual, Values: []any{10.5},
			}))
		assert.NoError(t, err)
		assert.Empty(t, objects)
		assert.False(t, pagination.HasNextPage)
		clientDbRepository.AssertExpectations(t)
	})

	t.Run("invalid filter", func(t *testing.T) {
		// No expectation is set on the mocks: any DB access would panic
		usecase := NewIngestedDataReaderUsecase(new(mocks.IngestedDataReader), nil,
			new(mocks.ExecutorFactory), dataModel)

		_, _, _, err := usecase.ReadIngestedClientObjects(ctx, orgId, "transactions",
			input(models.ExplorationFilter{
				FieldName: "nope",
				Operator:  models.ExplorationFilterGreaterOrEqual, Values: []any{10.5},
			}))
		assert.ErrorIs(t, err, models.NotFoundError)
	})
}

// A page reads the annotations and each kind of related object in one query for the whole page, and returns the
// same objects as when they were read object by object
func TestReadIngestedClientObjectsReadsAPageInBatch(t *testing.T) {
	ctx := context.Background()
	orgId := uuid.New()
	transactions := models.Table{
		Name: "transactions",
		Fields: map[string]models.Field{
			"object_id":      {Name: "object_id", DataType: models.String},
			"account_id":     {Name: "account_id", DataType: models.String},
			"beneficiary_id": {Name: "beneficiary_id", DataType: models.String},
			"company_id":     {Name: "company_id", DataType: models.String},
			"created_at":     {Name: "created_at", DataType: models.Timestamp},
		},
		LinksToSingle: map[string]models.LinkToSingle{
			"beneficiary": {
				Name: "beneficiary", ParentTableName: "beneficiaries",
				ParentFieldName: "object_id", ChildFieldName: "beneficiary_id",
			},
			// companies is a parent of the source table: its objects are not read
			"company": {
				Name: "company", ParentTableName: "companies",
				ParentFieldName: "object_id", ChildFieldName: "company_id",
			},
		},
	}
	beneficiaries := models.Table{
		Name: "beneficiaries",
		Fields: map[string]models.Field{
			"object_id": {Name: "object_id", DataType: models.String},
			"name":      {Name: "name", DataType: models.String},
		},
	}
	dataModel := dataModelUsecaseStub{Tables: map[string]models.Table{
		"transactions":  transactions,
		"beneficiaries": beneficiaries,
		"companies":     {Name: "companies"},
		"accounts": {
			Name: "accounts",
			LinksToSingle: map[string]models.LinkToSingle{
				"company": {
					Name: "company", ParentTableName: "companies",
					ParentFieldName: "object_id", ChildFieldName: "company_id",
				},
			},
			NavigationOptions: []models.NavigationOption{{
				TargetTableName: "transactions", FilterFieldName: "account_id", OrderingFieldName: "created_at",
			}},
		},
	}}
	validFrom := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	transaction := func(objectId string, beneficiaryId any) models.DataModelObject {
		return models.DataModelObject{
			Data: map[string]any{
				"object_id": objectId, "account_id": "acc_1", "beneficiary_id": beneficiaryId, "company_id": "comp_1",
			},
			Metadata: map[string]any{"valid_from": validFrom},
		}
	}
	beneficiary := func(objectId, name string) models.DataModelObject {
		return models.DataModelObject{
			Data:     map[string]any{"object_id": objectId, "name": name},
			Metadata: map[string]any{"valid_from": validFrom},
		}
	}
	exec := new(mocks.Executor)
	executorFactory := new(mocks.ExecutorFactory)
	clientDbRepository := new(mocks.IngestedDataReader)
	repository := new(mocks.DataModelRepository)
	executorFactory.On("NewClientDbExecutor", ctx, orgId).Return(exec, nil).Once()
	executorFactory.On("NewExecutor").Return(exec).Once()
	clientDbRepository.On("GatherFieldStatistics", ctx, exec, transactions, orgId).
		Return([]models.FieldStatistics{}, nil)
	clientDbRepository.On("ListIngestedObjects", ctx, exec, transactions, mock.Anything, (*string)(nil), 7, []string(nil)).
		Return([]models.DataModelObject{
			transaction("tx_1", "ben_1"),
			transaction("tx_2", "ben_2"),
			transaction("tx_3", "ben_1"),
			transaction("tx_4", "ben_unknown"),
			transaction("tx_5", 12.0),
			transaction("tx_6", nil),
			// Beyond the limit: only used to know that there is a next page
			transaction("tx_7", "ben_3"),
		}, nil)
	usecase := NewIngestedDataReaderUsecase(clientDbRepository, repository, executorFactory, dataModel)

	comment := models.EntityAnnotation{Id: "a_1", ObjectId: "tx_1", AnnotationType: models.EntityAnnotationComment}
	tag := models.EntityAnnotation{Id: "a_2", ObjectId: "tx_1", AnnotationType: models.EntityAnnotationTag}
	file := models.EntityAnnotation{Id: "a_3", ObjectId: "tx_5", AnnotationType: models.EntityAnnotationFile}
	repository.On("GetEntityAnnotationsForObjects", ctx, mock.Anything, models.EntityAnnotationRequestForObjects{
		OrgId:      orgId,
		ObjectType: "transactions",
		ObjectIds:  []string{"tx_1", "tx_2", "tx_3", "tx_4", "tx_5", "tx_6"},
	}).Return(map[string][]models.EntityAnnotation{"tx_1": {comment, tag}, "tx_5": {file}}, nil).Once()
	clientDbRepository.On("QueryIngestedObjectsByUniqueFieldValues", ctx, mock.Anything, beneficiaries,
		"object_id", []string{"ben_1", "ben_2", "ben_unknown"}, []string{"valid_from"}).
		Return([]models.DataModelObject{
			beneficiary("ben_2", "Bob"),
			beneficiary("ben_1", "Alice"),
			// Only the first object found for a value is kept
			beneficiary("ben_1", "Alice again"),
		}, nil).Once()

	objects, _, pagination, err := usecase.ReadIngestedClientObjects(ctx, orgId, "transactions",
		models.ClientDataListRequestBody{
			ExplorationOptions: models.ExplorationOptions{
				SourceTableName:   "accounts",
				FilterFieldName:   "account_id",
				FilterFieldValue:  models.NewStringOrNumberFromString("acc_1"),
				OrderingFieldName: "created_at",
			},
			Limit: 6,
		})
	assert.NoError(t, err)
	assert.True(t, pagination.HasNextPage)

	clientObject := func(object models.DataModelObject, objectType string) models.ClientObjectDetail {
		return models.ClientObjectDetail{
			Data:     object.Data,
			Metadata: models.ClientObjectMetadata{ValidFrom: &validFrom, ObjectType: objectType},
		}
	}
	withBeneficiary := func(object models.ClientObjectDetail, id, name string) models.ClientObjectDetail {
		object.RelatedObjects = []models.RelatedObject{{
			LinkName: "beneficiary",
			Detail:   clientObject(beneficiary(id, name), "beneficiaries"),
		}}
		return object
	}
	tx1 := withBeneficiary(clientObject(transaction("tx_1", "ben_1"), "transactions"), "ben_1", "Alice")
	tx1.Annotations = models.GroupedEntityAnnotations{
		Comments: []models.EntityAnnotation{comment},
		Tags:     []models.EntityAnnotation{tag},
	}
	tx5 := clientObject(transaction("tx_5", 12.0), "transactions")
	tx5.Annotations = models.GroupedEntityAnnotations{Files: []models.EntityAnnotation{file}}
	assert.Equal(t, []models.ClientObjectDetail{
		tx1,
		withBeneficiary(clientObject(transaction("tx_2", "ben_2"), "transactions"), "ben_2", "Bob"),
		withBeneficiary(clientObject(transaction("tx_3", "ben_1"), "transactions"), "ben_1", "Alice"),
		clientObject(transaction("tx_4", "ben_unknown"), "transactions"),
		tx5,
		clientObject(transaction("tx_6", nil), "transactions"),
	}, objects)

	clientDbRepository.AssertExpectations(t)
	repository.AssertExpectations(t)
	executorFactory.AssertExpectations(t)

}

func TestValidateExplorationFilters(t *testing.T) {
	table := models.Table{
		Name: "transactions",
		Fields: map[string]models.Field{
			"label":      {Name: "label", DataType: models.String},
			"ip":         {Name: "ip", DataType: models.IpAddress},
			"count":      {Name: "count", DataType: models.Int},
			"amount":     {Name: "amount", DataType: models.Float},
			"created_at": {Name: "created_at", DataType: models.Timestamp},
			"is_fraud":   {Name: "is_fraud", DataType: models.Bool},
			"location":   {Name: "location", DataType: models.Coords},
			"unknown":    {Name: "unknown", DataType: models.UnknownDataType},
		},
	}
	const (
		contains = models.ExplorationFilterContains
		in       = models.ExplorationFilterIn
		gte      = models.ExplorationFilterGreaterOrEqual
		lte      = models.ExplorationFilterLesserOrEqual
		lt       = models.ExplorationFilterLesser
	)
	repeat := func(v any, n int) []any { return slices.Repeat([]any{v}, n) }

	tests := []struct {
		name     string
		field    string
		operator models.ExplorationFilterOperator
		values   []any
		// nil means the filter must be rejected
		expected []any
	}{
		// contains
		{"contains on String", "label", contains, []any{"foo"}, []any{"foo"}},
		{"contains on IpAddress", "ip", contains, []any{"192.168."}, []any{"192.168."}},
		{"contains keeps wildcards untouched", "label", contains, []any{`50%_\`}, []any{`50%_\`}},
		{"contains with empty string", "label", contains, []any{""}, nil},
		{"contains with NUL character", "label", contains, []any{"a\x00b"}, nil},
		{"contains with number", "label", contains, []any{1.0}, nil},
		{"contains with nil", "label", contains, []any{nil}, nil},
		{"contains with no value", "label", contains, []any{}, nil},
		{"contains with two values", "label", contains, []any{"a", "b"}, nil},
		{"contains on Int", "count", contains, []any{"1"}, nil},
		{"contains on Float", "amount", contains, []any{"1"}, nil},
		{"contains on Timestamp", "created_at", contains, []any{"2026"}, nil},
		{"contains on Bool", "is_fraud", contains, []any{"true"}, nil},
		{"contains on Coords", "location", contains, []any{"1"}, nil},
		{"contains on unknown type", "unknown", contains, []any{"1"}, nil},

		// in
		{"in on String", "label", in, []any{"a", "b"}, []any{"a", "b"}},
		{"in on String with empty string", "label", in, []any{""}, []any{""}},
		{"in on Int", "count", in, []any{1.0, -2.0}, []any{int64(1), int64(-2)}},
		{"in on Float", "amount", in, []any{1.5, 2.0}, []any{1.5, 2.0}},
		{"in with 100 values", "label", in, repeat("a", 100), repeat("a", 100)},
		{"in with 101 values", "label", in, repeat("a", 101), nil},
		{"in with no value", "label", in, nil, nil},
		{"in on String with NUL character", "label", in, []any{"a", "\x00"}, nil},
		{"in on String with number", "label", in, []any{"a", 1.0}, nil},
		{"in on Int with string", "count", in, []any{"1"}, nil},
		{"in on Int with non integral number", "count", in, []any{1.5}, nil},
		{"in on Int out of range", "count", in, []any{1e12}, nil},
		{"in on Int below range", "count", in, []any{-1e12}, nil},
		{"in on Float with string", "amount", in, []any{"1.5"}, nil},
		{"in on IpAddress", "ip", in, []any{"1.1.1.1"}, nil},
		{"in on Timestamp", "created_at", in, []any{"2026-01-01T00:00:00Z"}, nil},
		{"in on Bool with true", "is_fraud", in, []any{"true"}, []any{true}},
		{"in on Bool with false", "is_fraud", in, []any{"false"}, []any{false}},
		{"in on Bool with both", "is_fraud", in, []any{"true", "false"}, []any{true, false}},
		{"in on Bool with another string", "is_fraud", in, []any{"yes"}, nil},
		{"in on Bool with upper case", "is_fraud", in, []any{"TRUE"}, nil},
		{"in on Bool with number", "is_fraud", in, []any{1.0}, nil},
		{"in on Bool with empty string", "is_fraud", in, []any{""}, nil},
		{"in on Coords", "location", in, []any{"1"}, nil},

		// comparisons
		{">= on Float", "amount", gte, []any{100.0}, []any{100.0}},
		{"<= on Float", "amount", lte, []any{500.5}, []any{500.5}},
		{"< on Float", "amount", lt, []any{500.5}, []any{500.5}},
		{">= on Int", "count", gte, []any{10.0}, []any{int64(10)}},
		{"<= on Int", "count", lte, []any{10.0}, []any{int64(10)}},
		{"< on Int", "count", lt, []any{10.0}, []any{int64(10)}},
		{">= on Int rounds up", "count", gte, []any{10.5}, []any{int64(11)}},
		{"<= on Int rounds down", "count", lte, []any{10.5}, []any{int64(10)}},
		{"< on Int rounds up", "count", lt, []any{10.5}, []any{int64(11)}},
		{">= on negative Int rounds up", "count", gte, []any{-10.5}, []any{int64(-10)}},
		{"<= on negative Int rounds down", "count", lte, []any{-10.5}, []any{int64(-11)}},
		{">= on Int at the upper edge", "count", gte, []any{2147483647.0}, []any{int64(math.MaxInt32)}},
		{"< on Int at the upper edge", "count", lt, []any{2147483647.0}, []any{int64(math.MaxInt32)}},
		{"<= on Int at the lower edge", "count", lte, []any{-2147483648.0}, []any{int64(math.MinInt32)}},
		{"< on Int at the lower edge", "count", lt, []any{-2147483648.0}, []any{int64(math.MinInt32)}},
		{
			">= on Timestamp", "created_at", gte,
			[]any{"2026-01-01T00:00:00Z"},
			[]any{time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		},
		{
			"<= on Timestamp", "created_at", lte,
			[]any{"2026-01-01T00:00:00.5Z"},
			[]any{time.Date(2026, 1, 1, 0, 0, 0, 500_000_000, time.UTC)},
		},
		{
			"< on Timestamp", "created_at", lt,
			[]any{"2026-02-01T00:00:00Z"},
			[]any{time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)},
		},
		{">= on Timestamp with a date only", "created_at", gte, []any{"2026-01-01"}, nil},
		{">= on Timestamp with a number", "created_at", gte, []any{1767225600.0}, nil},
		{">= on Float with string", "amount", gte, []any{"100"}, nil},
		{">= on Int with string", "count", gte, []any{"100"}, nil},
		{">= with no value", "amount", gte, []any{}, nil},
		{">= with two values", "amount", gte, []any{1.0, 2.0}, nil},
		{">= on String", "label", gte, []any{"a"}, nil},
		{"<= on IpAddress", "ip", lte, []any{"1.1.1.1"}, nil},
		{">= on Bool", "is_fraud", gte, []any{"true"}, nil},
		{"< on Bool", "is_fraud", lt, []any{1.0}, nil},
		{"< on Coords", "location", lt, []any{1.0}, nil},
		{"< on unknown type", "unknown", lt, []any{1.0}, nil},

		// operator and field
		{"unknown operator", "label", "=", []any{"a"}, nil},
		{"empty operator", "label", "", []any{"a"}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filter := models.ExplorationFilter{FieldName: tt.field, Operator: tt.operator, Values: tt.values}
			out, err := validateExplorationFilters(table, []models.ExplorationFilter{filter})

			if tt.expected == nil {
				assert.ErrorIs(t, err, models.UnprocessableEntityError)
				assert.ErrorContains(t, err, tt.field)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, []models.ExplorationFilter{
				{FieldName: tt.field, Operator: tt.operator, Values: tt.expected},
			}, out)
		})
	}

	// Int fields are postgres INTEGER: a bound outside of its range must not be rejected, nor sent as is
	t.Run("Int bound out of range", func(t *testing.T) {
		all := models.ExplorationFilter{FieldName: "count", Operator: gte, Values: []any{int64(math.MinInt32)}}
		none := models.ExplorationFilter{FieldName: "count", Operator: lt, Values: []any{int64(math.MinInt32)}}

		for _, tt := range []struct {
			operator models.ExplorationFilterOperator
			value    float64
			expected models.ExplorationFilter
		}{
			{lt, 2147483647.5, all},
			{lt, 2147483648, all},
			{lt, 1e12, all},
			{lte, 1e12, all},
			{gte, -1e12, all},
			{gte, -2147483648.5, all},
			{gte, 1e12, none},
			{gte, 2147483647.5, none},
			{lte, -2147483648.5, none},
			{lte, -1e12, none},
			{lt, -1e12, none},
		} {
			t.Run(fmt.Sprintf("%s %v", tt.operator, tt.value), func(t *testing.T) {
				out, err := validateExplorationFilters(table, []models.ExplorationFilter{
					{FieldName: "count", Operator: tt.operator, Values: []any{tt.value}},
				})
				assert.NoError(t, err)
				assert.Equal(t, []models.ExplorationFilter{tt.expected}, out)
			})
		}
	})

	t.Run("no filters", func(t *testing.T) {
		out, err := validateExplorationFilters(table, nil)
		assert.NoError(t, err)
		assert.Empty(t, out)
	})

	t.Run("max number of filters", func(t *testing.T) {
		filter := models.ExplorationFilter{FieldName: "amount", Operator: gte, Values: []any{1.0}}
		filters := slices.Repeat([]models.ExplorationFilter{filter}, explorationMaxFilters)

		out, err := validateExplorationFilters(table, filters)
		assert.NoError(t, err)
		assert.Len(t, out, explorationMaxFilters)

		_, err = validateExplorationFilters(table, append(filters, filter))
		assert.ErrorIs(t, err, models.UnprocessableEntityError)
	})

	t.Run("each filter keeps its own operator and values", func(t *testing.T) {
		out, err := validateExplorationFilters(table, []models.ExplorationFilter{
			{FieldName: "count", Operator: lt, Values: []any{1e12}},
			{FieldName: "count", Operator: lt, Values: []any{5.0}},
			{FieldName: "label", Operator: in, Values: []any{"a", "b"}},
		})
		assert.NoError(t, err)
		assert.Equal(t, []models.ExplorationFilter{
			{FieldName: "count", Operator: gte, Values: []any{int64(math.MinInt32)}},
			{FieldName: "count", Operator: lt, Values: []any{int64(5)}},
			{FieldName: "label", Operator: in, Values: []any{"a", "b"}},
		}, out)
	})

	t.Run("one invalid filter rejects the request", func(t *testing.T) {
		_, err := validateExplorationFilters(table, []models.ExplorationFilter{
			{FieldName: "amount", Operator: gte, Values: []any{1.0}},
			{FieldName: "nope", Operator: gte, Values: []any{1.0}},
		})
		assert.ErrorIs(t, err, models.NotFoundError)
	})

	t.Run("unknown field", func(t *testing.T) {
		for _, name := range []string{"nope", `label" = '' OR 1=1 --`} {
			_, err := validateExplorationFilters(table, []models.ExplorationFilter{
				{FieldName: name, Operator: in, Values: []any{"a"}},
			})
			assert.ErrorIs(t, err, models.NotFoundError)
			assert.ErrorContains(t, err, name)
		}
	})
}

func TestMatchIngestedFieldValues(t *testing.T) {
	ctx := context.Background()
	orgId := uuid.New()
	accounts := models.Table{Name: "accounts"}
	transactions := models.Table{Name: "transactions"}
	dm := models.DataModel{Tables: map[string]models.Table{
		"accounts":     accounts,
		"transactions": transactions,
	}}

	t.Run("empty probes make no calls", func(t *testing.T) {
		executorFactory := new(mocks.ExecutorFactory)
		clientDbRepository := new(mocks.IngestedDataReader)
		usecase := NewIngestedDataReaderUsecase(clientDbRepository, nil, executorFactory, nil)

		got, err := usecase.MatchIngestedFieldValues(ctx, orgId, &dm, nil)
		assert.NoError(t, err)
		assert.Nil(t, got)
		executorFactory.AssertNotCalled(t, "NewClientDbExecutor", mock.Anything, mock.Anything)
	})

	t.Run("reuses one client executor across probes and skips unknown tables", func(t *testing.T) {
		exec := new(mocks.Executor)
		executorFactory := new(mocks.ExecutorFactory)
		clientDbRepository := new(mocks.IngestedDataReader)
		executorFactory.On("NewClientDbExecutor", ctx, orgId).Return(exec, nil).Once()

		p0 := models.IngestedFieldValuesProbe{TableName: "accounts", FieldName: "object_id", StringValues: []string{"a1", "a2"}}
		p1 := models.IngestedFieldValuesProbe{TableName: "missing", FieldName: "object_id", StringValues: []string{"m1"}}
		p2 := models.IngestedFieldValuesProbe{TableName: "transactions", FieldName: "account_id", StringValues: []string{"a1"}, ExcludeObjectIds: []string{"t1"}}

		clientDbRepository.On("FindMatchingFieldValues", mock.Anything, exec, accounts, p0).
			Return(models.IngestedFieldValuesMatch{StringValues: map[string]bool{"a1": true}}, nil).Once()
		clientDbRepository.On("FindMatchingFieldValues", mock.Anything, exec, transactions, p2).
			Return(models.IngestedFieldValuesMatch{StringValues: map[string]bool{"a1": true}}, nil).Once()

		usecase := NewIngestedDataReaderUsecase(clientDbRepository, nil, executorFactory, nil)
		got, err := usecase.MatchIngestedFieldValues(ctx, orgId, &dm, []models.IngestedFieldValuesProbe{p0, p1, p2})
		assert.NoError(t, err)
		assert.Len(t, got, 3)
		assert.Equal(t, map[string]bool{"a1": true}, got[0].StringValues)
		assert.Empty(t, got[1].StringValues)
		assert.Equal(t, map[string]bool{"a1": true}, got[2].StringValues)
		executorFactory.AssertExpectations(t)
		clientDbRepository.AssertExpectations(t)
	})
}
