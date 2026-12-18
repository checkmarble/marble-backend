package core

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
)

// Schema is the format-agnostic description of a format, built from its Spec:
// the front end renders any format from it without knowing the format. Values
// stay addressed by their concrete paths (Document); a node's Template is the
// concrete path with every `[key]` segment emptied to `[]`.
type Schema struct {
	FormatKey string `json:"format_key"`
	// Sections are the top-level nodes of the format, in format order.
	Sections  []SchemaNode              `json:"sections"`
	CodeLists map[string]SchemaCodeList `json:"code_lists"`
}

// SchemaSource says who fills a fact.
type SchemaSource string

const (
	// SourceCopied: copied from the case data by the Case Agent.
	SourceCopied SchemaSource = "copied"
	// SourceJudgment: decided by the Case Agent from the case data.
	SourceJudgment SchemaSource = "judgment"
	// SourceFormatParameter: copied from the organization's format parameters.
	SourceFormatParameter SchemaSource = "format_parameter"
	// SourceComputed: computed by the backend from other values.
	SourceComputed SchemaSource = "computed"
	// SourceNarrative: the narrative of the SAR, written through its own route.
	SourceNarrative SchemaSource = "narrative"
)

// SchemaNode is a group or a fact; exactly one of the two is set.
type SchemaNode struct {
	Group *SchemaGroup
	Fact  *SchemaFact
}

func (n SchemaNode) MarshalJSON() ([]byte, error) {
	if n.Group != nil {
		return json.Marshal(n.Group)
	}
	return json.Marshal(n.Fact)
}

// SchemaGroup is a group of facts (a section, a person, an address). A
// repeatable group holds items, keyed in the document.
type SchemaGroup struct {
	Kind string `json:"kind"` // "group"
	// Key is the fact key of the group (GroupFacts); Label its label.
	Key   string `json:"key"`
	Label string `json:"label"`
	// FieldName is the name of the format's slot; Description the format's own
	// help text, in the regulator's language (may be empty).
	FieldName   string `json:"field_name"`
	Description string `json:"description,omitempty"`
	Template    string `json:"template"`
	// Exported is false for working data that the regulator's file never holds.
	Exported   bool `json:"exported"`
	Repeatable bool `json:"repeatable"`
	Min        int  `json:"min"`
	// Max is null when unbounded.
	Max *int `json:"max"`
	// ItemsEditable: the analyst may add and remove items (false for a group
	// that is not repeatable, and for one the backend computes).
	ItemsEditable bool `json:"items_editable"`
	// ObjectBacked: the items of the group are built from selected ingested
	// objects (a person, a financial reference, a transaction); the
	// organization maps the fields of those objects to the facts of the group
	// (see Mappable on the facts), and the group's Key is the item kind.
	ObjectBacked bool         `json:"object_backed"`
	Children     []SchemaNode `json:"children"`
}

// SchemaFact is one piece of information, filled in one field of the format.
type SchemaFact struct {
	Kind        string `json:"kind"` // "fact"
	Key         string `json:"key"`
	Label       string `json:"label"`
	FieldName   string `json:"field_name"`
	Description string `json:"description,omitempty"`
	Template    string `json:"template"`
	Exported    bool   `json:"exported"`
	// Repeatable: the fact takes several values (one item each, like a group).
	Repeatable bool `json:"repeatable"`
	Min        int  `json:"min"`
	Max        *int `json:"max"`
	// Type is string, date (YYYY-MM-DD), decimal, integer, boolean (true/false),
	// code (a code of CodeList) or reference (the path of an item of
	// RefTargets).
	Type string `json:"type"`
	// Required: the fact must have a value whenever its group exists (the
	// format's conditional rules come as issues).
	Required bool `json:"required"`
	// Editable: a person may write the value through the fields update.
	Editable       bool         `json:"editable"`
	Source         SchemaSource `json:"source"`
	MinLength      int          `json:"min_length,omitempty"`
	MaxLength      int          `json:"max_length,omitempty"`
	Pattern        string       `json:"pattern,omitempty"`
	FractionDigits int          `json:"fraction_digits,omitempty"`
	CodeList       string       `json:"code_list,omitempty"`
	// CodeOrText: a code of CodeList or, failing that, free text.
	CodeOrText bool `json:"code_or_text"`
	// OtherPrecisionTemplate is the template of the fact that takes the
	// free-text precision when one of the list's other codes is chosen.
	OtherPrecisionTemplate string `json:"other_precision_template,omitempty"`
	// RefTargets are the templates of the groups a reference may designate.
	RefTargets []string `json:"ref_targets"`
	// RefOrText: the value is a reference to an item of RefTargets or free text.
	RefOrText bool `json:"ref_or_text"`
	// Mappable: the organization may map a field of its data model to this fact.
	// Then ItemKind is the Key of the enclosing object-backed group and FactPath
	// the keys of the groups below it down to this fact, joined by dots; both
	// are what the mapping stores, whatever the format.
	Mappable bool   `json:"mappable"`
	ItemKind string `json:"item_kind,omitempty"`
	FactPath string `json:"fact_path,omitempty"`
}

