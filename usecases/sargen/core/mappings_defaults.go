package core

import (
	"maps"
	"slices"

	"github.com/checkmarble/marble-backend/models"
)

// TableMapping is the mapping of one data-model table, as it applies to a
// declaration: the kind of item its objects are declared as ("" when the table
// holds context only) and the facts its fields feed.
type TableMapping struct {
	ItemKind string
	Fields   map[string]FactTarget
	// Customized: the organization stored this mapping; otherwise it is the
	// default derived from the semantic types of the data model.
	Customized bool
}

// Item kinds of the defaults (fact keys of the catalogue).
const (
	kindNaturalPerson = "natural_person"
	kindLegalPerson   = "legal_person"
	kindTransaction   = "transaction"
	kindIBAN          = "iban_reference"
)

// defaultFacts maps, for each item kind, the semantic type of a field to the
// fact it feeds. Only semantic types that mean one fact are listed: a type that
// could feed several (a last name: birth name or used name; an address) is
// left to the organization.
var defaultFacts = map[string]map[models.FieldSemanticType]string{
	kindNaturalPerson: {
		models.FieldSemanticTypeFirstName:          "civil_status.first_name",
		models.FieldSemanticTypeLastName:           "civil_status.birth_name",
		models.FieldSemanticTypeDateOfBirth:        "civil_status.birth_date",
		models.FieldSemanticTypeEmail:              "contact_details.email",
		models.FieldSemanticTypePhoneNumber:        "contact_details.phone",
		models.FieldSemanticTypeUrl:                "contact_details.website",
		models.FieldSemanticTypeTaxId:              "tax_identification_number",
		models.FieldSemanticTypeRegistrationNumber: "occupation.registration.registration_number",
	},
	kindLegalPerson: {
		models.FieldSemanticTypeName:               "business_details.company_name",
		models.FieldSemanticTypeEmail:              "business_details.email",
		models.FieldSemanticTypePhoneNumber:        "business_details.phone",
		models.FieldSemanticTypeUrl:                "business_details.website",
		models.FieldSemanticTypeRegistrationNumber: "business_details.registration.registration_number",
	},
	kindTransaction: {
		models.FieldSemanticTypeMonetaryAmount: "amount",
		models.FieldSemanticTypeCurrency:       "currency",
		models.FieldSemanticTypeInitiationDate: "transaction_date",
	},
	kindIBAN: {
		models.FieldSemanticTypeIban: "iban",
	},
}

// DefaultTableMapping derives a table's mapping from the semantic types of the
// data model: a person table declares natural persons, a company table legal
// persons, a transaction table transactions, an account table holding an IBAN
// field an IBAN reference; any other table is context. A field feeds a fact
// when its semantic type means one fact of the item and no other field of the
// table has the same semantic type.
func DefaultTableMapping(table models.Table) TableMapping {
	out := TableMapping{Fields: map[string]FactTarget{}}
	switch table.SemanticType {
	case models.SemanticTypePerson:
		out.ItemKind = kindNaturalPerson
	case models.SemanticTypeCompany:
		out.ItemKind = kindLegalPerson
	case models.SemanticTypeTransaction:
		out.ItemKind = kindTransaction
	case models.SemanticTypeAccount:
		if slices.ContainsFunc(slices.Collect(maps.Values(table.Fields)), func(f models.Field) bool {
			return !f.Archived && f.SemanticType == models.FieldSemanticTypeIban
		}) {
			out.ItemKind = kindIBAN
		}
	}
	if out.ItemKind == "" {
		return out
	}
	bySemantic := map[models.FieldSemanticType][]string{}
	for name, f := range table.Fields {
		if !f.Archived && f.SemanticType != models.FieldSemanticTypeUnset {
			bySemantic[f.SemanticType] = append(bySemantic[f.SemanticType], name)
		}
	}
	for semantic, names := range bySemantic {
		fact, ok := defaultFacts[out.ItemKind][semantic]
		if ok && len(names) == 1 {
			out.Fields[names[0]] = FactTarget{ItemKind: out.ItemKind, FactPath: fact}
		}
	}
	return out
}

// EffectiveTableMappings returns the mapping of every table of the data model:
// the one the organization stored, or the default. A stored mapping naming a
// table or a field that no longer exists (or is archived) is applied without
// them.
func EffectiveTableMappings(dm models.DataModel, stored []models.SarTableMapping) map[string]TableMapping {
	custom := make(map[string]models.SarTableMapping, len(stored))
	for _, s := range stored {
		custom[s.TableName] = s
	}
	out := make(map[string]TableMapping, len(dm.Tables))
	for name, table := range dm.Tables {
		s, ok := custom[name]
		if !ok {
			out[name] = DefaultTableMapping(table)
			continue
		}
		m := TableMapping{ItemKind: s.ItemKind, Fields: map[string]FactTarget{}, Customized: true}
		for _, f := range s.Fields {
			if field, exists := table.Fields[f.FieldName]; exists && !field.Archived {
				m.Fields[f.FieldName] = FactTarget{ItemKind: f.ItemKind, FactPath: f.FactPath}
			}
		}
		out[name] = m
	}
	return out
}

// MappingsOf reduces table mappings to what InputFills reads.
func MappingsOf(tables map[string]TableMapping) Mappings {
	out := make(Mappings, len(tables))
	for name, t := range tables {
		if len(t.Fields) > 0 {
			out[name] = t.Fields
		}
	}
	return out
}
