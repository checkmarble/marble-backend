package api

import (
	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases/sargen"
)

func adaptSarMappingsDto(in []sargen.MappingTable) dto.SarMappingsDto {
	return dto.SarMappingsDto{Tables: pure_utils.Map(in, func(t sargen.MappingTable) dto.SarMappingTableDto {
		out := dto.SarMappingTableDto{
			Table: t.Table, Customized: t.Customized,
			Fields: pure_utils.Map(t.Fields, func(f sargen.MappingField) dto.SarMappingFieldDto {
				return dto.SarMappingFieldDto{Field: f.Field, ItemKind: f.ItemKind, FactPath: f.FactPath}
			}),
		}
		if t.ItemKind != "" {
			kind := t.ItemKind
			out.ItemKind = &kind
		}
		return out
	})}
}

func adaptSarMappingsInput(in dto.SarMappingsDto) []sargen.MappingTable {
	return pure_utils.Map(in.Tables, func(t dto.SarMappingTableDto) sargen.MappingTable {
		out := sargen.MappingTable{
			Table: t.Table,
			Fields: pure_utils.Map(t.Fields, func(f dto.SarMappingFieldDto) sargen.MappingField {
				return sargen.MappingField{Field: f.Field, ItemKind: f.ItemKind, FactPath: f.FactPath}
			}),
		}
		if t.ItemKind != nil {
			out.ItemKind = *t.ItemKind
		}
		return out
	})
}
