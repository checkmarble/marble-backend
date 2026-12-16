package core

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func schemaTestSpec() *Spec {
	return &Spec{
		Key: FormatKey{Family: "test", Country: "XX", Version: "1.0.0"},
		Root: &Node{Kind: NodeGroup, Children: []*Node{
			{Name: "p", Template: "p[]", Kind: NodeGroup, Min: 0, Max: -1, Export: true, Fact: "natural_person", Children: []*Node{
				{Name: "id", Template: "p[].id", Kind: NodeField, Type: TypeInteger, Min: 1, Max: 1, Export: true, ExportID: true},
				{Name: "sexe", Template: "p[].sexe", Kind: NodeField, Type: TypeCode, Min: 1, Max: 1, Export: true, Fact: "sex", CodeList: "sex"},
				{Name: "total", Template: "p[].total", Kind: NodeField, Type: TypeDecimal, Max: 1, Export: true, Nature: NatureComputed, Fact: "total_amount"},
				{Name: "lien", Template: "p[].lien", Kind: NodeField, Type: TypeRef, Max: 1, Export: true, Fact: "person", RefTargets: []string{"p[]"}},
			}},
			{Name: "text", Template: "text", Kind: NodeField, Type: TypeString, Min: 1, Max: 1, Export: true, Nature: NatureAnalyst, Fact: "narrative", MaxLength: 100},
		}},
		CodeLists: map[string]CodeList{
			"sex":    {Name: "sex", Codes: []Code{{Value: "F", Label: "Femme"}, {Value: "U", Label: "Inconnu"}}, UnknownCode: "U"},
			"unused": {Name: "unused"},
		},
	}
}

func TestBuildSchema(t *testing.T) {
	s := BuildSchema(schemaTestSpec())

	assert.Equal(t, "test:XX:1.0.0", s.FormatKey)
	require.Len(t, s.Sections, 2)
	p := s.Sections[0].Group
	require.NotNil(t, p)
	assert.Equal(t, "natural_person", p.Key)
	assert.Equal(t, "Natural person", p.Label)
	assert.Nil(t, p.Max)
	assert.True(t, p.Repeatable)
	assert.True(t, p.ItemsEditable)
	require.Len(t, p.Children, 3, "the export id is left out")

	sex := p.Children[0].Fact
	assert.Equal(t, "code", sex.Type)
	assert.True(t, sex.Required)
	assert.True(t, sex.Editable)
	assert.Equal(t, SourceCopied, sex.Source)

	total := p.Children[1].Fact
	assert.Equal(t, SourceComputed, total.Source)
	assert.False(t, total.Editable, "computed inside an item")

	ref := p.Children[2].Fact
	assert.Equal(t, "reference", ref.Type)
	assert.Equal(t, []string{"p[]"}, ref.RefTargets)

	text := s.Sections[1].Fact
	assert.Equal(t, SourceNarrative, text.Source)
	assert.False(t, text.Editable)
	assert.Equal(t, 100, text.MaxLength)

	require.Len(t, s.CodeLists, 1, "only the lists a fact uses")
	list := s.CodeLists["sex"]
	require.NotNil(t, list.UnknownCode)
	assert.Equal(t, "U", *list.UnknownCode)
	assert.Equal(t, []SchemaCode{{Code: "F", Label: "Femme"}, {Code: "U", Label: "Inconnu"}}, list.Codes)
	assert.Equal(t, []string{}, list.OtherCodes)
}

func TestBuildSchema_JSONShape(t *testing.T) {
	raw, err := json.Marshal(BuildSchema(schemaTestSpec()))
	require.NoError(t, err)
	var out struct {
		Sections []map[string]any `json:"sections"`
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	require.Len(t, out.Sections, 2)
	assert.Equal(t, "group", out.Sections[0]["kind"])
	assert.Nil(t, out.Sections[0]["max"], "unbounded is null")
	assert.Equal(t, "fact", out.Sections[1]["kind"])
	assert.Equal(t, false, out.Sections[1]["editable"], "booleans are always present")
	assert.Equal(t, []any{}, out.Sections[1]["ref_targets"])
}
