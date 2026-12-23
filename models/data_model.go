package models

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/sosodev/duration"
)

var (
	validDataModelNameRegex         = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	validExistingDataModelNameRegex = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,62}$`)
)

func IsValidDataModelName(name string) bool {
	return validDataModelNameRegex.MatchString(name)
}

// Older data models were created before uppercase characters were rejected, so names
// that already exist must still be usable even though they cannot be created anymore.
func IsValidExistingDataModelName(name string) bool {
	return validExistingDataModelNameRegex.MatchString(name)
}

// Reserved field names in client data model
// Those fields are created when creating the table in org database
var DataModelReservedFieldNames = map[string]bool{
	"id":          true,
	"valid_from":  true,
	"valid_until": true,
}

// ///////////////////////////////
// Data Type
// ///////////////////////////////
type DataType int

const (
	UnknownDataType DataType = iota - 1
	Bool
	Int
	Float
	String
	Timestamp
	IpAddress
	Coords
)

func (d DataType) String() string {
	switch d {
	case Bool:
		return "Bool"
	case Int:
		return "Int"
	case Float:
		return "Float"
	case String:
		return "String"
	case Timestamp:
		return "Timestamp"
	case IpAddress:
		return "IpAddress"
	case Coords:
		return "Coords"
	}
	return "unknown"
}

func DataTypeFrom(s string) DataType {
	switch s {
	case "Bool":
		return Bool
	case "Int":
		return Int
	case "Float":
		return Float
	case "String":
		return String
	case "Timestamp":
		return Timestamp
	case "IpAddress":
		return IpAddress
	case "Coords":
		return Coords
	}
	return UnknownDataType
}

///////////////////////////////
// Data Model
///////////////////////////////

type DataModel struct {
	Version string
	Tables  map[string]Table // Map key is the table name
}

func (d DataModel) Copy() DataModel {
	tables := make(map[string]Table)
	for k, v := range d.Tables {
		tables[k] = v.Copy()
	}
	return DataModel{
		Version: d.Version,
		Tables:  tables,
	}
}

func (d DataModel) AllLinksAsMap() map[string]LinkToSingle {
	links := make(map[string]LinkToSingle, 100)
	for _, table := range d.Tables {
		for _, link := range table.LinksToSingle {
			links[link.Id] = link
		}
	}
	return links
}

func (d DataModel) AllTablesAsMap() map[string]Table {
	tables := make(map[string]Table, 100)
	for _, table := range d.Tables {
		tables[table.ID] = table
	}
	return tables
}

func (d DataModel) AllFieldsAsMap() map[string]Field {
	fields := make(map[string]Field, 100)
	for _, table := range d.Tables {
		for _, field := range table.Fields {
			fields[field.ID] = field
		}
	}
	return fields
}

func (d DataModel) FindField(table Table, path []string, field string) (Field, bool) {
	if len(path) == 0 {
		f, ok := table.Fields[field]

		return f, ok
	}

	for _, link := range table.LinksToSingle {
		if link.Name == path[0] {
			return d.FindField(d.Tables[link.ParentTableName], path[1:], field)
		}
	}

	return Field{}, false
}

// ///////////////////////////////
// Data Model table
// ///////////////////////////////

type Table struct {
	ID                   string
	Name                 string
	Description          string
	Fields               map[string]Field        // Map key is the field name
	LinksToSingle        map[string]LinkToSingle // Map key is the link name
	NavigationOptions    []NavigationOption
	FTMEntity            *FollowTheMoneyEntity
	Alias                string
	SemanticType         SemanticType
	CaptionField         string
	PrimaryOrderingField string
	Metadata             json.RawMessage
	Lifecycle            TableLifecycle
}

func (t Table) FieldNames() []string {
	fieldNames := make([]string, 0, len(t.Fields))
	for fieldName := range t.Fields {
		fieldNames = append(fieldNames, fieldName)
	}
	return fieldNames
}

func (t Table) Copy() Table {
	fields := make(map[string]Field)
	for k, v := range t.Fields {
		fields[k] = v
	}
	links := make(map[string]LinkToSingle)
	for k, v := range t.LinksToSingle {
		links[k] = v
	}
	out := t
	out.Fields = fields
	out.LinksToSingle = links
	return out
}

// FieldWithSemanticSubType returns the field of this table declaring the given semantic sub-type.
// Fields are held in a map, so they are visited in name order: a table declaring the same sub-type
// on more than one field — which nothing should let it do — resolves to the same one every time
// rather than to whichever the map happened to yield first.
func (t Table) FieldWithSemanticSubType(subType FieldSemanticSubType) (Field, bool) {
	if subType == FieldSemanticSubTypeUnset {
		return Field{}, false
	}

	for _, fieldName := range slices.Sorted(maps.Keys(t.Fields)) {
		if field := t.Fields[fieldName]; field.SemanticSubType() == subType {
			return field, true
		}
	}

	return Field{}, false
}

func (t Table) GetFieldById(fieldId string) (Field, bool) {
	for _, field := range t.Fields {
		if field.ID == fieldId {
			return field, true
		}
	}
	return Field{}, false
}

func (t Table) GetFieldsWithFTMProperty() []Field {
	var fields []Field
	for _, field := range t.Fields {
		if field.FTMProperty != nil {
			fields = append(fields, field)
		}
	}
	return fields
}

type TableMetadata struct {
	ID                   string
	Description          string
	Name                 string
	OrganizationID       uuid.UUID
	FTMEntity            *FollowTheMoneyEntity
	Alias                string
	SemanticType         SemanticType
	CaptionField         string
	PrimaryOrderingField string
	Metadata             json.RawMessage
	Lifecycle            *TableLifecycle
}

type TableLifecycle struct {
	Enabled               bool               `json:"enabled"`
	DeleteStaleRowsAfter  *duration.Duration `json:"delete_stale_rows_after"`
	DeleteActiveRowsAfter *duration.Duration `json:"delete_active_rows_after"`
}

func ColumnNames(table Table) []string {
	columnNames := make([]string, 0)
	for fieldName := range table.Fields {
		columnNames = append(columnNames, fieldName)

		switch table.Fields[fieldName].DataType {
		case IpAddress, Coords:
			columnNames = append(columnNames, fmt.Sprintf(`"%s.metadata"`, fieldName))
		}
	}
	slices.Sort(columnNames)
	return columnNames
}

func (t Table) WithFieldStatistics(fieldStats []FieldStatistics) Table {
	// This method mutates the table to add sample values to the fields that have them
	for _, fieldStat := range fieldStats {
		if field, ok := t.Fields[fieldStat.FieldName]; ok {
			field.FieldStatistics = fieldStat
			t.Fields[fieldStat.FieldName] = field
		}
	}
	return t
}

// ///////////////////////////////
// Data Type
// ///////////////////////////////

type Field struct {
	ID                string
	DataType          DataType
	Description       string
	Alias             string
	SemanticType      FieldSemanticType
	IsEnum            bool
	Name              string
	Nullable          bool
	TableId           string
	Values            []any
	FieldStatistics   FieldStatistics
	UnicityConstraint UnicityConstraint
	FTMProperty       *FollowTheMoneyProperty
	Metadata          json.RawMessage
	Archived          bool
}

func (f Field) ToMetadata() FieldMetadata {
	return FieldMetadata{
		ID:           f.ID,
		DataType:     f.DataType,
		Description:  f.Description,
		Alias:        f.Alias,
		SemanticType: f.SemanticType,
		IsEnum:       f.IsEnum,
		Name:         f.Name,
		Nullable:     f.Nullable,
		TableId:      f.TableId,
		FTMProperty:  f.FTMProperty,
		Metadata:     f.Metadata,
		Archived:     f.Archived,
	}
}

type FieldMetadata struct {
	ID           string
	DataType     DataType
	Description  string
	Alias        string
	SemanticType FieldSemanticType
	IsEnum       bool
	Name         string
	Nullable     bool
	TableId      string
	FTMProperty  *FollowTheMoneyProperty
	Metadata     json.RawMessage
	Archived     bool
}

type UnicityConstraint int

const (
	NoUnicityConstraint UnicityConstraint = iota
	ActiveUniqueConstraint
	PendingUniqueConstraint
)

func (u UnicityConstraint) String() string {
	switch u {
	case NoUnicityConstraint:
		return "no_unicity_constraint"
	case ActiveUniqueConstraint:
		return "active_unique_constraint"
	case PendingUniqueConstraint:
		return "pending_unique_constraint"
	}
	return "unknown"
}

func UnicityConstraintFromString(s string) UnicityConstraint {
	switch s {
	case "no_unicity_constraint":
		return NoUnicityConstraint
	case "active_unique_constraint":
		return ActiveUniqueConstraint
	case "pending_unique_constraint":
		return PendingUniqueConstraint
	}
	return NoUnicityConstraint
}

type CreateFieldInput struct {
	TableId      string
	Name         string
	Description  string
	Alias        string
	SemanticType FieldSemanticType
	DataType     DataType
	Nullable     bool
	IsEnum       bool
	IsUnique     bool
	FTMProperty  *FollowTheMoneyProperty
	Metadata     json.RawMessage
}

type UpdateFieldInput struct {
	Description  *string
	IsEnum       *bool
	IsUnique     *bool
	IsNullable   *bool
	FTMProperty  pure_utils.Null[FollowTheMoneyProperty]
	Alias        *string
	SemanticType pure_utils.Null[FieldSemanticType]
	Metadata     *json.RawMessage
}

type EnumValues map[string]map[any]struct{}

// CollectEnumValues mutates the EnumValues object to collect all the enum values from the payload
func (enumValues EnumValues) CollectEnumValues(payload ClientObject) {
	for fieldName := range enumValues {
		value := payload.Data[fieldName]
		if value != nil && value != "" {
			enumValues[fieldName][value] = struct{}{}
		}
	}
}

// ///////////////////////////////
// Data Model Link
// ///////////////////////////////

type LinkType string

const (
	LinkTypeRelated   LinkType = "related"
	LinkTypeBelongsTo LinkType = "belongs_to"
)

func (l LinkType) IsValid() bool {
	return l == LinkTypeRelated || l == LinkTypeBelongsTo
}

type LinkToSingle struct {
	Id              string
	OrganizationId  uuid.UUID
	Name            string
	LinkType        LinkType
	ParentTableName string
	ParentTableId   string
	ParentFieldName string
	ParentFieldId   string
	ChildTableName  string
	ChildTableId    string
	ChildFieldName  string
	ChildFieldId    string
}

type DataModelLinkCreateInput struct {
	OrganizationID uuid.UUID
	Name           string
	LinkType       LinkType
	ParentTableID  string
	ParentFieldID  string
	ChildTableID   string
	ChildFieldID   string
}

type UpdateLinkWithID struct {
	ID       string
	LinkType LinkType
}

type DataModelObject struct {
	Data     map[string]any
	Metadata map[string]any
}

type CreateTableInput struct {
	Name                 string
	Description          string
	Alias                string
	SemanticType         SemanticType
	FTMEntity            *FollowTheMoneyEntity
	Metadata             json.RawMessage
	PrimaryOrderingField string
	Fields               []CreateFieldInput
	Links                []CreateTableLinkInput
	Lifecycle            TableLifecycle
}

type CreateTableLinkInput struct {
	Name           string
	LinkType       LinkType
	ChildFieldName string
	ParentTableID  string
	ParentFieldID  string
}

type UpdateTableCompositeInput struct {
	// Table-level updates (all optional)
	Description          *string
	FTMEntity            pure_utils.Null[FollowTheMoneyEntity]
	Alias                pure_utils.Null[string]
	SemanticType         pure_utils.Null[SemanticType]
	CaptionField         pure_utils.Null[string]
	PrimaryOrderingField pure_utils.Null[string]
	Metadata             *json.RawMessage
	Lifecycle            *TableLifecycle

	// Field operations
	FieldsToAdd    []CreateFieldInput
	FieldsToUpdate []UpdateFieldWithID
	FieldsToDelete []string // field IDs

	// Link operations
	LinksToAdd    []CreateTableLinkInput
	LinksToUpdate []UpdateLinkWithID
	LinksToDelete []string // link IDs
}

type UpdateFieldWithID struct {
	ID string
	UpdateFieldInput
}

// Utility methods on data model

func (d DataModel) AddUnicityConstraintStatusToDataModel(uniqueIndexes []UnicityIndex) DataModel {
	dm := d.Copy()
	for _, index := range uniqueIndexes {
		// here we only care about single fields with a unicity constraint
		if len(index.Fields) != 1 {
			continue
		}
		table, ok := dm.Tables[index.TableName]
		if !ok {
			continue
		}
		field, ok := table.Fields[index.Fields[0]]
		if !ok {
			continue
		}

		if field.Name == index.Fields[0] {
			if index.CreationInProcess && field.UnicityConstraint != ActiveUniqueConstraint {
				field.UnicityConstraint = PendingUniqueConstraint
			} else {
				field.UnicityConstraint = ActiveUniqueConstraint
			}
			// cannot directly modify the struct field in the map, so we need to reassign it
			dm.Tables[index.TableName].Fields[index.Fields[0]] = field
		}
	}
	return dm
}

func (d DataModel) AddNavigationOptionsToDataModel(indexes []ConcreteIndex, pivots []Pivot) DataModel {
	dm := d.Copy()
	// navigation options are computed from the following heuristic:
	// - table A has a link to table B (through A.a -> B.b) and there exists an index table A on (a, some_timestamp_field)
	// - table A has a pivot value defined that is a field of table A itself (e.g. "transactions.account_id"), and there exists an index table A on (a, some_timestamp_field)

	navigationOptions := make(map[string][]NavigationOption, len(d.Tables))

	for _, index := range indexes {
		if index.Type != IndexTypeNavigation {
			continue
		}

		childTable, ok := dm.Tables[index.TableName]
		if !ok {
			continue
		}

		if len(index.Indexed) < 2 {
			continue
		}
		fieldName := index.Indexed[0]
		field, ok := childTable.Fields[fieldName]
		if !ok {
			continue
		}

		childOrderingField, ok := childTable.Fields[index.Indexed[1]]
		if !ok {
			continue
		}

		var candidateLinksFromThisField []LinkToSingle
		for _, l := range childTable.LinksToSingle {
			if l.ChildFieldName == fieldName {
				candidateLinksFromThisField = append(candidateLinksFromThisField, l)
			}
		}

		for _, link := range candidateLinksFromThisField {
			// the parent table is the source table and the navigation option is the "reverse link", plus order.
			navOption := NavigationOption{
				SourceTableName:   link.ParentTableName,
				SourceTableId:     link.ParentTableId,
				SourceFieldName:   link.ParentFieldName,
				SourceFieldId:     link.ParentFieldId,
				TargetTableName:   link.ChildTableName,
				TargetTableId:     link.ChildTableId,
				FilterFieldName:   link.ChildFieldName,
				FilterFieldId:     link.ChildFieldId,
				OrderingFieldName: childOrderingField.Name,
				OrderingFieldId:   childOrderingField.ID,
				Status:            index.Status,
			}
			if _, ok := navigationOptions[link.ParentTableName]; !ok {
				navigationOptions[link.ParentTableName] = []NavigationOption{}
			}
			navigationOptions[link.ParentTableName] = append(navigationOptions[link.ParentTableName], navOption)
		}

		for _, pivot := range pivots {
			if pivot.BaseTable != index.TableName {
				continue
			}
			if pivot.FieldId != field.ID {
				continue
			}

			// the pivot table is the base table and the child and parent fields are the same
			navOption := NavigationOption{
				SourceTableName:   pivot.BaseTable,
				SourceTableId:     pivot.BaseTableId,
				SourceFieldName:   field.Name,
				SourceFieldId:     field.ID,
				TargetTableName:   pivot.PivotTable,
				TargetTableId:     pivot.PivotTableId,
				FilterFieldName:   field.Name,
				FilterFieldId:     field.ID,
				OrderingFieldName: childOrderingField.Name,
				OrderingFieldId:   childOrderingField.ID,
				Status:            index.Status,
			}
			if _, ok := navigationOptions[pivot.BaseTable]; !ok {
				navigationOptions[pivot.BaseTable] = []NavigationOption{}
			}
			navigationOptions[pivot.BaseTable] = append(
				navigationOptions[pivot.BaseTable], navOption,
			)
		}
	}

	for tableName, table := range dm.Tables {
		if options, ok := navigationOptions[table.Name]; ok {
			t := table
			t.NavigationOptions = options
			dm.Tables[tableName] = t
		}
	}
	return dm
}

// Controls how the data model should be read. This allows us to specify what level of detail is needed on the returned data model, allowing to bypass some
// possibly expensive queries where only a partial data model is useful, while still factorizing the data model reading code in just one usecase method.
type DataModelReadOptions struct {
	// Controls whether the returned data model should include a sample of the enum values that have been seen, for fields that are flagged as enum.
	// Typically useful for the frontend, but not for internal usage in the backend.
	IncludeEnums bool

	// Controls whether the returned data model should include the navigation options between tables in the data model. Typically useful for the frontend
	// and some backend internal usage, but not everywhere (see ingested data reader usecase).
	IncludeNavigationOptions bool

	// Controls whether the returned data model should include information on fields marked as unique. If false, all fields will appear as having no unicity constraint.
	IncludeUnicityConstraints bool

	// Controls where sample data from the pg table statistics should be included in the data model.
	IncludeSamples bool
}

// ///////////////////////////////
// Navigation options - AKA how we can explore client data objects in a "one to many" way
// ///////////////////////////////

type NavigationOption struct {
	// A navigation options starts from a table and field value
	SourceTableName string
	SourceTableId   string
	SourceFieldName string
	SourceFieldId   string

	// And goes to another table (may be the same), filtering on a field and ordering on another field
	TargetTableName   string
	TargetTableId     string
	FilterFieldName   string
	FilterFieldId     string
	OrderingFieldName string
	OrderingFieldId   string

	Status IndexStatus
}

type CreateNavigationOptionInput struct {
	Blocking        bool
	SourceTableId   string
	SourceFieldId   string
	TargetTableId   string
	FilterFieldId   string
	OrderingFieldId string
}

func GetLinkedDatabaseIdentifiers(scenario Scenario, dataModel DataModel) ([]ast.Node, error) {
	dataAccessors := []ast.Node{}
	var recursiveDatabaseAccessor func(
		baseTable string,
		path []string,
		links map[string]LinkToSingle,
		visited []string,
	) error

	triggerObjectTable, found := dataModel.Tables[scenario.TriggerObjectType]
	if !found {
		return nil, errors.Errorf("triggerObjectTable %s not found in data model", scenario.TriggerObjectType)
	}

	recursiveDatabaseAccessor = func(
		baseTable string,
		path []string,
		links map[string]LinkToSingle,
		visited []string,
	) error {
		visited = append(visited, baseTable)
		for linkName, link := range links {
			table, found := dataModel.Tables[link.ParentTableName]
			if !found {
				return errors.Errorf("table %s not found in data model", scenario.TriggerObjectType)
			}
			if slices.Contains(visited, table.Name) {
				continue
			}
			visitedDeepCp := append(make([]string, 0, len(visited)+1), visited...)
			visitedDeepCp = append(visitedDeepCp, table.Name)

			// deepcopy so that different identifiers don't collide
			pathForLink := append(make([]string, 0, len(path)+1), path...)
			pathForLink = append(pathForLink, linkName)

			for fieldName := range table.Fields {
				dataAccessors = append(
					dataAccessors,
					ast.NewNodeDatabaseAccess(
						scenario.TriggerObjectType,
						fieldName,
						pathForLink,
					),
				)
			}

			if err := recursiveDatabaseAccessor(
				table.Name, pathForLink,
				table.LinksToSingle, visitedDeepCp,
			); err != nil {
				return err
			}
		}
		return nil
	}

	if err := recursiveDatabaseAccessor(
		triggerObjectTable.Name,
		[]string{},
		triggerObjectTable.LinksToSingle,
		[]string{},
	); err != nil {
		return nil, err
	}
	return dataAccessors, nil
}

func GetPayloadIdentifiers(scenario Scenario, dataModel DataModel) ([]ast.Node, error) {
	dataAccessors := []ast.Node{}

	triggerObjectTable, found := dataModel.Tables[scenario.TriggerObjectType]
	if !found {
		// unexpected error: must be a valid table
		return nil, errors.Errorf("triggerObjectTable %s not found in data model", scenario.TriggerObjectType)
	}
	for fieldName := range triggerObjectTable.Fields {
		dataAccessors = append(
			dataAccessors,
			ast.Node{
				Function: ast.FUNC_PAYLOAD,
				Constant: nil,
				Children: []ast.Node{
					ast.NewNodeConstant(fieldName),
				},
			},
		)
	}
	return dataAccessors, nil
}
