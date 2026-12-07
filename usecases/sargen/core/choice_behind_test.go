package core_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

func TestChoiceBehind(t *testing.T) {
	tx, acc, holder, loose := core.ObjectRef{Table: "tx", ObjectID: "1"}, core.ObjectRef{Table: "acc", ObjectID: "1"},
		core.ObjectRef{Table: "p", ObjectID: "1"}, core.ObjectRef{Table: "p", ObjectID: "2"}
	sc := core.StructuredContext{
		Selection:   []core.ObjectRef{tx, acc, holder, loose},
		AutoAdded:   map[core.ObjectRef]bool{acc: true, holder: true, loose: true},
		ReachedFrom: map[core.ObjectRef]core.ObjectRef{acc: tx, holder: acc, loose: {Table: "gone", ObjectID: "9"}},
	}
	got, ok := sc.ChoiceBehind(acc)
	assert.True(t, ok, "a direct parent of the analyst object")
	assert.Equal(t, tx, got)

	_, ok = sc.ChoiceBehind(holder)
	assert.False(t, ok, "reached from an auto-added object: not a direct neighbour of the analyst choice")
	_, ok = sc.ChoiceBehind(tx)
	assert.False(t, ok, "an analyst object has no choice behind it")
	_, ok = sc.ChoiceBehind(loose)
	assert.False(t, ok, "reached from an object that is not selected")
	_, ok = core.StructuredContext{}.ChoiceBehind(acc)
	assert.False(t, ok)
}
