package tracfin_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/usecases/sargen/formats/tracfin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func currentSpec(t *testing.T) *core.Spec {
	t.Helper()
	s, ok := tracfin.Spec(tracfin.CurrentVersion)
	require.True(t, ok)
	return s
}

func currentFormat(t *testing.T) core.Format {
	t.Helper()
	f, ok := tracfin.New(tracfin.CurrentVersion)
	require.True(t, ok, "TRACFIN %s must be a known version", tracfin.CurrentVersion)
	return f
}

func TestSpec_TemplatesAreUniqueAndParseable(t *testing.T) {
	s := currentSpec(t)
	seen := map[string]bool{}
	walkNodes(s.Root, func(n *core.Node) {
		assert.False(t, seen[n.Template], "gabarit en double : %s", n.Template)
		seen[n.Template] = true
		_, err := core.ParsePath(string(concretePath(n.Template)))
		assert.NoError(t, err, "gabarit non lisible par ParsePath : %s", n.Template)
		assert.Same(t, n, s.NodeAt(n.Template), "NodeAt ne retrouve pas %s", n.Template)
	})
}

func TestSpec_PatternsCompileInGo(t *testing.T) {
	s := currentSpec(t)
	walkNodes(s.Root, func(n *core.Node) {
		if n.Pattern == "" {
			return
		}
		_, err := regexp.Compile("^(?:" + n.Pattern + ")$")
		assert.NoError(t, err, "motif illisible par Go : %s (%s)", n.Template, n.Pattern)
	})
	assert.NotContains(t, s.NodeAt("organisme.adresse.tel").Pattern, "^")
	assert.NotContains(t, s.NodeAt("organisme.adresse.courriel").Pattern, "$")
	assert.False(t, strings.HasPrefix(s.NodeAt("personnes.pp[].referencesFinancieres.referenceFinanciereIban[].iban").Pattern, "^"))
}

func TestSpec_CodeListsAndRefsResolve(t *testing.T) {
	s := currentSpec(t)
	walkNodes(s.Root, func(n *core.Node) {
		if n.Type == core.TypeCode {
			_, ok := s.CodeLists[n.CodeList]
			assert.True(t, ok, "liste de codes absente pour %s : %q", n.Template, n.CodeList)
		}
		if n.Type == core.TypeRef {
			assert.NotEmpty(t, n.RefTargets, n.Template)
			for _, target := range n.RefTargets {
				assert.NotNil(t, s.NodeAt(target), "cible de ref introuvable : %s -> %s", n.Template, target)
			}
		}
	})
}

func TestSpec_RulesResolve(t *testing.T) {
	s := currentSpec(t)
	ids := map[string]bool{}
	for _, rule := range s.Rules {
		assert.False(t, ids[rule.ID], "identifiant de règle en double : %s", rule.ID)
		ids[rule.ID] = true
		assert.NotEmpty(t, rule.Description, rule.ID)
		for _, path := range append(append([]string{}, rule.Then...), rule.Among...) {
			assert.NotNil(t, s.NodeAt(path), "%s : gabarit introuvable %s", rule.ID, path)
		}
		if rule.When != nil {
			assert.NotNil(t, s.NodeAt(rule.When.Path), "%s : gabarit introuvable %s", rule.ID, rule.When.Path)
		}
	}
}

func TestSpec_ExportIDsAndDefaults(t *testing.T) {
	s := currentSpec(t)

	for _, template := range []string{
		"personnes.pp[].id",
		"personnes.pm[].id",
		"personnes.pnc[].id",
		"personnes.pp[].referencesFinancieres.referenceFinanciereIban[].id",
		"personnes.pnc[].referencesFinancieres.referenceFinanciereAutre[].id",
	} {
		node := s.NodeAt(template)
		require.NotNil(t, node, template)
		assert.True(t, node.ExportID, template)
	}
	assert.True(t, s.NodeAt("personnes.pp[].referencesFinancieres.referenceFinanciereIban[].id").Attribute)
	assert.False(t, s.NodeAt("personnes.pp[].implication").ExportID)

	for template := range s.Defaults {
		assert.NotNil(t, s.NodeAt(template), template)
	}
	assert.Equal(t, "false", s.Defaults["context.general.estRequisitionJudiciaire"])
	assert.Equal(t, []string{"DS_INITIALE"}, s.ReportTypes)
}

func TestSpec_OutOfScopeSectionsAreDropped(t *testing.T) {
	s := currentSpec(t)
	for _, template := range []string{"operations.operationEnCours[]", "operationstdf", "pieceJointe"} {
		assert.Nil(t, s.NodeAt(template), template)
	}
	walkNodes(s.Root, func(n *core.Node) {
		assert.NotContains(t, n.Name, "idPieceJointe", n.Template)
	})
}

