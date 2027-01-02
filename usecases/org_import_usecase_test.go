package usecases

import (
	"testing"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/stretchr/testify/assert"
)

// The related link and the self link must be the deferred ones, whatever the order of the file:
// the account table cannot be created without its belongs_to link.
func TestBreakLinkCycles(t *testing.T) {
	tables := []dto.Table{
		{ID: "account", SemanticType: models.SemanticTypeAccount},
		{ID: "person", SemanticType: models.SemanticTypePerson},
	}
	links := []dto.LinkToSingle{
		{Id: "1", Name: "a_person_favorite_account", ChildTableId: "person", ParentTableId: "account"},
		{Id: "2", Name: "account_owner", ChildTableId: "account", ParentTableId: "person"},
		{Id: "3", Name: "person_referrer", ChildTableId: "person", ParentTableId: "person"},
	}
	linkTypes := map[string]models.LinkType{
		"1": models.LinkTypeRelated,
		"2": models.LinkTypeBelongsTo,
		"3": models.LinkTypeRelated,
	}

	kept, deferred := breakLinkCycles(tables, links, linkTypes)

	id := func(l dto.LinkToSingle) string { return l.Id }
	assert.Equal(t, []string{"2"}, pure_utils.Map(kept, id))
	assert.ElementsMatch(t, []string{"1", "3"}, pure_utils.Map(deferred, id))
}