// SchemaCodeList is a code list as the regulator publishes it: exact codes and
// labels in the regulator's language.
type SchemaCodeList struct {
	Name  string       `json:"name"`
	Codes []SchemaCode `json:"codes"`
	// UnknownCode is the code meaning "unknown"; null when the list has none.
	UnknownCode *string `json:"unknown_code"`
	// OtherCodes call for a free-text precision (the fact's
	// OtherPrecisionTemplate).
	OtherCodes []string `json:"other_codes"`
	// Unavailable: the list is not published; any value is accepted with a
	// warning.
	Unavailable bool `json:"unavailable"`
}

type SchemaCode struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// BuildSchema projects a spec onto the format-agnostic schema. Export ids
// (identifiers the export fabricates) are left out.
func BuildSchema(spec *Spec) Schema {
	out := Schema{FormatKey: spec.Key.String(), Sections: []SchemaNode{}, CodeLists: map[string]SchemaCodeList{}}
	if spec.Root == nil {
		return out
	}
	mappable := map[*Node]FactTarget{}
	spec.eachObjectItem(func(item *Node) {
		for _, f := range item.FactNodes() {
			mappable[f.Node] = f.Target
		}
	})
	for _, c := range spec.Root.Children {
		if n, ok := schemaNode(c, spec, mappable, out.CodeLists); ok {
			out.Sections = append(out.Sections, n)
		}
	}
	return out
}

func nodeLabel(n *Node, fallback string) string {
	label, ok := FactLabel(n)
	if !ok {
		label = n.Label
	}
	return cmp.Or(label, fallback)
}

func schemaNode(n *Node, spec *Spec, mappable map[*Node]FactTarget, codeLists map[string]SchemaCodeList) (SchemaNode, bool) {
	if n.ExportID {
		return SchemaNode{}, false
	}
	label := nodeLabel(n, n.Name)
	var max *int
	if n.Max >= 0 {
		m := n.Max
		max = &m
	}
	if n.Kind == NodeGroup {
		g := &SchemaGroup{
			Kind: "group", Key: n.Fact, Label: label, FieldName: n.Name, Description: n.Description,
			Template: n.Template, Exported: n.Export, Repeatable: n.IsRepeatable(), Min: n.Min, Max: max,
			ItemsEditable: n.IsRepeatable() && !n.OnlyComputed(), ObjectBacked: n.ObjectItem,
			Children: []SchemaNode{},
		}
		for _, c := range n.Children {
			if child, ok := schemaNode(c, spec, mappable, codeLists); ok {
				g.Children = append(g.Children, child)
			}
		}
		return SchemaNode{Group: g}, true
	}
	codeList := n.CodeList
	list, ok := spec.SchemaCodeLists[n.Fact]
	if ok {
		codeList = list.Name
	} else {
		list, ok = spec.CodeLists[codeList]
	}
	if _, exists := codeLists[codeList]; ok && !exists {
		codeLists[codeList] = schemaCodeList(list)
	}
	f := &SchemaFact{
		Kind: "fact", Key: n.Fact, Label: label, FieldName: n.Name, Description: n.Description,
		Template: n.Template, Exported: n.Export, Repeatable: n.IsRepeatable(), Min: n.Min, Max: max,
		Type: schemaType(n.Type), Required: n.Min >= 1, Editable: n.AcceptsManualValue(),
		Source: schemaSource(n.EffectiveNature()), MinLength: n.MinLength, MaxLength: n.MaxLength,
		Pattern: n.Pattern, FractionDigits: n.FractionDigits, CodeList: codeList, CodeOrText: n.CodeOrText,
		OtherPrecisionTemplate: n.OtherPrecision, RefTargets: slices.Clone(n.RefTargets), RefOrText: n.RefOrText,
	}
	if f.RefTargets == nil {
		f.RefTargets = []string{}
	}
	if t, ok := mappable[n]; ok {
		f.Mappable, f.ItemKind, f.FactPath = true, t.ItemKind, t.FactPath
	}
	return SchemaNode{Fact: f}, true
}

