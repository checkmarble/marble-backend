package tracfin_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

func TestSpec_ObjectItemKinds(t *testing.T) {
	s := currentSpec(t)
	assert.Equal(t, []string{
		"account_reference", "bank_card_reference", "cash_reference", "cheque_reference", "contract_reference",
		"crypto_asset_reference", "e_wallet_reference", "iban_reference", "legal_person", "natural_person",
		"online_fundraiser_reference", "other_reference", "prepaid_card_reference", "transaction",
		"unidentified_person", "unknown_reference",
	}, s.ObjectItemKinds())
}

func TestSpec_MappableTargetsAreUnique(t *testing.T) {
	s := currentSpec(t)
	// Within one item group, a fact path designates one field.
	for _, kind := range s.ObjectItemKinds() {
		for _, item := range s.ObjectItemNodes(kind) {
			seen := map[core.FactTarget]string{}
			for _, f := range item.FactNodes() {
				prev, dup := seen[f.Target]
				assert.False(t, dup, "%s: %s designates both %s and %s", item.Template, f.Target.FactPath, prev, f.Node.Template)
				seen[f.Target] = f.Node.Template
			}
		}
	}
	// Every occurrence of a kind offers the same targets (the person kinds
	// repeat the same financial references).
	for _, kind := range s.ObjectItemKinds() {
		nodes := s.ObjectItemNodes(kind)
		var first []core.FactTarget
		for i, item := range nodes {
			var got []core.FactTarget
			for _, f := range item.FactNodes() {
				got = append(got, f.Target)
			}
			if i == 0 {
				first = got
				continue
			}
			assert.Equal(t, first, got, "%s", item.Template)
		}
	}
}

func TestSpec_ResolveTarget(t *testing.T) {
	s := currentSpec(t)
	got := s.ResolveTarget(core.FactTarget{ItemKind: "natural_person", FactPath: "civil_status.birth_date"})
	require.Len(t, got, 1)
	assert.Equal(t, "personnes.pp[].etatCivil.dateNaissance", got[0].Node.Template)

	// Both address groups of a person are told apart by their parent.
	home := s.ResolveTarget(core.FactTarget{ItemKind: "natural_person", FactPath: "contact_details.address.city"})
	work := s.ResolveTarget(core.FactTarget{ItemKind: "natural_person", FactPath: "occupation.address.city"})
	require.Len(t, home, 1)
	require.Len(t, work, 1)
	assert.NotEqual(t, home[0].Node.Template, work[0].Node.Template)

	// A fact below a repeatable group is not mappable.
	assert.Empty(t, s.ResolveTarget(core.FactTarget{ItemKind: "natural_person", FactPath: "civil_status.other_identity.birth_date"}))
	// A judgment is not mappable.
	assert.Empty(t, s.ResolveTarget(core.FactTarget{ItemKind: "natural_person", FactPath: "involvement"}))
	// Unknown kind.
	assert.Empty(t, s.ResolveTarget(core.FactTarget{ItemKind: "spaceship", FactPath: "x"}))

	// A repeatable field is mappable.
	assert.Len(t, s.ResolveTarget(core.FactTarget{ItemKind: "natural_person", FactPath: "civil_status.first_name"}), 1)

	iban := s.ResolveTarget(core.FactTarget{ItemKind: "iban_reference", FactPath: "iban"})
	require.NotEmpty(t, iban)
	assert.True(t, iban[0].Required)
	holder := s.ResolveTarget(core.FactTarget{ItemKind: "iban_reference", FactPath: "holder_role"})
	require.NotEmpty(t, holder)
	assert.False(t, holder[0].Required)
}

func TestSchema_MappableFacts(t *testing.T) {
	schema := core.BuildSchema(currentSpec(t))
	var groups, mappable int
	var walk func(nodes []core.SchemaNode, inItem bool)
	walk = func(nodes []core.SchemaNode, inItem bool) {
		for _, n := range nodes {
			if n.Group != nil {
				if n.Group.ObjectBacked {
					groups++
				}
				walk(n.Group.Children, inItem || n.Group.ObjectBacked)
				continue
			}
			if n.Fact.Mappable {
				mappable++
				assert.True(t, inItem, n.Fact.Template)
				assert.NotEmpty(t, n.Fact.ItemKind)
				assert.NotEmpty(t, n.Fact.FactPath)
			}
		}
	}
	walk(schema.Sections, false)
	assert.Equal(t, 40, groups)
	assert.Positive(t, mappable)
}

// Every default mapping of the data model's semantic types designates a fact of
// the format.
func TestDefaultTableMappings_ResolveInTracfin(t *testing.T) {
	s := currentSpec(t)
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
	total := 0
	for _, st := range []models.SemanticType{
		models.SemanticTypePerson, models.SemanticTypeCompany, models.SemanticTypeTransaction, models.SemanticTypeAccount,
	} {
		m := core.DefaultTableMapping(models.Table{SemanticType: st, Fields: fields})
		require.NotEmpty(t, m.ItemKind, st)
		assert.NotEmpty(t, m.Fields, st)
		for field, target := range m.Fields {
			total++
			assert.NotEmpty(t, s.ResolveTarget(target), "%s.%s -> %s %s", st, field, target.ItemKind, target.FactPath)
			assert.Equal(t, m.ItemKind, target.ItemKind)
		}
	}
	assert.Positive(t, total)

	// An ambiguous semantic type feeds nothing; other tables are context.
	twice := map[string]models.Field{
		"mail_1": {Name: "mail_1", SemanticType: models.FieldSemanticTypeEmail},
		"mail_2": {Name: "mail_2", SemanticType: models.FieldSemanticTypeEmail},
		"first":  {Name: "first", SemanticType: models.FieldSemanticTypeFirstName},
	}
	m := core.DefaultTableMapping(models.Table{SemanticType: models.SemanticTypePerson, Fields: twice})
	assert.Equal(t, map[string]core.FactTarget{"first": {ItemKind: "natural_person", FactPath: "civil_status.first_name"}}, m.Fields)
	assert.Empty(t, core.DefaultTableMapping(models.Table{SemanticType: models.SemanticTypeEvent, Fields: fields}).ItemKind)
	assert.Empty(t, core.DefaultTableMapping(models.Table{SemanticType: models.SemanticTypeAccount, Fields: twice}).ItemKind,
		"an account without an IBAN field is context")
}