func TestSpec_UnknownVersionStaysUnknown(t *testing.T) {
	for range 2 {
		s, ok := tracfin.Spec("0.0.1")
		assert.False(t, ok)
		assert.Nil(t, s)
	}
}

func TestSpec_DromcomCountryListIncludesBothSources(t *testing.T) {
	s := currentSpec(t)
	node := s.NodeAt("operations.operation[].paysOrigineFonds")
	require.NotNil(t, node)
	list := s.CodeLists[node.CodeList]
	values := map[string]bool{}
	for _, c := range list.Codes {
		values[c.Value] = true
	}
	assert.True(t, values["GP"], "code DROM-COM attendu")
	assert.True(t, values["AF"], "code pays attendu")
}

func TestSpec_RulesUseKnownKindsAndOperators(t *testing.T) {
	for _, r := range currentSpec(t).Rules {
		assert.True(t, core.KnownRuleKind(r.Kind), "type de règle inconnu : %s (%s)", r.Kind, r.ID)
		if r.When != nil {
			assert.True(t, core.KnownConditionOp(r.When.Op), "opérateur inconnu : %s (%s)", r.When.Op, r.ID)
		}
	}
}

// Every country field of the XSD (t_pays, t_pays_dromcom) accepts a free text
// written with type="other"; the working country fields feed paysOrigineFonds
// and paysArriveeFonds.
func TestSpec_CountryNodesAreCodeOrText(t *testing.T) {
	spec := currentSpec(t)
	for _, tmpl := range []string{
		"personnes.pp[].etatCivil.paysNaissance",
		"personnes.pp[].etatCivil.nationalite[]",
		"personnes.pp[].coordonnees.adresse.pays",
		"personnes.pp[].activite.paysAutreTypeRegistre",
		"personnes.pm[].activiteCoordonnee.adresse.pays",
		"operations.operation[].paysOrigineFonds",
		"operations.operation[].paysArriveeFonds",
	} {
		n := spec.NodeAt(tmpl)
		require.NotNil(t, n, tmpl)
		assert.Equal(t, core.TypeCode, n.Type, tmpl)
		assert.True(t, n.CodeOrText, tmpl)
		require.NotNil(t, n.TextAttribute, tmpl)
		assert.Equal(t, core.XMLAttribute{Name: "type", Value: "other"}, *n.TextAttribute, tmpl)
	}
	for _, tmpl := range []string{"work.transactions[].paysOrigine", "work.transactions[].paysArrivee"} {
		n := spec.NodeAt(tmpl)
		require.NotNil(t, n, tmpl)
		assert.True(t, n.CodeOrText, tmpl)
		assert.Nil(t, n.TextAttribute, tmpl)
	}
	// No code_or_text outside countries, and the attribute is never a node.
	walkNodes(spec.Root, func(n *core.Node) {
		if n.CodeOrText && n.Export {
			assert.Contains(t, []string{"pays", "paysNaissance", "nationalite", "paysAutreTypeRegistre", "paysOrigineFonds", "paysArriveeFonds"}, n.Name, n.Template)
		}
	})
}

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
	objectGroups, mappableFacts := 0, 0
	var walk func(nodes []core.SchemaNode, inItem bool)
	walk = func(nodes []core.SchemaNode, inItem bool) {
		for _, n := range nodes {
			if n.Group != nil {
				byTemplate[n.Group.Template] = n
				if n.Group.ObjectBacked {
					objectGroups++
				}
				walk(n.Group.Children, inItem || n.Group.ObjectBacked)
				continue
			}
			byTemplate[n.Fact.Template] = n
			if n.Fact.Mappable {
				mappableFacts++
				assert.True(t, inItem, n.Fact.Template)
				assert.NotEmpty(t, n.Fact.ItemKind)
				assert.NotEmpty(t, n.Fact.FactPath)
			}
		}
	}
	walk(schema.Sections, false)
	assert.Equal(t, 40, objectGroups)
	assert.Positive(t, mappableFacts)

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

	categories := 0
	for _, n := range byTemplate {
		if n.Fact == nil || n.Fact.Key != "relationship_category" {
			continue
		}
		categories++
		category := n.Fact
		prefix := strings.TrimSuffix(category.Template, "categorieRelation")
		sub := byTemplate[prefix+"sousCategorieRelation"].Fact
		require.NotNil(t, sub)
		assert.NotEqual(t, category.CodeList, sub.CodeList)
		assert.Empty(t, category.OtherPrecisionTemplate)
		assert.Equal(t, prefix+"sousCategorieRelationAutre", sub.OtherPrecisionTemplate)
		assert.Empty(t, schema.CodeLists[category.CodeList].OtherCodes)
		assert.Contains(t, schema.CodeLists[sub.CodeList].OtherCodes, "TLP11")
		assert.Equal(t, []core.SchemaCode{
			{Code: "TLP54", Label: "Lien familial"},
			{Code: "TLP53", Label: "Lien personnel"},
			{Code: "TLP57", Label: "Economique ou financier"},
			{Code: "TLP52", Label: "Hiérarchique - capitalistique - statutaire - organisationnel"},
			{Code: "TLP55", Label: "Technique"},
			{Code: "TLP56", Label: "Autres"},
		}, schema.CodeLists[category.CodeList].Codes)
	}
	assert.Equal(t, 9, categories)

	sex := schema.CodeLists["liste_ref_sexe.csv"]
	require.NotNil(t, sex.UnknownCode)
	assert.Equal(t, "SEX3", *sex.UnknownCode)
	for name := range schema.CodeLists {
		if _, ok := s.SchemaCodeLists[name]; !ok {
			assert.Contains(t, s.CodeLists, name)
		}
	}
	for _, n := range byTemplate {
		if n.Fact != nil && n.Fact.CodeList != "" {
			assert.Contains(t, schema.CodeLists, n.Fact.CodeList, n.Fact.Template)
		}
	}
}

