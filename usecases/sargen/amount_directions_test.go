package sargen

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

const amountTotal = core.Path("operations.montantTotal")

func requireIncompleteTotal(t *testing.T, uc *Usecase, f *fakes, d models.SarDeclaration) core.Issue {
	t.Helper()
	_, err := uc.Export(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version)
	var ie *IssuesError
	require.ErrorAs(t, err, &ie)
	require.Len(t, ie.SarIssues(), 1)
	require.Equal(t, "transactions_sans_sens", ie.SarIssues()[0].Code)
	require.Equal(t, amountTotal, ie.SarIssues()[0].Path)
	return ie.SarIssues()[0]
}

// A total computed from the only transactions whose direction is known leaves
// the others out: the export waits until the analyst says what to do of them.
func TestExport_TotalLeavingTransactionsOutNeedsTheAnalyst(t *testing.T) {
	for name, settle := range map[string]func(*Usecase, *fakes, models.SarDeclaration, []core.Path) error{
		"the total is confirmed": func(uc *Usecase, f *fakes, d models.SarDeclaration, _ []core.Path) error {
			_, err := uc.MarkReviewed(f.Ctx, d.Id, d.Version, []core.Path{amountTotal})
			return err
		},
		"the total is corrected": func(uc *Usecase, f *fakes, d models.SarDeclaration, _ []core.Path) error {
			_, err := uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: amountTotal, Value: "20050"}})
			return err
		},
		"the directions are set": func(uc *Usecase, f *fakes, d models.SarDeclaration, txs []core.Path) error {
			_, err := uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{
				{Path: txs[0].Child("sens"), Value: "credit"}, {Path: txs[1].Child("sens"), Value: "credit"},
			})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			uc, f := newTestUsecase(t)
			d := seedValidDeclaration(t, uc, f)
			txs := seedTransactions(t, uc, f, d, map[string]string{"montant": "10000"}, map[string]string{"montant": "10000"},
				map[string]string{"montant": "50", "sens": "credit"})
			issue := requireIncompleteTotal(t, uc, f, d)
			assert.Equal(t, map[string]string{"count": "2", "amount": "20000"}, issue.Params)

			require.NoError(t, settle(uc, f, f.Repo.Declarations[d.Id], txs))
			_, err := uc.Export(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version)
			require.NoError(t, err)
		})
	}
}

// What the analyst said of the total holds for the transactions it was said of.
func TestExport_AnotherTransactionWithoutDirectionReopensTheTotal(t *testing.T) {
	for name, value := range map[string]string{"confirmed": "", "corrected": "10050"} {
		t.Run(name, func(t *testing.T) {
			uc, f := newTestUsecase(t)
			d := seedValidDeclaration(t, uc, f)
			txs := seedTransactions(t, uc, f, d, map[string]string{"montant": "10000"}, map[string]string{"montant": "7", "devise": "USD"},
				map[string]string{"montant": "50", "sens": "credit"})
			edit := func(fill core.Fill) {
				_, err := uc.UpdateFields(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version, []core.Fill{fill})
				require.NoError(t, err)
			}
			if value == "" {
				_, err := uc.MarkReviewed(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version, []core.Path{amountTotal})
				require.NoError(t, err)
			} else {
				edit(core.Fill{Path: amountTotal, Value: value})
			}
			edit(core.Fill{Path: txs[2].Child("date"), Value: "2026-03-02"}) // unrelated: what was said stays
			total := decodeDoc(t, f.Repo.Declarations[d.Id].Document).Values[amountTotal]
			require.True(t, total.Reviewed || total.Origin == core.OriginManual)

			edit(core.Fill{Path: txs[1].Child("devise"), Value: "EUR"}) // now counted, its direction unknown
			assert.Equal(t, "2", requireIncompleteTotal(t, uc, f, d).Params["count"])
		})
	}
}

// Nor does it hold once what the total leaves out has changed, though the total
// and the transactions it was computed from are the same.
func TestExport_ChangingWhatTheTotalLeavesOutReopensIt(t *testing.T) {
	edits := map[string]func(txs []core.Path) map[core.Path]string{
		"the amount left out": func(txs []core.Path) map[core.Path]string {
			return map[core.Path]string{txs[0].Child("montant"): "500000"}
		},
		"the transaction left out": func(txs []core.Path) map[core.Path]string {
			return map[core.Path]string{txs[0].Child("sens"): "credit", txs[1].Child("sens"): ""}
		},
	}
	for name, edit := range edits {
		for said, value := range map[string]string{"confirmed": "", "corrected": "100"} {
			t.Run(name+", "+said, func(t *testing.T) {
				uc, f, d, txs := generatedWith(t, map[string]string{"montant": "50"}, map[string]string{"montant": "50", "sens": "credit"})
				if value == "" {
					_, err := uc.MarkReviewed(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version, []core.Path{amountTotal})
					require.NoError(t, err)
				} else {
					editFields(t, uc, f, d, map[core.Path]string{amountTotal: value})
				}
				editFields(t, uc, f, d, map[core.Path]string{txs[0].Child("montant"): "50.00"}) // the same amount: what was said stays
				_, err := uc.Export(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version)
				require.NoError(t, err)

				editFields(t, uc, f, d, edit(txs))
				requireIncompleteTotal(t, uc, f, d)
			})
		}
	}
}
