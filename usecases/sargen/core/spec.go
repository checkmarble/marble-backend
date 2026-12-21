package core

import (
	"slices"
	"strings"

	"github.com/cockroachdb/errors"

	"github.com/checkmarble/marble-backend/models"
)

type NodeKind string

const (
	NodeGroup NodeKind = "group"
	NodeField NodeKind = "field"
)

type FieldType string

const (
	TypeString  FieldType = "string"
	TypeDate    FieldType = "date" // stored YYYY-MM-DD, written with the format's date layout
	TypeDecimal FieldType = "decimal"
	TypeInteger FieldType = "integer"
	TypeBoolean FieldType = "boolean"
	TypeCode    FieldType = "code"
	TypeRef     FieldType = "ref"
)

type Nature string

const (
	NatureCopied   Nature = "copied" // default
	NatureJudgment Nature = "judgment"
	NatureSetting  Nature = "setting"
	NatureComputed Nature = "computed"
	NatureAnalyst  Nature = "analyst"
)

type Node struct {
	Name      string   `json:"name"`
	Template  string   `json:"template"`
	Kind      NodeKind `json:"kind"`
	Min       int      `json:"min"`
	Max       int      `json:"max"` // -1 = unbounded
	Attribute bool     `json:"attribute,omitempty"`
	Export    bool     `json:"export"` // false = working node, never written to XML
	// ExportID marks an identifier node (element or attribute) that the XML writer
	// fabricates from internal item keys: it never holds a document value.
	ExportID       bool      `json:"export_id,omitempty"`
	Type           FieldType `json:"type,omitempty"`
	Nature         Nature    `json:"nature,omitempty"`
	MinLength      int       `json:"min_length,omitempty"` // in characters
	MaxLength      int       `json:"max_length,omitempty"`
	Pattern        string    `json:"pattern,omitempty"`
	FractionDigits int       `json:"fraction_digits,omitempty"`
	CodeList       string    `json:"code_list,omitempty"`
	RefTargets     []string  `json:"ref_targets,omitempty"`
	// RefOrText: the value is either the path of an existing item of RefTargets
	// (written as its export id) or free text. The type stays TypeString.
	RefOrText bool `json:"ref_or_text,omitempty"`
	// CodeOrText: the value is a code of CodeList or, failing that, free text
	// (the length and pattern facets of the node apply to both). The type stays
	// TypeCode. A free-text value is accepted with a warning (free_text_code).
	CodeOrText bool `json:"code_or_text,omitempty"`
	// TextAttribute is the attribute the XML writer puts on the element when a
	// CodeOrText value is free text rather than a listed code.
	TextAttribute *XMLAttribute `json:"text_attribute,omitempty"`
	Label         string        `json:"label,omitempty"`
	Description   string        `json:"description,omitempty"`
	// ObjectItem marks a repeatable group whose items are built from selected
	// ingested objects (a person, a financial reference, a transaction): its
	// items carry those objects as Sources, and the organization maps the
	// fields of an object to the facts of such a group.
	ObjectItem bool `json:"object_item,omitempty"`
	// Fact is the format-agnostic key of what the node holds (a group: what it
	// describes; a field: the piece of information), from the catalogue of
	// facts.go. Empty on the root and on export ids.
	Fact string `json:"fact,omitempty"`
	// OtherPrecision is, on a code field whose list has OtherCodes, the template
	// of the free-text field that takes the precision when one of them is chosen.
	OtherPrecision string  `json:"other_precision,omitempty"`
	Children       []*Node `json:"children,omitempty"`
}

