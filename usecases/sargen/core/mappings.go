package core

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
)

// Mappings: how the fields of the selected objects are offered to the analyst.
// The organization maps a field of its data model to a fact of an
// object-backed item of the format (a FactTarget: the kind of item, the chain
// of fact keys below it). MappingSuggestions turns the mapped values of the
// objects an item was built from into suggestions for its fields; they are
// never written to the document on their own (the Case Agent fills the
// document from the column descriptions).

// FactTarget designates a fact below an object-backed item, independently of
// the format: ItemKind is the fact key of the item's group (natural_person,
// iban_reference, transaction…), FactPath the fact keys from that group to the
// field, joined by dots (`civil_status.birth_date`). A format that has no such
// item or fact simply does not use the mapping.
type FactTarget struct {
	ItemKind string `json:"item_kind"`
	FactPath string `json:"fact_path"`
}

// Mappings maps a data-model table, then one of its fields, to a fact.
type Mappings map[string]map[string]FactTarget

// FactNode is a field of an object-backed item, seen from the item.
type FactNode struct {
	Target FactTarget
	Node   *Node
}

// ObjectItemKinds returns the fact keys of the object-backed item groups, sorted.
func (s *Spec) ObjectItemKinds() []string {
	seen := map[string]bool{}
	s.eachObjectItem(func(n *Node) { seen[n.Fact] = true })
	return slices.Sorted(maps.Keys(seen))
}

func (s *Spec) eachObjectItem(fn func(n *Node)) {
	if s == nil || s.Root == nil {
		return
	}
	var walk func(n *Node)
	walk = func(n *Node) {
		for _, c := range n.Children {
			if c.Kind != NodeGroup {
				continue
			}
			if c.ObjectItem {
				fn(c)
			}
			walk(c)
		}
	}
	walk(s.Root)
}

// FactNodes returns the fields of the item group that a mapping may target, in
// the order of the format: copied, not an identifier, not a reference, with no
// repeatable group between the item and the field (a repeatable field itself
// is fine, it takes its first value).
func (n *Node) FactNodes() []FactNode {
	var out []FactNode
	var walk func(x *Node, chain []string)
	walk = func(x *Node, chain []string) {
		for _, c := range x.Children {
			if c.ExportID || c.Fact == "" {
				continue
			}
			if c.Kind == NodeGroup {
				if c.IsRepeatable() {
					continue
				}
				walk(c, append(slices.Clone(chain), c.Fact))
				continue
			}
			if c.EffectiveNature() != NatureCopied || c.Type == TypeRef {
				continue
			}
			out = append(out, FactNode{
				Target: FactTarget{ItemKind: n.Fact, FactPath: strings.Join(append(slices.Clone(chain), c.Fact), ".")},
				Node:   c,
			})
		}
	}
	walk(n, nil)
	return out
}

// MappableTargets returns every target the spec offers, once each, in the order
// of the format (the first item group of a kind decides the order).
func (s *Spec) MappableTargets() []FactNode {
	var out []FactNode
	seen := map[FactTarget]bool{}
	s.eachObjectItem(func(item *Node) {
		for _, f := range item.FactNodes() {
			if seen[f.Target] {
				continue
			}
			seen[f.Target] = true
			out = append(out, f)
		}
	})
	return out
}

// inputString renders a value read from an ingested object (a snapshot value:
// string, number, boolean, time) as the raw string of the field node, or false
// when the object holds nothing there. A date is cut to YYYY-MM-DD.
func inputString(node *Node, v any) (string, bool) {
	s, ok := snapshotString(v)
	if !ok {
		return "", false
	}
	if node != nil && node.Type == TypeDate {
		return dateOf(s), true
	}
	return s, true
}

func snapshotString(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", false
	case string:
		return x, x != ""
	case time.Time:
		if x.IsZero() {
			return "", false
		}
		return x.UTC().Format(time.RFC3339), true
	case *time.Time:
		if x == nil {
			return "", false
		}
		return snapshotString(*x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32), true
	case int:
		return strconv.Itoa(x), true
	case int32:
		return strconv.FormatInt(int64(x), 10), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case bool:
		return strconv.FormatBool(x), true
	case json.Number:
		return x.String(), true
	case fmt.Stringer:
		s := x.String()
		return s, s != ""
	}
	return "", false
}

// dateOf cuts a timestamp to its date; anything else is returned as is.
func dateOf(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(time.DateOnly)
	}
	if len(s) > len(time.DateOnly) && s[len(time.DateOnly)] == 'T' {
		if _, err := time.Parse(time.DateOnly, s[:len(time.DateOnly)]); err == nil {
			return s[:len(time.DateOnly)]
		}
	}
	return s
}

// Suggestion is a value the organization's data-model mappings read, in the
// frozen snapshot of a selected object, for a field of an item of the
// document. The analyst is offered it as a possible answer; it is never
// written on its own.
type Suggestion struct {
	// Path is the field the value is for or, for a repeatable field (the first
	// names of a person), the list it would be added to.
	Path   Path
	Value  string
	Source SourceRef
}

