package core_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

func TestChoicesBehind(t *testing.T) {
	tx, acc, holder, loose := core.ObjectRef{Table: "tx", ObjectID: "1"}, core.ObjectRef{Table: "acc", ObjectID: "1"},
		core.ObjectRef{Table: "p", ObjectID: "1"}, core.ObjectRef{Table: "p", ObjectID: "2"}
	sc := core.StructuredContext{
		Selection:   []core.ObjectRef{tx, acc, holder, loose},
		AutoAdded:   map[core.ObjectRef]bool{acc: true, holder: true, loose: true},
		ReachedFrom: map[core.ObjectRef]core.ObjectRef{acc: tx, holder: acc, loose: {Table: "gone", ObjectID: "9"}},
	}
	assert.Equal(t, []core.ObjectRef{tx}, sc.ChoicesBehind(acc), "a direct parent of the analyst object")
	assert.Empty(t, sc.ChoicesBehind(holder), "reached from an auto-added object: not a direct neighbour of the analyst choice")
	assert.Empty(t, sc.ChoicesBehind(tx), "an analyst object has no choice behind it")
	assert.Empty(t, sc.ChoicesBehind(loose), "reached from an object that is not selected")
	assert.Empty(t, core.StructuredContext{}.ChoicesBehind(acc))
}
