package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// Every Code constant of the core has an analyst phrase.
func TestAnalystIssueReason_EveryCoreCodeIsMapped(t *testing.T) {
	fset := token.NewFileSet()
	var codes []string
	for _, f := range []string{"../core/validate.go", "../core/apply.go"} {
		file, err := parser.ParseFile(fset, f, nil, 0)
		require.NoError(t, err)
		for _, d := range file.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, sp := range gd.Specs {
				vs := sp.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if !strings.HasPrefix(name.Name, "Code") {
						continue
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					require.True(t, ok, name.Name)
					codes = append(codes, strings.Trim(lit.Value, `"`))
				}
			}
		}
	}
	require.NotEmpty(t, codes)
	for _, code := range codes {
		phrase := analystTexts{}.issueReason(core.Issue{Code: code})
		assert.NotEmpty(t, phrase, code)
		assert.NotEqual(t, genericAnalystReason, phrase, "code %s has no analyst phrase", code)
	}
}

func TestAnalystIssueReason_ParamsRuleAndUnknown(t *testing.T) {
	cases := []struct {
		is   core.Issue
		want string
	}{
		{core.Issue{Code: core.CodeMaxLength, Params: map[string]string{"max": "50", "unit": "characters"}}, "value too long (50 characters at most)"},
		{core.Issue{Code: core.CodeMaxLength, Params: map[string]string{"max": "9", "unit": "digits"}}, "value too long (9 digits at most)"},
		{core.Issue{Code: core.CodeTooManyItems, Params: map[string]string{"max": "5"}}, "maximum number of items reached (5)"},
		{core.Issue{Code: core.CodeUnknownCode}, "code not in the list"},
		{core.Issue{Code: "rule:exclusive_x", Message: "English description"}, "format rule not satisfied"},
		{core.Issue{Code: "something_new"}, "value refused by the format"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, analystTexts{}.issueReason(c.is), c.is.Code)
	}
}

// A correction built from a core issue keeps its analyst reason: the issue
// message never reaches the question.
func TestUnverifiable_UsesTheAnalystReasonOfTheIssue(t *testing.T) {
	tc := agentToolContext(t)
	spec := core.TaskSpec{Kind: "fill", PromptPath: "prompts/fill.md"}
	run := &agentRun{
		tc: tc, spec: spec, mode: modeFills, tr: newTrace("", ""),
		chk: newChecker(tc, spec, tc.TaskId, []core.Path{agentPersonPath}),
	}
	corr := "fills[0] " + agNomPath + " : The estimated birth date is filled only when the precise birth date is absent."
	run.reasons = map[string]string{corr: analystTextsOf(tc.Format).issueReason(core.Issue{Code: "rule:x", RuleID: "x"})}

	qs := run.unverifiableFromErrors([]string{corr})
	require.Len(t, qs, 1)
	assert.Equal(t, "Valeur non vérifiable : "+agNomPath+" — règle du format non respectée", qs[0].Text)
}