// MappingSuggestions returns the suggestions for every object-backed item of
// doc, whatever its fields hold now: by item, then by source of the item (in
// order), then by field name. A date is cut to YYYY-MM-DD; a value the format
// refuses (not in its code list, wrong type) is left out, as is a value
// already offered for the same path.
func MappingSuggestions(spec *Spec, doc *Document, snapshots map[ObjectRef]map[string]any, mappings Mappings) []Suggestion {
	if len(mappings) == 0 {
		return nil
	}
	var out []Suggestion
	for _, container := range doc.ItemContainers() {
		node := spec.NodeAt(container.Template() + "[]")
		if node == nil || !node.ObjectItem {
			continue
		}
		targets := pure_utils.MapSliceToMap(node.FactNodes(), func(f FactNode) (FactTarget, *Node) {
			return f.Target, f.Node
		})
		for _, key := range doc.ItemKeys(container) {
			item := container.Key(key)
			offered := map[Path][]string{}
			for _, src := range doc.ItemSources(item) {
				fields := mappings[src.Table]
				for _, field := range slices.Sorted(maps.Keys(fields)) {
					target := fields[field]
					if target.ItemKind != node.Fact {
						continue
					}
					fnode, ok := targets[target]
					if !ok {
						continue
					}
					raw, ok := inputString(fnode, snapshots[src][field])
					if !ok {
						continue
					}
					path, valuePath := factPath(item, fnode)
					if slices.Contains(offered[path], raw) || ValidateValue(spec, valuePath, raw).Blocks() {
						continue
					}
					offered[path] = append(offered[path], raw)
					out = append(out, Suggestion{
						Path: path, Value: raw,
						Source: SourceRef{Object: src, Field: field, RawValue: raw},
					})
				}
			}
		}
	}
	return out
}

// factPath returns the path of the fact f of item: the field itself, or the
// list of a repeatable field. valuePath is where one value would be written
// (a new element of the list), to check the value against the format.
func factPath(item Path, f *Node) (path, valuePath Path) {
	rel := strings.TrimPrefix(f.Template, item.Template()+".")
	segs := strings.Split(rel, ".")
	p := item
	for i, seg := range segs {
		name, repeatable := strings.CutSuffix(seg, "[]")
		if i == len(segs)-1 && repeatable {
			list := p.Child(name)
			return list, list.Key("+s")
		}
		p = p.Child(name)
	}
	return p, p
}

const (
	kindNaturalPerson = "natural_person"
	kindLegalPerson   = "legal_person"
	kindTransaction   = "transaction"
	kindIBAN          = "iban_reference"
)

// defaultFacts maps, for each item kind, the semantic type of a field to the
// fact it feeds. Only semantic types that mean one fact are listed.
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
func DefaultTableMapping(table models.Table) models.SarTableMapping {
	out := models.SarTableMapping{TableName: table.Name, Fields: []models.SarFieldMapping{}}
	switch table.SemanticType {
	case models.SemanticTypePerson:
		out.ItemKind = kindNaturalPerson
	case models.SemanticTypeCompany:
		out.ItemKind = kindLegalPerson
	case models.SemanticTypeTransaction:
		out.ItemKind = kindTransaction
	case models.SemanticTypeAccount:
		for _, f := range table.Fields {
			if !f.Archived && f.SemanticType == models.FieldSemanticTypeIban {
				out.ItemKind = kindIBAN
				break
			}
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
		if fact, ok := defaultFacts[out.ItemKind][semantic]; ok && len(names) == 1 {
			out.Fields = append(out.Fields, models.SarFieldMapping{FieldName: names[0], ItemKind: out.ItemKind, FactPath: fact})
		}
	}
	slices.SortFunc(out.Fields, func(a, b models.SarFieldMapping) int { return strings.Compare(a.FieldName, b.FieldName) })
	return out
}

// EffectiveTableMappings returns the effective mapping of every table of the
// data model, sorted by table name (and field name): the one the organization
// stored, or the default. A stored mapping naming a table or a field that no
// longer exists (or is archived) is applied without them.
func EffectiveTableMappings(dm models.DataModel, stored []models.SarTableMapping) []models.SarTableMapping {
	custom := pure_utils.MapSliceToMap(stored, func(s models.SarTableMapping) (string, models.SarTableMapping) {
		return s.TableName, s
	})
	out := make([]models.SarTableMapping, 0, len(dm.Tables))
	for _, name := range slices.Sorted(maps.Keys(dm.Tables)) {
		table := dm.Tables[name]
		s, ok := custom[name]
		if !ok {
			out = append(out, DefaultTableMapping(table))
			continue
		}
		m := models.SarTableMapping{TableName: name, ItemKind: s.ItemKind, Customized: true, Fields: []models.SarFieldMapping{}}
		for _, f := range s.Fields {
			if field, exists := table.Fields[f.FieldName]; exists && !field.Archived {
				m.Fields = append(m.Fields, f)
			}
		}
		slices.SortFunc(m.Fields, func(a, b models.SarFieldMapping) int { return strings.Compare(a.FieldName, b.FieldName) })
		out = append(out, m)
	}
	return out
}

// MappingsOf reduces table mappings to what MappingSuggestions reads.
func MappingsOf(tables []models.SarTableMapping) Mappings {
	out := make(Mappings, len(tables))
	for _, t := range tables {
		if len(t.Fields) == 0 {
			continue
		}
		out[t.TableName] = pure_utils.MapSliceToMap(t.Fields, func(f models.SarFieldMapping) (string, FactTarget) {
			return f.FieldName, FactTarget{ItemKind: f.ItemKind, FactPath: f.FactPath}
		})
	}
	return out
}