// XMLAttribute is a fixed attribute (name and value) written on an element.
type XMLAttribute struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Code struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type CodeList struct {
	Name        string `json:"name"`
	Codes       []Code `json:"codes,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
	Source      string `json:"source,omitempty"`
	// UnknownCode is the code to take when the data say nothing about the field
	// (e.g. "Je ne sais pas"). Empty when the list has none.
	UnknownCode string `json:"unknown_code,omitempty"`
	// OtherCodes are the codes that call for a free-text precision (« other »,
	// or a code that names nothing by itself, such as a foreign register). The
	// field that takes the precision is the OtherPrecision of the code field.
	// Empty when the list has none.
	OtherCodes []string `json:"other_codes,omitempty"`
}

type Condition struct {
	Path   string   `json:"path"`
	Op     string   `json:"op"` // eq, in, not_in, present, absent
	Values []string `json:"values,omitempty"`
}

type Rule struct {
	ID string `json:"id"`
	// Kind is required_if, forbidden_if, exactly_one or at_most_one.
	Kind string `json:"kind"`
	// Scope is the template of the node the rule is evaluated for, once per
	// existing instance of it. Empty: evaluated once for the whole document.
	Scope string `json:"scope,omitempty"`
	// Description is the message of the issue raised when the rule is broken.
	Description string `json:"description,omitempty"`
	// Source is where the rule comes from (a reference to the format documentation).
	Source   string   `json:"source,omitempty"`
	Severity Severity `json:"severity,omitempty"` // default blocking
	// Then lists the fields required (required_if) or forbidden (forbidden_if)
	// when the condition holds.
	Then []string `json:"then,omitempty"`
	// When is the condition under which the rule applies; nil means always.
	When *Condition `json:"when,omitempty"`
	// Among lists the fields of which exactly one (exactly_one) or at most one
	// (at_most_one) must have a value.
	Among []string `json:"among,omitempty"`
}

type FormatKey struct {
	Family  string `json:"family"`
	Country string `json:"country"`
	Version string `json:"version"`
}

func (k FormatKey) String() string {
	return k.Family + ":" + k.Country + ":" + k.Version
}

func ParseFormatKey(s string) (FormatKey, error) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return FormatKey{}, errors.Newf("invalid format key %q (expected family:country:version)", s)
	}
	return FormatKey{Family: parts[0], Country: parts[1], Version: parts[2]}, nil
}

type InputPin struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Version string `json:"version,omitempty"`
}

type Spec struct {
	Key FormatKey `json:"key"`
	// ReportTypes lists the report types a declaration of this format can be.
	// TRACFIN v1 only has DS_INITIALE; the field is the hook for the
	// complementary declaration and for goAML report types.
	ReportTypes []string            `json:"report_types,omitempty"`
	Root        *Node               `json:"root"`
	CodeLists   map[string]CodeList `json:"code_lists,omitempty"`
	Rules       []Rule              `json:"rules,omitempty"`
	Inputs      []InputPin          `json:"inputs,omitempty"`
	// SchemaCodeLists overrides the choices presented for a fact in the schema.
	// CodeLists still defines the values accepted by the format.
	SchemaCodeLists map[string]CodeList `json:"schema_code_lists,omitempty"`
	// Defaults maps a template to the raw value set when a declaration is created.
	Defaults map[string]string `json:"defaults,omitempty"`
	// StructuredContextSections lists the Structured context sections the
	// format composes into its analyst field. Analysis is always there; a format
	// that leaves the list empty has Analysis only.
	StructuredContextSections []models.SarStructuredContextSectionKey `json:"structured_context_sections,omitempty"`
}

// HasContextSection reports whether the format has the given Structured
// context section. Analysis is always there.
func (s *Spec) HasContextSection(section models.SarStructuredContextSectionKey) bool {
	if section == models.SarContextSectionAnalysis {
		return true
	}
	return s != nil && slices.Contains(s.StructuredContextSections, section)
}

// NodeAt returns the node with the given template (e.g. `personnes.pp[]`), or nil.
// The root has an empty template.
func (s *Spec) NodeAt(template string) *Node {
	if s == nil || s.Root == nil {
		return nil
	}
	if template == "" {
		return s.Root
	}
	return findNode(s.Root, template)
}

func findNode(n *Node, template string) *Node {
	for _, c := range n.Children {
		if c.Template == template {
			return c
		}
		if strings.HasPrefix(template, c.Template+".") {
			if found := findNode(c, template); found != nil {
				return found
			}
		}
	}
	return nil
}

// AnalystLeaf returns the path of the field of the spec whose nature is
// NatureAnalyst outside any repeatable container (the narrative of the SAR), ""
// if there is none, an error if several.
func (s *Spec) AnalystLeaf() (Path, error) {
	var found []string
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil {
			return
		}
		if n.Kind == NodeField && n.EffectiveNature() == NatureAnalyst && !strings.Contains(n.Template, "[]") {
			found = append(found, n.Template)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(s.Root)
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return Path(found[0]), nil
	default:
		return "", errors.Newf("the format declares several analysis fields: %s", strings.Join(found, ", "))
	}
}

// IsRepeatable reports whether the node may occur more than once (its
// instances are keyed items in a document).
func (n *Node) IsRepeatable() bool { return n.Max < 0 || n.Max > 1 }

// Leaves returns the concrete leaf paths under prefix, following the items
// that exist in doc. Order is the spec child order, items in key order.
func (s *Spec) Leaves(prefix Path, doc *Document) []Path {
	var out []Path
	tmpl := prefix.Template()
	node := s.NodeAt(tmpl)
	if node == nil {
		// Container path given without its key segment.
		if n := s.NodeAt(tmpl + "[]"); n != nil && n.IsRepeatable() {
			for _, key := range doc.ItemKeys(prefix) {
				out = visitLeaves(n, prefix.Key(key), doc, out)
			}
		}
		return out
	}
	if node.Template == "" {
		for _, c := range node.Children {
			out = expandLeaves(c, "", doc, out)
		}
		return out
	}
	return visitLeaves(node, prefix, doc, out)
}

// expandLeaves handles node n as a child of parent, expanding repeatable nodes.
func expandLeaves(n *Node, parent Path, doc *Document, out []Path) []Path {
	base := parent.Child(n.Name)
	if n.IsRepeatable() {
		for _, key := range doc.ItemKeys(base) {
			out = visitLeaves(n, base.Key(key), doc, out)
		}
		return out
	}
	return visitLeaves(n, base, doc, out)
}

func visitLeaves(n *Node, concrete Path, doc *Document, out []Path) []Path {
	if n.Kind == NodeField {
		return append(out, concrete)
	}
	for _, c := range n.Children {
		out = expandLeaves(c, concrete, doc, out)
	}
	return out
}

// EffectiveNature returns the node nature, defaulting to NatureCopied.
func (n *Node) EffectiveNature() Nature {
	if n.Nature == "" {
		return NatureCopied
	}
	return n.Nature
}

// EffectiveSeverity returns the rule severity, defaulting to SeverityBlocking.
func (r Rule) EffectiveSeverity() Severity {
	if r.Severity == "" {
		return SeverityBlocking
	}
	return r.Severity
}

// IsItemRef reports whether raw is, for a RefOrText node, the path of an item
// whose template is one of RefTargets (otherwise it is free text).
func (n *Node) IsItemRef(raw string) bool {
	if !n.RefOrText {
		return false
	}
	if _, err := ParsePath(raw); err != nil {
		return false
	}
	return slices.Contains(n.RefTargets, Path(raw).Template())
}

// isWrongKindRef reports, for a RefOrText node, a raw value that is the path of
// an item of the format (keyed segment, known template) whose template is not
// one of RefTargets: it is neither an item reference nor free text.
func (n *Node) isWrongKindRef(spec *Spec, raw string) bool {
	if !n.RefOrText || !strings.Contains(raw, "[") {
		return false
	}
	if _, err := ParsePath(raw); err != nil {
		return false
	}
	tmpl := Path(raw).Template()
	return spec.NodeAt(tmpl) != nil && !slices.Contains(n.RefTargets, tmpl)
}

// IsListedCode reports whether raw is a code of the node's code list. It is
// false when the node has no known list.
func (n *Node) IsListedCode(spec *Spec, raw string) bool {
	list, ok := spec.CodeLists[n.CodeList]
	if !ok {
		return false
	}
	return slices.ContainsFunc(list.Codes, func(c Code) bool { return c.Value == raw })
}
