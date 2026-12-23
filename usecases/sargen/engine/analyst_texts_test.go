package engine

import (
	"strings"
	"testing"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/stretchr/testify/assert"
)

// frenchFormat is a format whose analyst reads French.
type frenchFormat struct{ core.Format }

func (frenchFormat) AnalystLanguage() string { return "fr" }

// The texts of the engine follow the language of the format: every reason has
// its translation, params included.
func TestAnalystTexts_EveryReasonIsTranslated(t *testing.T) {
	french := analystTextsOf(frenchFormat{})
	for _, r := range analystReasons {
		assert.NotEqual(t, r.text, french.reason(r.prefix), "%q has no French text", r.text)
	}
	for code, text := range analystIssueCodes {
		assert.NotEqual(t, text, french.issueReason(core.Issue{Code: code}), "%s has no French text", code)
	}
	assert.Equal(t, "valeur refusée par le format", french.reason("something new"))
	for want, is := range map[string]core.Issue{
		"valeur trop longue (50 caractères au maximum)": {Code: core.CodeMaxLength, Params: map[string]string{"max": "50", "unit": "characters"}},
		"valeur trop courte (9 chiffres au minimum)":    {Code: core.CodeMinLength, Params: map[string]string{"min": "9", "unit": "digits"}},
		"trop de décimales (2 au maximum)":              {Code: core.CodeBadDecimal, Params: map[string]string{"max_fraction_digits": "2"}},
		"nombre maximum d'éléments atteint (5)":         {Code: core.CodeTooManyItems, Params: map[string]string{"max": "5"}},
		"nombre minimum d'éléments non atteint (1)":     {Code: core.CodeTooFewItems, Params: map[string]string{"min": "1"}},
		"règle du format non respectée":                 {Code: "rule:exclusive_x"},
	} {
		assert.Equal(t, want, french.issueReason(is))
	}
}

func TestAnalystTexts_EveryLimitAndQuestionIsTranslated(t *testing.T) {
	french := analystTextsOf(frenchFormat{})
	for _, text := range []string{
		limitTurns, limitToolCalls, limitInputTokens, limitDuration, limitOutputTokens,
		limitEmptyAnswer, limitStructured, limitSchema,
		textMissingField, textMissingCode, textUnverifiable, textUnverifiableValue,
		textUnverifiableAnswer, textIncompletePart, textIncomplete, textIncompleteTarget,
	} {
		assert.NotEqual(t, text, french.text(text), "%q has no French text", text)
		assert.Equal(t, strings.Count(text, "%s"), strings.Count(french.text(text), "%s"), text)
	}
}
