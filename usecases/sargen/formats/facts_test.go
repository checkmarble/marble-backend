package formats_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/usecases/sargen/formats"
)

func walkFacts(n *core.Node, visit func(*core.Node)) {
	for _, c := range n.Children {
		visit(c)
		walkFacts(c, visit)
	}
}

// Every node of every format has a fact of the catalogue, and every fact of
// the catalogue is used by at least one format (no dead label).
func TestFacts_CatalogueMatchesTheFormats(t *testing.T) {
	usedGroups, usedFields := map[string]bool{}, map[string]bool{}
	for _, f := range formats.List() {
		walkFacts(f.Spec().Root, func(n *core.Node) {
			if n.ExportID {
				assert.Empty(t, n.Fact, "%s %s: an export id has no fact", f.Key(), n.Template)
				return
			}
			if !assert.NotEmpty(t, n.Fact, "%s %s: no fact", f.Key(), n.Template) {
				return
			}
			_, ok := core.FactLabel(n)
			assert.True(t, ok, "%s %s: fact %q is not in the catalogue", f.Key(), n.Template, n.Fact)
			if n.Kind == core.NodeGroup {
				usedGroups[n.Fact] = true
			} else {
				usedFields[n.Fact] = true
			}
		})
	}
	for k := range core.GroupFacts {
		assert.True(t, usedGroups[k], "group fact %q is used by no format", k)
	}
	for k := range core.FieldFacts {
		assert.True(t, usedFields[k], "field fact %q is used by no format", k)
	}
}
