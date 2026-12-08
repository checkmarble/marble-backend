package tracfin_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/usecases/sargen/engine"
)

// fill_person carries the declared persons and
// references block, and every tool of its list exists.

func fillPersonDoc() (doc *core.Document, pm, pp core.Path) {
	doc = core.NewDocument()
	pm = doc.AddItem("personnes.pm", "pm", core.ObjectRef{Table: "companies", ObjectID: "co-1"})
	pp = doc.AddItem("personnes.pp", "pp", core.ObjectRef{Table: "clients", ObjectID: "c-1"})
	return doc, pm, pp
}

func fillPersonSpecs(t *testing.T, f core.Format, doc *core.Document) []core.TaskSpec {
	t.Helper()
	specs := f.Plan(core.PlanState{JobKind: string(models.SarJobKindGenerate), Doc: doc, Done: planPlacementDone()})
	out := planWaveOf(specs, stepFillPerson)
	require.Len(t, out, 2, "one fill_person per person")
	return out
}

func TestPlan_FillPersonCarriesDeclaredPersonsBlock(t *testing.T) {
	f := planFormat(t)
	doc, pm, pp := fillPersonDoc()
	for _, s := range fillPersonSpecs(t, f, doc) {
		block, ok := s.Payload["declared_persons_and_references"]
		require.True(t, ok, "fill_person of %s has the declared_persons_and_references block", s.TargetPath)
		raw, err := json.Marshal(block)
		require.NoError(t, err)
		assert.Contains(t, string(raw), string(pm), "the block lists the declared company")
		assert.Contains(t, string(raw), string(pp), "the block lists the declared person")
	}
}

func TestPlan_FillPersonToolsExist(t *testing.T) {
	f := planFormat(t)
	doc, _, _ := fillPersonDoc()
	tc := core.ToolContext{Format: f, Doc: doc}
	available := map[string]bool{}
	for name := range engine.CommonTools(tc) {
		available[name] = true
	}
	for name := range f.Tools(tc) {
		available[name] = true
	}
	for _, s := range fillPersonSpecs(t, f, doc) {
		require.NotEmpty(t, s.ToolNames)
		for _, name := range s.ToolNames {
			assert.True(t, available[name], "fill_person of %s lists tool %q, which does not exist", s.TargetPath, name)
		}
	}
}

// The placement ends the job when it stops on a limit. The budget growth with
// the selection size is covered end to end in
// usecases/sargen/placement_generation_test.go.

func TestPlan_PlacementFailsTheJobOnLimit(t *testing.T) {
	f := planFormat(t)
	specs := f.Plan(core.PlanState{
		JobKind: string(models.SarJobKindGenerate), Doc: core.NewDocument(),
		Done: planDone(core.TaskSpec{Kind: stepUnderstanding}),
	})
	require.Len(t, specs, 1)
	require.Equal(t, stepPlacement, specs[0].Kind)
	assert.True(t, specs[0].FailJobOnLimit, "a placement ending on a limit must fail the job")
}
