package tracfin_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// blockingUnder returns the blocking issues whose path is prefix or under it.
func blockingUnder(issues []core.Issue, prefix core.Path) []core.Issue {
	var out []core.Issue
	for _, is := range issues {
		if is.Blocks() && is.Path.HasPrefix(prefix) {
			out = append(out, is)
		}
	}
	return out
}

// A working transaction that Compute does not count
// (missing currency, missing amount) is a blocking issue on that transaction.

func TestValidate_TransactionWithoutCurrencyBlocks(t *testing.T) {
	f := compFormat(t)
	doc := core.NewDocument()
	b := compBase("100", "2026-03-01")
	b.devise = ""
	b.emetteurLibre, b.beneficiaireLibre = "A", "B"
	tx := addCompTx(doc, b)

	assert.NotEmpty(t, blockingUnder(f.Validate(doc), tx),
		"a transaction without currency is not counted: it must block the export")
}

func TestValidate_TransactionWithoutAmountBlocks(t *testing.T) {
	f := compFormat(t)
	doc := core.NewDocument()
	b := compBase("", "2026-03-01")
	b.emetteurLibre, b.beneficiaireLibre = "A", "B"
	tx := addCompTx(doc, b)

	assert.NotEmpty(t, blockingUnder(f.Validate(doc), tx),
		"a transaction without amount is not counted: it must block the export")
}

// Guard: the deliberate foreign-currency exclusion keeps its single blocking
// issue (montant_hors_euro) and gains no second one from the uncounted rule.
func TestValidate_ForeignCurrencyTransactionBlocksOnlyOnce(t *testing.T) {
	f := compFormat(t)
	doc := core.NewDocument()
	b := compBase("100", "2026-03-01")
	b.devise = "USD"
	b.emetteurLibre, b.beneficiaireLibre = "A", "B"
	tx := addCompTx(doc, b)

	blocking := blockingUnder(f.Validate(doc), tx)
	require.Len(t, blocking, 1, "only the foreign-currency rule blocks")
	assert.Equal(t, "montant_hors_euro", blocking[0].Code)
}

// All transactions without currency: nothing is computed, and the export must
// be refused by a blocking issue on the transactions or the operations.
func TestValidate_NoCountableTransactionBlocksExport(t *testing.T) {
	f := compFormat(t)
	doc := core.NewDocument()
	for _, amount := range []string{"100", "200"} {
		b := compBase(amount, "2026-03-01")
		b.devise = ""
		b.emetteurLibre, b.beneficiaireLibre = "A", "B"
		addCompTx(doc, b)
	}
	_, _ = core.ComputeInto(f, doc)
	require.Empty(t, doc.ItemKeys("operations.operation"), "no transaction is counted")

	var workOrOps []core.Issue
	for _, is := range f.Validate(doc) {
		if is.Blocks() && (is.Path.HasPrefix("work") || is.Path.HasPrefix("operations")) {
			workOrOps = append(workOrOps, is)
		}
	}
	assert.NotEmpty(t, workOrOps, "transactions were selected but none is counted: the export must be refused")
}