func TestSpec_MappableTargetsAndDefaults(t *testing.T) {
	s := currentSpec(t)

	// Within one object item group, a fact path designates one field, and every
	// occurrence of a kind offers the same targets.
	byKind := map[string][]core.FactTarget{}
	walkNodes(s.Root, func(n *core.Node) {
		if n.Kind != core.NodeGroup || !n.ObjectItem {
			return
		}
		seen := map[core.FactTarget]string{}
		var got []core.FactTarget
		for _, f := range n.FactNodes() {
			prev, dup := seen[f.Target]
			assert.False(t, dup, "%s: %s designates both %s and %s", n.Template, f.Target.FactPath, prev, f.Node.Template)
			seen[f.Target] = f.Node.Template
			got = append(got, f.Target)
		}
		if first, ok := byKind[n.Fact]; ok {
			assert.Equal(t, first, got, "%s", n.Template)
		} else {
			byKind[n.Fact] = got
		}
	})

	targets := map[core.FactTarget]bool{}
	for _, f := range s.MappableTargets() {
		targets[f.Target] = true
	}

	// Every default mapping of the data model's semantic types resolves in TRACFIN.
	semantics := []models.FieldSemanticType{
		models.FieldSemanticTypeName, models.FieldSemanticTypeFirstName, models.FieldSemanticTypeLastName,
		models.FieldSemanticTypeCurrency, models.FieldSemanticTypeRegistrationNumber, models.FieldSemanticTypeTaxId,
		models.FieldSemanticTypeIban, models.FieldSemanticTypeBic, models.FieldSemanticTypeUrl,
		models.FieldSemanticTypeEmail, models.FieldSemanticTypePhoneNumber, models.FieldSemanticTypeDateOfBirth,
		models.FieldSemanticTypeInitiationDate, models.FieldSemanticTypeMonetaryAmount,
	}
	fields := map[string]models.Field{}
	for _, sem := range semantics {
		fields[string(sem)] = models.Field{Name: string(sem), SemanticType: sem}
	}
	for _, st := range []models.SemanticType{
		models.SemanticTypePerson, models.SemanticTypeCompany, models.SemanticTypeTransaction, models.SemanticTypeAccount,
	} {
		m := core.DefaultTableMapping(models.Table{SemanticType: st, Fields: fields})
		require.NotEmpty(t, m.ItemKind, st)
		assert.NotEmpty(t, m.Fields, st)
		for _, f := range m.Fields {
			assert.True(t, targets[core.FactTarget{ItemKind: f.ItemKind, FactPath: f.FactPath}], "%s.%s -> %s %s", st, f.FieldName, f.ItemKind, f.FactPath)
			assert.Equal(t, m.ItemKind, f.ItemKind)
		}
	}

	// Ambiguous semantic types feed nothing; non-entity tables and accounts without IBAN are context.
	twice := map[string]models.Field{
		"mail_1": {Name: "mail_1", SemanticType: models.FieldSemanticTypeEmail},
		"mail_2": {Name: "mail_2", SemanticType: models.FieldSemanticTypeEmail},
		"first":  {Name: "first", SemanticType: models.FieldSemanticTypeFirstName},
	}
	m := core.DefaultTableMapping(models.Table{SemanticType: models.SemanticTypePerson, Fields: twice})
	assert.Equal(t, []models.SarFieldMapping{{FieldName: "first", ItemKind: "natural_person", FactPath: "civil_status.first_name"}}, m.Fields)
	assert.Empty(t, core.DefaultTableMapping(models.Table{SemanticType: models.SemanticTypeEvent, Fields: fields}).ItemKind)
	assert.Empty(t, core.DefaultTableMapping(models.Table{SemanticType: models.SemanticTypeAccount, Fields: twice}).ItemKind)
}

