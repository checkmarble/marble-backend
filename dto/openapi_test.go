package dto

import (
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
)

func TestObjectFieldsMapsEveryDataType(t *testing.T) {
	expected := map[models.DataType]string{
		models.Bool:      openapi3.TypeBoolean,
		models.Int:       openapi3.TypeInteger,
		models.Float:     openapi3.TypeNumber,
		models.String:    openapi3.TypeString,
		models.Timestamp: openapi3.TypeString,
		models.IpAddress: openapi3.TypeString,
		models.Coords:    openapi3.TypeString,
	}

	// Walk the enum rather than the map, so that a newly added data type fails here until it is mapped.
	for dataType := models.Bool; dataType.String() != "unknown"; dataType++ {
		t.Run(dataType.String(), func(t *testing.T) {
			fields, _ := objectFields(models.Table{
				Fields: map[string]models.Field{
					"field": {Name: "field", DataType: dataType},
				},
			})

			assert.Equal(t, &openapi3.Types{expected[dataType]}, fields["field"].Value.Type)
		})
	}
}
