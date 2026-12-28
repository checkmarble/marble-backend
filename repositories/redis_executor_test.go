package repositories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestRedisExecutorWithOrgLeavesReceiverUntouched(t *testing.T) {
	receiver := (&RedisClient{}).NewExecutor(uuid.Nil)
	orgA := uuid.MustParse("00000000-0000-0000-0000-00000000000a")
	orgB := uuid.MustParse("00000000-0000-0000-0000-00000000000b")

	scopedA := receiver.WithOrg(orgA)
	scopedB := receiver.WithOrg(orgB)

	assert.Equal(t, uuid.Nil, receiver.orgId, "the receiver must keep its organization")
	assert.Equal(t, orgA, scopedA.orgId)
	assert.Equal(t, orgB, scopedB.orgId, "scoping one call must not change the other")
	assert.Equal(t, "00000000-0000-0000-0000-00000000000a:data-model:generation", scopedA.Key("data-model", "generation"))
	assert.Equal(t, "data-model:generation", receiver.Key("data-model", "generation"))
}
