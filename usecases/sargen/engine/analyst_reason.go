package engine

import (
	"fmt"
	"strings"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// The corrections sent back to the model, and the messages of the format core,
// are written for the model; the question shown to the analyst when the
// correction budget is spent carries a short plain reason instead. Two entry
// points:
//   - analystIssueReason maps a core issue by its stable code (and params), the
//     path to use whenever the issue itself is at hand;
//   - analystReason maps a correction string (checker errors and the English
//     messages of the core) by its fixed opening. A text that matches nothing
//     gets a generic phrase: the analyst never reads a correction meant for the
//     model.
var analystReasons = []struct{ prefix, text string }{
	{"invalid path", "invalid path"},
	{"path outside the part", "path outside the part assigned to this task"},
	{"source without field", "source without field"},
	{"table and object_id go together", "the table and the identifier of the source object go together"},
	{"the element has several source objects", "several possible source objects: the source object is not specified"},
	{"this element has no default source object", "the source object is not specified"},
	{"the source object ", "the source object is not part of the selection"},
	{"raw_value does not match", "the cited raw value does not match the one of the source object"},
	{"the value does not match the cited source value", "the value does not match the one of the cited source"},
	{"justify the conversion from cents", "the conversion from cents to euros is not justified"},
	{"justify the correspondence", "the correspondence with the source value is not justified"},
	{"the answer is not JSON", "unreadable answer"},
	{"write the code ", "the list code must be written as is, not its label"},
	// English messages of the core (see core/ISSUE_CODES.md).
	{"empty path", "invalid path"},
	{"unknown field in the format", "field unknown to the format"},
	{"no value at this path", "no value at this path"},
	{"cannot clear a value", "cannot clear the value of an item that does not exist yet"},
	{"this identifier is generated", "identifier generated at export: no value to enter"},
	{"this path designates a group", "this path designates a group, not a field"},
	{"the item ", "the item does not exist"},
	{"provisional key", "provisional key on a non-repeatable item"},
	{"the origin of the value", "missing value origin"},
	{"unknown origin", "unknown value origin"},
	{"unknown confidence", "unknown confidence level"},
	{"reference to an unknown item", "reference to an item not created in the same answer"},
	{"reference to an item of a type", "reference to an item of a type not allowed"},
	{"the reference targets a missing item", "reference to an item that does not exist"},
	{"this field cannot be filled by the AI", "field the AI cannot fill"},
	{"a copied value must cite", "a copied value must cite at least one source"},
	{"a judgment needs", "a judgment must be justified and come with a confidence level"},
	{"source outside the scope", "source outside the scope allowed for this field"},
	{"character not allowed", "character not allowed"},
	{"expected value: true or false", "expected value: true or false"},
	{"invalid date", "invalid date (YYYY-MM-DD expected)"},
	{"integer expected", "integer expected"},
	{"decimal number expected", "decimal number expected"},
	{"invalid value format", "value does not match the expected format"},
	{"unreadable format pattern", "unreadable format pattern"},
	{"at most ", "value too long or maximum number reached"},
	{"at least ", "value too short or minimum number not reached"},
	{"unknown code", "code not in the list"},
	{"unknown code list", "code not in the list"},
	{"not a code of ", "code not in the list, to check"},
	{"code list not published", "code list not published, value not checked"},
	{"required value", "required value"},
	{"rule not satisfied", "format rule not satisfied"},
	{"unknown rule kind", "unknown format rule"},
	{"unknown condition operator", "unknown format rule"},
}

// genericAnalystReason is the phrase for a refusal that cannot be told more
// precisely (an unknown code, a rule description).
const genericAnalystReason = "value refused by the format"

// analystIssueCodes gives the short analyst phrase of each issue code of the
// core (core/ISSUE_CODES.md); the ones with params are built by
// analystIssueReason.
var analystIssueCodes = map[string]string{
	core.CodeUnknownPath:          "invalid path",
	core.CodeUnknownItem:          "the item does not exist",
	core.CodeExportIDValue:        "identifier generated at export: no value to enter",
	core.CodeNotAField:            "this path designates a group, not a field",
	core.CodeBadChar:              "character not allowed",
	core.CodeBadBoolean:           "expected value: true or false",
	core.CodeBadDate:              "invalid date (YYYY-MM-DD expected)",
	core.CodeBadInteger:           "integer expected",
	core.CodeBadDecimal:           "decimal number expected",
	core.CodeMaxLength:            "value too long",
	core.CodeMinLength:            "value too short",
	core.CodePattern:              "value does not match the expected format",
	core.CodeBadPattern:           "unreadable format pattern",
	core.CodeUnknownCode:          "code not in the list",
	core.CodeFreeTextCode:         "code not in the list, entered as free text, to check",
	core.CodeCodeListUnavailable:  "code list not published, value not checked",
	core.CodeBadRef:               "reference to an item of a type not allowed",
	core.CodeDanglingRef:          "reference to an item that does not exist",
	core.CodeRequired:             "required value",
	core.CodeTooFewItems:          "minimum number of items not reached",
	core.CodeTooManyItems:         "maximum number of items reached",
	core.CodeUnknownRule:          "unknown format rule",
	core.CodeNotFound:             "no value at this path",
	core.CodeEmptyNewItem:         "cannot clear the value of an item that does not exist yet",
	core.CodeBadProvisionalKey:    "provisional key on a non-repeatable item",
	core.CodeOutOfScope:           "path outside the part assigned to this task",
	core.CodeMissingOrigin:        "missing value origin",
	core.CodeUnknownOrigin:        "unknown value origin",
	core.CodeBadConfidence:        "unknown confidence level",
	core.CodeNotWritableByLLM:     "field the AI cannot fill",
	core.CodeMissingSource:        "a copied value must cite at least one source",
	core.CodeMissingJustification: "a judgment must be justified and come with a confidence level",
	core.CodeSourceOutOfScope:     "source outside the scope allowed for this field",
	core.CodeOriginNotAllowed:     "this origin cannot write this field (organization setting)",
}

// analystIssueReason is the analyst reason of a core issue, from its code and
// params, never from its message. A rule issue (rule:<id>) is generic,
// the rule id is not shown; an unknown code gets the generic phrase.
func analystIssueReason(is core.Issue) string {
	if strings.HasPrefix(is.Code, "rule:") {
		return "format rule not satisfied"
	}
	fr, ok := analystIssueCodes[is.Code]
	if !ok {
		return genericAnalystReason
	}
	p := is.Params
	switch is.Code {
	case core.CodeMaxLength:
		if p["max"] != "" {
			return fmt.Sprintf("value too long (%s %s at most)", p["max"], unitName(p["unit"]))
		}
	case core.CodeMinLength:
		if p["min"] != "" {
			return fmt.Sprintf("value too short (%s %s at least)", p["min"], unitName(p["unit"]))
		}
	case core.CodeBadDecimal:
		if p["max_fraction_digits"] != "" {
			return fmt.Sprintf("too many decimals (%s at most)", p["max_fraction_digits"])
		}
	case core.CodeTooManyItems:
		if p["max"] != "" {
			return fmt.Sprintf("maximum number of items reached (%s)", p["max"])
		}
	case core.CodeTooFewItems:
		if p["min"] != "" {
			return fmt.Sprintf("minimum number of items not reached (%s)", p["min"])
		}
	}
	return fr
}

func unitName(unit string) string {
	if unit == "digits" {
		return "digits"
	}
	return "characters"
}

// refHint is appended to the correction of a reference error for the model.
const refHint = " (values that reference an element"

func analystReason(reason string) string {
	if i := strings.Index(reason, refHint); i >= 0 {
		reason = reason[:i]
	}
	for _, r := range analystReasons {
		if strings.HasPrefix(reason, r.prefix) {
			return r.text
		}
	}
	return genericAnalystReason
}
