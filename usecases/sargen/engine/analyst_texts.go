package engine

import (
	"fmt"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// Why a run stopped before its end: written on the job error (English) and, in
// the language of the format, in the question left to the analyst.
const (
	limitTurns        = "maximum number of turns reached"
	limitToolCalls    = "maximum number of tool calls reached"
	limitInputTokens  = "maximum number of input tokens reached"
	limitDuration     = "maximum duration reached"
	limitOutputTokens = "answer cut by the model's output limit"
	limitEmptyAnswer  = "empty answer from the model"
	limitStructured   = "invalid structured output after corrections"
	limitSchema       = "answer does not match the schema after corrections"
)

// Questions the engine itself asks.
const (
	textMissingField       = "missing value: field %s is required and could not be filled automatically"
	textMissingCode        = "missing value: %s — the generation did not establish it; enter the value, or \"%s\" if it is really unknown"
	textUnverifiable       = "unverifiable value: %s — %s"
	textUnverifiableValue  = "unverifiable value: %s (proposed value \"%s\") — %s"
	textUnverifiableAnswer = "unverifiable value: the model's answer could not be used"
	textIncompletePart     = "Automatic generation did not complete for this part (%s): to fill in manually."
	textIncomplete         = "Automatic generation did not complete (%s): to check and complete manually."
	textIncompleteTarget   = "Automatic generation did not complete for %s (%s): to check and complete manually."
)

// analystTexts writes what the engine tells the analyst in the language of the
// format (core.AnalystLanguager), from the English text; a text without
// translation stays in English.
type analystTexts struct {
	translations map[string]string
}

func analystTextsOf(format core.Format) analystTexts {
	if l, ok := format.(core.AnalystLanguager); ok && l.AnalystLanguage() == "fr" {
		return analystTexts{translations: frenchTexts}
	}
	return analystTexts{}
}

func (t analystTexts) text(english string, args ...any) string {
	s, ok := t.translations[english]
	if !ok {
		s = english
	}
	if len(args) == 0 {
		return s
	}
	return fmt.Sprintf(s, args...)
}

var frenchTexts = map[string]string{
	limitTurns:        "nombre maximum de tours atteint",
	limitToolCalls:    "nombre maximum d'appels d'outils atteint",
	limitInputTokens:  "volume maximum de données lues atteint",
	limitDuration:     "durée maximale atteinte",
	limitOutputTokens: "réponse du modèle coupée car trop longue",
	limitEmptyAnswer:  "réponse vide du modèle",
	limitStructured:   "réponse du modèle invalide après corrections",
	limitSchema:       "réponse du modèle illisible après corrections",

	textMissingField:       "Valeur manquante : le champ %s est obligatoire et n'a pas pu être rempli automatiquement",
	textMissingCode:        "Valeur manquante : %s. La génération n'a pas pu l'établir : saisissez la valeur, ou « %s » si elle est réellement inconnue.",
	textUnverifiable:       "Valeur non vérifiable : %s — %s",
	textUnverifiableValue:  "Valeur non vérifiable : %s (valeur proposée : « %s ») — %s",
	textUnverifiableAnswer: "Valeur non vérifiable : la réponse du modèle n'a pas pu être utilisée",
	textIncompletePart:     "La génération automatique n'est pas allée au bout pour cette partie (%s) : à remplir à la main.",
	textIncomplete:         "La génération automatique n'est pas allée au bout (%s) : à vérifier et compléter à la main.",
	textIncompleteTarget:   "La génération automatique n'est pas allée au bout pour %s (%s) : à vérifier et compléter à la main.",

	// Reasons (analyst_reason.go).
	genericAnalystReason: "valeur refusée par le format",
	"invalid path":       "chemin invalide",
	"path outside the part assigned to this task":                         "champ hors de la partie confiée à cette étape",
	"source without field":                                                "source sans champ",
	"the table and the identifier of the source object go together":       "la table et l'identifiant de l'objet source vont ensemble",
	"several possible source objects: the source object is not specified": "plusieurs objets sources possibles : l'objet source n'est pas précisé",
	"the source object is not specified":                                  "l'objet source n'est pas précisé",
	"the source object is not part of the selection":                      "l'objet source ne fait pas partie de la sélection",
	"the cited raw value does not match the one of the source object":     "la valeur citée ne correspond pas à celle de l'objet source",
	"the value does not match the one of the cited source":                "la valeur ne correspond pas à celle de la source citée",
	"the conversion from cents to euros is not justified":                 "la conversion de centimes en euros n'est pas justifiée",
	"the correspondence with the source value is not justified":           "la correspondance avec la valeur source n'est pas justifiée",
	"unreadable answer": "réponse illisible",
	"the list code must be written as is, not its label":            "il faut le code de la liste, pas son libellé",
	"field unknown to the format":                                   "champ inconnu du format",
	"no value at this path":                                         "aucune valeur à cet emplacement",
	"cannot clear the value of an item that does not exist yet":     "impossible d'effacer la valeur d'un élément qui n'existe pas encore",
	"identifier generated at export: no value to enter":             "identifiant généré à l'export : aucune valeur à saisir",
	"this path designates a group, not a field":                     "cet emplacement désigne un groupe, pas un champ",
	"the item does not exist":                                       "l'élément n'existe pas",
	"provisional key on a non-repeatable item":                      "clé provisoire sur un élément non répétable",
	"missing value origin":                                          "origine de la valeur manquante",
	"unknown value origin":                                          "origine de la valeur inconnue",
	"unknown confidence level":                                      "niveau de confiance inconnu",
	"reference to an item not created in the same answer":           "référence à un élément qui n'est pas créé dans la même réponse",
	"reference to an item of a type not allowed":                    "référence à un élément d'un type non autorisé",
	"reference to an item that does not exist":                      "référence à un élément qui n'existe pas",
	"field the AI cannot fill":                                      "champ que l'IA ne peut pas remplir",
	"a copied value must cite at least one source":                  "une valeur copiée doit citer au moins une source",
	"a judgment must be justified and come with a confidence level": "une appréciation doit être justifiée et accompagnée d'un niveau de confiance",
	"source outside the scope allowed for this field":               "source hors du périmètre autorisé pour ce champ",
	"this origin cannot write this field (organization setting)":    "champ réservé au réglage de l'organisation",
	"character not allowed":                                         "caractère non autorisé",
	"expected value: true or false":                                 "valeur attendue : true ou false",
	"invalid date (YYYY-MM-DD expected)":                            "date invalide (AAAA-MM-JJ attendu)",
	"integer expected":                                              "nombre entier attendu",
	"decimal number expected":                                       "nombre décimal attendu",
	"value does not match the expected format":                      "la valeur ne respecte pas le format attendu",
	"unreadable format pattern":                                     "règle de format illisible",
	"value too long or maximum number reached":                      "valeur trop longue ou nombre maximum atteint",
	"value too short or minimum number not reached":                 "valeur trop courte ou nombre minimum non atteint",
	"value too long":                                                "valeur trop longue",
	"value too short":                                               "valeur trop courte",
	"code not in the list":                                          "code absent de la liste",
	"code not in the list, to check":                                "code absent de la liste, à vérifier",
	"code not in the list, entered as free text, to check":          "code absent de la liste, saisi en texte libre, à vérifier",
	"code list not published, value not checked":                    "liste de codes non publiée, valeur non vérifiée",
	"required value":                                                "valeur obligatoire",
	"minimum number of items not reached":                           "nombre minimum d'éléments non atteint",
	"maximum number of items reached":                               "nombre maximum d'éléments atteint",
	"format rule not satisfied":                                     "règle du format non respectée",
	"unknown format rule":                                           "règle de format inconnue",
	textMaxLength:                                                   "valeur trop longue (%s %s au maximum)",
	textMinLength:                                                   "valeur trop courte (%s %s au minimum)",
	textMaxDecimals:                                                 "trop de décimales (%s au maximum)",
	textMaxItems:                                                    "nombre maximum d'éléments atteint (%s)",
	textMinItems:                                                    "nombre minimum d'éléments non atteint (%s)",
	"digits":                                                        "chiffres",
	"characters":                                                    "caractères",
}
