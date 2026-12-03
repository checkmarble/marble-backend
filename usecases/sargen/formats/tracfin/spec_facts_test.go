package tracfin_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

func TestSpec_OtherPrecisionPointsToATextFieldOfTheSameItem(t *testing.T) {
	s := currentSpec(t)
	count := 0
	walkNodes(s.Root, func(n *core.Node) {
		if n.OtherPrecision == "" {
			return
		}
		count++
		target := s.NodeAt(n.OtherPrecision)
		require.NotNil(t, target, "%s: precision %s not found", n.Template, n.OtherPrecision)
		assert.Equal(t, core.NodeField, target.Kind)
		assert.NotEmpty(t, s.CodeLists[n.CodeList].OtherCodes, "%s: its list has no other code", n.Template)
		// The precision sits in the same item as the code (same repeatable
		// ancestors), so one concrete path leads from one to the other.
		itemOf := func(tmpl string) string { return tmpl[:strings.LastIndex(tmpl, "[]")+1] }
		assert.True(t, strings.HasPrefix(n.Template, itemOf(target.Template)), "%s and %s", n.Template, target.Template)
	})
	assert.Equal(t, 17, count)
}

func TestSpec_RegisterCodesCarryTheirPublishedMeaning(t *testing.T) {
	list := currentSpec(t).CodeLists["t_registre"]
	i := slices.IndexFunc(list.Codes, func(c core.Code) bool { return c.Value == "RN5" })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, "LEI (Legal Entity Identifier)", list.Codes[i].Label)
	assert.Equal(t, []string{"RN6", "RN7"}, list.OtherCodes)
}

func TestSchema_Tracfin(t *testing.T) {
	s := currentSpec(t)
	schema := core.BuildSchema(s)
	assert.Equal(t, "tracfin:FR:1.4.0", schema.FormatKey)

	byTemplate := map[string]core.SchemaNode{}
	var walk func(nodes []core.SchemaNode)
	walk = func(nodes []core.SchemaNode) {
		for _, n := range nodes {
			if n.Group != nil {
				byTemplate[n.Group.Template] = n
				walk(n.Group.Children)
			} else {
				byTemplate[n.Fact.Template] = n
			}
		}
	}
	walk(schema.Sections)

	_, hasExportID := byTemplate["personnes.pp[].id"]
	assert.False(t, hasExportID, "export ids are not facts")

	pp := byTemplate["personnes.pp[]"].Group
	require.NotNil(t, pp)
	assert.Equal(t, "natural_person", pp.Key)
	assert.Equal(t, "Natural person", pp.Label)
	assert.True(t, pp.Repeatable)
	assert.True(t, pp.ItemsEditable)
	require.NotNil(t, pp.Max)
	assert.Equal(t, 30, *pp.Max)

	birth := byTemplate["personnes.pp[].etatCivil.dateNaissance"].Fact
	require.NotNil(t, birth)
	assert.Equal(t, "birth_date", birth.Key)
	assert.Equal(t, "date", birth.Type)
	assert.Equal(t, "dateNaissance", birth.FieldName)
	assert.True(t, birth.Editable)

	ops := byTemplate["operations.operation[]"].Group
	require.NotNil(t, ops)
	assert.False(t, ops.ItemsEditable, "operation lines are computed")
	assert.False(t, byTemplate["operations.operation[].montantTotal"].Fact.Editable)
	assert.True(t, byTemplate["operations.montantTotal"].Fact.Editable, "a computed total may be corrected by hand")

	narrative := byTemplate["analyse"].Fact
	assert.Equal(t, core.SourceNarrative, narrative.Source)
	assert.False(t, narrative.Editable)

	assert.Equal(t, core.SourceFormatParameter, byTemplate["organisme.libelle"].Fact.Source)

	tx := byTemplate["work.transactions[]"].Group
	assert.False(t, tx.Exported)
	assert.Nil(t, tx.Max, "unbounded")

	sub := byTemplate["personnes.pm[].lienAutrePp[].typeRelation[].sousCategorieRelation"].Fact
	assert.Equal(t, "personnes.pm[].lienAutrePp[].typeRelation[].sousCategorieRelationAutre", sub.OtherPrecisionTemplate)

	sex := schema.CodeLists["liste_ref_sexe.csv"]
	require.NotNil(t, sex.UnknownCode)
	assert.Equal(t, "SEX3", *sex.UnknownCode)
	for name := range schema.CodeLists {
		assert.Contains(t, s.CodeLists, name)
	}
	for _, n := range byTemplate {
		if n.Fact != nil && n.Fact.CodeList != "" {
			assert.Contains(t, schema.CodeLists, n.Fact.CodeList, n.Fact.Template)
		}
	}
}