func schemaType(t FieldType) string {
	if t == TypeRef {
		return "reference"
	}
	return string(t)
}

func schemaSource(n Nature) SchemaSource {
	switch n {
	case NatureJudgment:
		return SourceJudgment
	case NatureSetting:
		return SourceFormatParameter
	case NatureComputed:
		return SourceComputed
	case NatureAnalyst:
		return SourceNarrative
	default:
		return SourceCopied
	}
}

// SchemaCodeListOf converts a spec CodeList into a format-agnostic SchemaCodeList.
func SchemaCodeListOf(l CodeList) SchemaCodeList { return schemaCodeList(l) }

// RatingSections returns the exported top-level sections of a format for
// confidence ratings, in format order, matching the frontend's schema sections.
func RatingSections(spec *Spec) []models.SarRatingSection {
	if spec == nil || spec.Root == nil {
		return []models.SarRatingSection{}
	}
	out := make([]models.SarRatingSection, 0, len(spec.Root.Children))
	for _, c := range spec.Root.Children {
		if c.ExportID || !c.Export {
			continue
		}
		key := cmp.Or(c.Name, c.Template)
		out = append(out, models.SarRatingSection{Key: key, Label: nodeLabel(c, key)})
	}
	return out
}

// SectionContentHash fingerprints what is rated in the section sectionKey of
// RatingSections: the values of doc under the section's node, by path.
// Editing, clearing or adding a value changes it; marking one reviewed does
// not. A confidence rating stores it to tell when the section changed since.
func SectionContentHash(spec *Spec, doc *Document, sectionKey string) string {
	var tmpl string
	if spec != nil && spec.Root != nil {
		for _, c := range spec.Root.Children {
			if cmp.Or(c.Name, c.Template) == sectionKey {
				tmpl = c.Template
				break
			}
		}
	}
	var paths []Path
	if tmpl != "" && doc != nil {
		for p := range doc.Values {
			t := p.Template()
			if t == tmpl || strings.HasPrefix(t, tmpl+".") || strings.HasPrefix(t, tmpl+"[]") {
				paths = append(paths, p)
			}
		}
	}
	slices.Sort(paths)
	h := sha256.New()
	for _, p := range paths {
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write([]byte(doc.Values[p].Value))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func schemaCodeList(l CodeList) SchemaCodeList {
	otherCodes := slices.Clone(l.OtherCodes)
	if otherCodes == nil {
		otherCodes = []string{}
	}
	return SchemaCodeList{
		Name:        l.Name,
		Codes:       pure_utils.Map(l.Codes, func(c Code) SchemaCode { return SchemaCode{Code: c.Value, Label: c.Label} }),
		UnknownCode: pure_utils.NilIfZero(l.UnknownCode),
		OtherCodes:  otherCodes,
		Unavailable: l.Unavailable,
	}
}

// OnlyComputed reports whether every value field under n is NatureComputed
// (such items, e.g. operation lines, are derived by the backend and cannot be
// added or removed by hand).
func (n *Node) OnlyComputed() bool {
	found := false
	var walk func(x *Node) bool
	walk = func(x *Node) bool {
		if x.Kind == NodeField {
			if x.ExportID {
				return true
			}
			found = true
			return x.EffectiveNature() == NatureComputed
		}
		for _, c := range x.Children {
			if !walk(c) {
				return false
			}
		}
		return true
	}
	return walk(n) && found
}

// AcceptsManualValue reports whether a person may write the field through the
// fields update: not the narrative (written through its own route), not a
// computed field inside a repeatable item (edited through what it is computed
// from), not an export id.
func (n *Node) AcceptsManualValue() bool {
	if n.Kind != NodeField || n.ExportID {
		return false
	}
	switch n.EffectiveNature() {
	case NatureAnalyst:
		return false
	case NatureComputed:
		return !strings.Contains(n.Template, "[]")
	}
	return true
}