func TestApplyMappings(t *testing.T) {
	s := currentSpec(t)
	customer := core.ObjectRef{Table: "customers", ObjectID: "c1"}
	doc := core.NewDocument()
	pp := doc.AddItem("personnes.pp", "pp", customer)
	iban := doc.AddItem(core.Path(string(pp)+".referencesFinancieres.referenceFinanciereIban"), "iban", customer)

	snapshots := map[core.ObjectRef]map[string]any{customer: {
		"first_name": "Jeanne",
		"born":       time.Date(1980, 5, 17, 0, 0, 0, 0, time.UTC),
		"iban":       "FR7630006000011234567890189",
		"email":      "jeanne@example.com",
		"city":       "Paris",
		"bad_sex":    "zzz-not-a-code",
	}}
	mappings := core.Mappings{"customers": {
		"first_name": {ItemKind: "natural_person", FactPath: "civil_status.first_name"},
		"born":       {ItemKind: "natural_person", FactPath: "civil_status.birth_date"},
		"email":      {ItemKind: "natural_person", FactPath: "contact_details.email"},
		"city":       {ItemKind: "natural_person", FactPath: "contact_details.address.city"},
		"bad_sex":    {ItemKind: "natural_person", FactPath: "civil_status.sex"},
		"iban":       {ItemKind: "iban_reference", FactPath: "iban"},
		"unknown":    {ItemKind: "natural_person", FactPath: "no.such.fact"},
	}}

	require.True(t, core.ApplyMappings(s, doc, snapshots, mappings))

	birth := doc.Values[core.Path(string(pp)+".etatCivil.dateNaissance")]
	assert.Equal(t, "1980-05-17", birth.Value)
	assert.Equal(t, core.OriginMapping, birth.Origin)
	assert.False(t, birth.Reviewed)
	require.Len(t, birth.Sources, 1)
	assert.Equal(t, "born", birth.Sources[0].Field)

	assert.Equal(t, "Paris", doc.Values[core.Path(string(pp)+".coordonnees.adresse.ville")].Value)
	assert.Equal(t, "FR7630006000011234567890189", doc.Values[core.Path(string(iban)+".iban")].Value)
	assert.NotContains(t, doc.Values, core.Path(string(pp)+".etatCivil.sexe"), "invalid mapped values are left out")

	keys := doc.ItemKeys(core.Path(string(pp) + ".etatCivil.prenom"))
	require.Len(t, keys, 1)
	assert.Equal(t, "Jeanne", doc.Values[core.Path(string(pp)+".etatCivil.prenom["+keys[0]+"]")].Value)

	// Idempotent: a second pass changes nothing and adds no repeated value.
	assert.False(t, core.ApplyMappings(s, doc, snapshots, mappings))
	assert.Len(t, doc.ItemKeys(core.Path(string(pp)+".etatCivil.prenom")), 1)

	// Clearing a repeatable field leaves a manual tombstone that mappings must not refill.
	firstNamePath := core.Path(string(pp) + ".etatCivil.prenom[" + keys[0] + "]")
	core.ApplyFills(s, doc, []core.Fill{{Path: firstNamePath, Value: "", Origin: core.OriginManual}}, core.ApplyOptions{Overwrite: core.OverwriteAll})
	assert.False(t, core.ApplyMappings(s, doc, snapshots, mappings))
	assert.Len(t, doc.ItemKeys(core.Path(string(pp)+".etatCivil.prenom")), 1)
	assert.Empty(t, doc.Values[firstNamePath].Value)

	// The Case Agent does not replace a mapped value (reports a conflict instead).
	emailPath := core.Path(string(pp) + ".coordonnees.courriel")
	res := core.ApplyFills(s, doc, []core.Fill{{
		Path: emailPath, Value: "other@example.com", Origin: core.OriginLLM, Confidence: core.ConfidenceHigh,
		Sources: []core.SourceRef{{Object: customer, Field: "email", RawValue: "other@example.com"}},
	}}, core.ApplyOptions{Overwrite: core.OverwriteNonManual})
	assert.Empty(t, res.Applied)
	require.Len(t, res.Conflicts, 1)
	assert.Equal(t, "jeanne@example.com", doc.Values[emailPath].Value)
}