func objectRef(table, id string) core.ObjectRef { return core.ObjectRef{Table: table, ObjectID: id} }

func TestApplyMappings(t *testing.T) {
	s := currentSpec(t)
	customer := objectRef("customers", "c1")
	doc := core.NewDocument()
	pp := doc.AddItem("personnes.pp", "pp", customer)
	iban := doc.AddItem(core.Path(string(pp)+".referencesFinancieres.referenceFinanciereIban"), "iban", customer)

	snapshots := map[core.ObjectRef]map[string]any{customer: {
		"first_name": "Jeanne",
		"born":       time.Date(1980, 5, 17, 0, 0, 0, 0, time.UTC),
		"iban":       "FR7630006000011234567890189",
		"email":      "jeanne@example.com",
		"city":       "Paris",
	}}
	mappings := core.Mappings{"customers": {
		"first_name": {ItemKind: "natural_person", FactPath: "civil_status.first_name"},
		"born":       {ItemKind: "natural_person", FactPath: "civil_status.birth_date"},
		"email":      {ItemKind: "natural_person", FactPath: "contact_details.email"},
		"city":       {ItemKind: "natural_person", FactPath: "contact_details.address.city"},
		"iban":       {ItemKind: "iban_reference", FactPath: "iban"},
		"unknown":    {ItemKind: "natural_person", FactPath: "no.such.fact"},
	}}

	changed := core.ApplyMappings(s, doc, snapshots, mappings)
	require.True(t, changed)

	val := func(p string) core.Value { return doc.Values[core.Path(p)] }

	birth := val(string(pp) + ".etatCivil.dateNaissance")
	assert.Equal(t, "1980-05-17", birth.Value)
	assert.Equal(t, core.OriginMapping, birth.Origin)
	assert.False(t, birth.Reviewed)
	require.Len(t, birth.Sources, 1)
	assert.Equal(t, customer, birth.Sources[0].Object)
	assert.Equal(t, "born", birth.Sources[0].Field)

	city := val(string(pp) + ".coordonnees.adresse.ville")
	assert.Equal(t, "Paris", city.Value)
	assert.False(t, city.Reviewed)

	email := val(string(pp) + ".coordonnees.courriel")
	assert.Equal(t, "jeanne@example.com", email.Value)
	assert.Equal(t, core.OriginMapping, email.Origin)

	assert.Equal(t, "FR7630006000011234567890189", val(string(iban)+".iban").Value)

	// A repeatable field takes its value in a new item.
	keys := doc.ItemKeys(core.Path(string(pp) + ".etatCivil.prenom"))
	require.Len(t, keys, 1)
	assert.Equal(t, "Jeanne", val(string(pp)+".etatCivil.prenom["+keys[0]+"]").Value)

	// Idempotent: a second pass changes nothing and adds no repeated value.
	assert.False(t, core.ApplyMappings(s, doc, snapshots, mappings))
	assert.Len(t, doc.ItemKeys(core.Path(string(pp)+".etatCivil.prenom")), 1)
}

func TestApplyMappings_InvalidDataValuesAreLeftOut(t *testing.T) {
	s := currentSpec(t)
	customer := objectRef("customers", "c1")
	doc := core.NewDocument()
	pp := doc.AddItem("personnes.pp", "pp", customer)
	mappings := core.Mappings{"customers": {
		"born": {ItemKind: "natural_person", FactPath: "civil_status.birth_date"},
		"sex":  {ItemKind: "natural_person", FactPath: "civil_status.sex"},
	}}
	snapshots := map[core.ObjectRef]map[string]any{customer: {"born": "not a date", "sex": "zzz-not-a-code"}}

	core.ApplyMappings(s, doc, snapshots, mappings)
	assert.NotContains(t, doc.Values, core.Path(string(pp)+".etatCivil.dateNaissance"))
	assert.NotContains(t, doc.Values, core.Path(string(pp)+".etatCivil.sexe"))
}

func TestApplyFills_TheCaseAgentDoesNotReplaceAMappedValue(t *testing.T) {
	s := currentSpec(t)
	customer := objectRef("customers", "c1")
	doc := core.NewDocument()
	pp := doc.AddItem("personnes.pp", "pp", customer)
	path := core.Path(string(pp) + ".coordonnees.courriel")
	core.ApplyMappings(s, doc, map[core.ObjectRef]map[string]any{customer: {"mail": "data@example.com"}},
		core.Mappings{"customers": {"mail": {ItemKind: "natural_person", FactPath: "contact_details.email"}}})
	require.Equal(t, "data@example.com", doc.Values[path].Value)

	res := core.ApplyFills(s, doc, []core.Fill{{
		Path: path, Value: "other@example.com", Origin: core.OriginLLM, Confidence: core.ConfidenceHigh,
		Sources: []core.SourceRef{{Object: customer, Field: "mail", RawValue: "other@example.com"}},
	}}, core.ApplyOptions{Overwrite: core.OverwriteNonManual})
	assert.Empty(t, res.Applied)
	require.Len(t, res.Conflicts, 1)
	assert.Equal(t, "data@example.com", doc.Values[path].Value)
}
