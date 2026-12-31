package tracfin

import (
	"fmt"
	"slices"
	"strings"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// Questions about what the export requires and nothing establishes. Most of these
// needs only appear once the analyst has answered something else: a side of the
// transactions once the direction is known, the nature of an offence once the
// legal framework is chosen.

// What the analyst writes for a counterparty nobody knows. The country takes the
// unknown code of its list.
const (
	unknownParty     = "Inconnu"
	unknownReference = "Inconnue"
)

// partySide is one side of a transaction and the operation type (cash) that has
// nobody on it.
type partySide struct {
	name, person, free, ref, country string
	exemptType                       string
}

var (
	issuerSide      = partySide{"issuer", "emetteurPersonne", "emetteurLibre", "refEmission", "paysOrigine", "OT07"}
	beneficiarySide = partySide{"beneficiary", "beneficiairePersonne", "beneficiaireLibre", "refReception", "paysArrivee", "OT06"}
)

// missingSideFills returns what is empty on one side of a transaction, filled as
// unknown, and whether nobody at all is known there.
func (f *format) missingSideFills(doc *core.Document, tx core.Path, side partySide) (fills []core.Fill, nobody bool) {
	empty := func(name string) bool { return strings.TrimSpace(doc.Values[tx.Child(name)].Value) == "" }
	if doc.Values[tx.Child("typeOperation")].Value == side.exemptType {
		return nil, false
	}
	add := func(name, value string) {
		fills = append(fills, core.Fill{Path: tx.Child(name), Value: value, Origin: core.OriginManual})
	}
	nobody = empty(side.person) && empty(side.free)
	if nobody {
		add(side.free, unknownParty)
	}
	if empty(side.ref) {
		add(side.ref, unknownReference)
	}
	if country := f.spec.NodeAt(tx.Child(side.country).Template()); empty(side.country) && country != nil {
		add(side.country, f.spec.CodeLists[country.CodeList].UnknownCode)
	}
	return fills, nobody
}

// counterpartyQuestions asks, for all the transactions at once, about the issuer
// and the beneficiary the operation lines need (name, reference, country): one
// question per side, or a single one for the transactions where nobody is known
// on either side. Its only option says that they are really unknown.
func (f *format) counterpartyQuestions(doc *core.Document) []core.QuestionDraft {
	type group struct {
		fills []core.Fill
		txs   []string
	}
	var neither, issuer, beneficiary group
	add := func(g *group, tx core.Path, fills ...core.Fill) {
		if len(fills) > 0 {
			g.fills = append(g.fills, fills...)
			g.txs = append(g.txs, sourceLabel(doc, tx))
		}
	}
	for _, k := range doc.ItemKeys(transactionsContainer) {
		tx := transactionsContainer.Key(k)
		from, noIssuer := f.missingSideFills(doc, tx, issuerSide)
		to, noBeneficiary := f.missingSideFills(doc, tx, beneficiarySide)
		if noIssuer && noBeneficiary {
			add(&neither, tx, slices.Concat(from, to)...)
			continue
		}
		add(&issuer, tx, from...)
		add(&beneficiary, tx, to...)
	}
	var out []core.QuestionDraft
	for _, q := range []struct {
		group
		text string
	}{
		{neither, "Les données ne donnent ni l'émetteur ni le bénéficiaire de : %s. Renseignez ce que vous savez ; choisissez « Inconnu » si les deux sont réellement inconnus."},
		{issuer, "Des informations sur l'émetteur (nom, référence financière, pays) manquent pour : %s. Renseignez ce que vous savez ; choisissez « Inconnu » si elles sont réellement inconnues."},
		{beneficiary, "Des informations sur le bénéficiaire (nom, référence financière, pays) manquent pour : %s. Renseignez ce que vous savez ; choisissez « Inconnu » si elles sont réellement inconnues."},
	} {
		if len(q.fills) == 0 {
			continue
		}
		paths := make([]core.Path, len(q.fills))
		for i, fill := range q.fills {
			paths[i] = fill.Path
		}
		out = append(out, core.QuestionDraft{
			Paths: paths, Text: fmt.Sprintf(q.text, listObjects(q.txs)),
			Options: []core.QuestionOption{{Label: unknownParty, Fills: q.fills}},
		})
	}
	return out
}

// ruleQuestion is the question that goes with a rule the document breaks for want
// of a value at path: one option per code of the list of the field (those of codes when
// set), none for a free text.
type ruleQuestion struct {
	rule  string
	path  core.Path
	codes []string
	text  string
}

var ruleQuestions = []ruleQuestion{
	{
		rule: ruleCadreLegalPrincipal, path: "context.natureSoupcon.cadreLegal[+a]", codes: cadreLegalPrincipalCodes,
		text: "Le cadre légal choisi ne suffit pas à lui seul : quel cadre légal principal l'accompagne ?",
	},
	{
		rule: "nsp_requise_si_cl02", path: "context.natureSoupcon.natureSoupconPenale[+a]",
		text: "Le cadre légal est un soupçon d'infraction pénale : laquelle ?",
	},
	{
		rule: "nff_requise_si_cl03", path: "context.natureSoupcon.natureFraudeFiscale[+a]",
		text: "Le cadre légal est un soupçon de fraude fiscale : laquelle ?",
	},
	{
		rule: "autre_nsp_requise_si_nsp15", path: "context.natureSoupcon.autreNatureSoupconPenale",
		text: "La nature de l'infraction soupçonnée est « Autre » : précisez-la.",
	},
	{
		rule: "autre_nff_requise_si_nff10", path: "context.natureSoupcon.autreNatureFraudeFiscale",
		text: "La nature de la fraude fiscale soupçonnée est « Autre » : précisez-la.",
	},
}

// suspicionQuestions asks for what the legal framework chosen makes required.
func (f *format) suspicionQuestions(doc *core.Document) []core.QuestionDraft {
	broken := map[string]bool{}
	for _, i := range f.Validate(doc) {
		broken[i.Code] = true
	}
	var out []core.QuestionDraft
	for _, q := range ruleQuestions {
		if !broken[core.RuleIssue(q.rule, "", "", "").Code] {
			continue
		}
		d := core.QuestionDraft{Paths: []core.Path{q.path}, Text: q.text}
		for _, c := range f.spec.CodeLists[f.spec.NodeAt(q.path.Template()).CodeList].Codes {
			if len(q.codes) == 0 || slices.Contains(q.codes, c.Value) {
				d.Options = append(d.Options, core.QuestionOption{
					Label: c.Label, Fills: []core.Fill{{Path: q.path, Value: c.Value, Origin: core.OriginManual}},
				})
			}
		}
		out = append(out, d)
	}
	return out
}
