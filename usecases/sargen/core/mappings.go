package core

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Mappings: how the fields of the selected objects reach the document without
// the Case Agent. The organization maps a field of its data model to a fact of
// an object-backed item of the format (a FactTarget: the kind of item, the chain
// of fact keys below it). MappedFills turns the mapped values of the objects an
// item was built from into fills of the document.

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
	// Required: the field and every group between it and the item are
	// mandatory (the format's conditional rules are not considered).
	Required bool
}

// ObjectItemNodes returns the object-backed item groups of the spec whose fact
// is kind (several when the group is repeated under different parents).
func (s *Spec) ObjectItemNodes(kind string) []*Node {
	var out []*Node
	s.eachObjectItem(func(n *Node) {
		if n.Fact == kind {
			out = append(out, n)
		}
	})
	return out
}

// ObjectItemKinds returns the fact keys of the object-backed item groups, sorted.
func (s *Spec) ObjectItemKinds() []string {
	seen := map[string]bool{}
	s.eachObjectItem(func(n *Node) { seen[n.Fact] = true })
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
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
	var walk func(x *Node, chain []string, required bool)
	walk = func(x *Node, chain []string, required bool) {
		for _, c := range x.Children {
			if c.ExportID || c.Fact == "" {
				continue
			}
			if c.Kind == NodeGroup {
				if c.IsRepeatable() {
					continue
				}
				walk(c, append(slices.Clone(chain), c.Fact), required && c.Min >= 1)
				continue
			}
			if c.EffectiveNature() != NatureCopied || c.Type == TypeRef {
				continue
			}
			out = append(out, FactNode{
				Target:   FactTarget{ItemKind: n.Fact, FactPath: strings.Join(append(slices.Clone(chain), c.Fact), ".")},
				Node:     c,
				Required: required && c.Min >= 1,
			})
		}
	}
	walk(n, nil, true)
	return out
}

// ResolveTarget returns, for each object-backed item group of the target's kind,
// the field of the target. The result is empty when the format has no such item
// or no such mappable fact.
func (s *Spec) ResolveTarget(t FactTarget) []FactNode {
	var out []FactNode
	for _, item := range s.ObjectItemNodes(t.ItemKind) {
		for _, f := range item.FactNodes() {
			if f.Target == t {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// MappableTargets returns every target the spec offers, once each, in the order
// of the format (the first item group of a kind decides the order).
func (s *Spec) MappableTargets() []FactNode {
	var out []FactNode
	seen := map[FactTarget]int{}
	s.eachObjectItem(func(item *Node) {
		for _, f := range item.FactNodes() {
			if i, ok := seen[f.Target]; ok {
				// A fact required in one occurrence of the item only is not required.
				out[i].Required = out[i].Required && f.Required
				continue
			}
			seen[f.Target] = len(out)
			out = append(out, f)
		}
	})
	return out
}

// InputString renders a value read from an ingested object (a snapshot value:
// string, number, boolean, time) as the raw string of the field node, or false
// when the object holds nothing there. A date is cut to YYYY-MM-DD.
func InputString(node *Node, v any) (string, bool) {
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

// MappedFills returns the fills that copy the mapped data values into doc, for
// every object-backed item built from selected objects: each value cites the
// field it comes from as its source and is not reviewed. The first object of an
// item (in the order of the item's sources) that holds a value for a fact wins.
// Fills that the format refuses are refused by ApplyFills (ApplyMappings
// applies them and leaves those out).
func MappedFills(spec *Spec, doc *Document, snapshots map[ObjectRef]map[string]any, mappings Mappings) []Fill {
	if len(mappings) == 0 {
		return nil
	}
	var out []Fill
	counter := 0
	for _, container := range doc.ItemContainers() {
		for _, key := range doc.ItemKeys(container) {
			item := Path(string(container) + "[" + key + "]")
			node := spec.NodeAt(item.Template())
			if node == nil || !node.ObjectItem {
				continue
			}
			targets := map[FactTarget]*Node{}
			for _, f := range node.FactNodes() {
				targets[f.Target] = f.Node
			}
			written := map[Path]bool{}
			for _, src := range doc.ItemSources(item) {
				fields := mappings[src.Table]
				for _, field := range sortedKeys(fields) {
					target := fields[field]
					if target.ItemKind != node.Fact {
						continue
					}
					fnode, ok := targets[target]
					if !ok {
						continue
					}
					path, slot, free := inputPath(doc, item, fnode, &counter)
					if !free || written[slot] {
						continue
					}
					raw, ok := InputString(fnode, snapshots[src][field])
					if !ok {
						continue
					}
					written[slot] = true
					out = append(out, Fill{
						Path: path, Value: raw, Origin: OriginMapping,
						Sources: []SourceRef{{Object: src, Field: field, RawValue: raw}},
					})
				}
			}
		}
	}
	return out
}

// inputPath returns where a fact of an item is written. A repeatable field
// takes a new item when it holds no value yet (free false when it does: the
// Case Agent or the analyst filled it already). A single field is always
// free: an existing value is dealt with by the overwrite policy.
//
// slot is what one value of the item may fill: the path of a single field, the
// container of a repeatable one.
func inputPath(doc *Document, item Path, f *Node, counter *int) (path, slot Path, free bool) {
	rel := strings.TrimPrefix(f.Template, item.Template()+".")
	segs := strings.Split(rel, ".")
	p := item
	for i, seg := range segs {
		name := strings.TrimSuffix(seg, "[]")
		if i == len(segs)-1 && strings.HasSuffix(seg, "[]") {
			container := p.Child(name)
			for _, k := range doc.ItemKeys(container) {
				if v, ok := doc.Values[Path(string(container)+"["+k+"]")]; ok && v.Value != "" {
					return "", "", false
				}
			}
			*counter++
			return Path(string(container) + "[+m" + strconv.Itoa(*counter) + "]"), container, true
		}
		p = p.Child(name)
	}
	return p, p, true
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ApplyMappings writes the mapped data values and reports whether doc changed.
// A value the format refuses is left out: the field stays empty for the Case
// Agent or the analyst. It is idempotent.
func ApplyMappings(spec *Spec, doc *Document, snapshots map[ObjectRef]map[string]any, mappings Mappings) bool {
	fills := MappedFills(spec, doc, snapshots, mappings)
	if len(fills) == 0 {
		return false
	}
	return len(ApplyFills(spec, doc, fills, ApplyOptions{Overwrite: OverwriteNever}).Applied) > 0
}
