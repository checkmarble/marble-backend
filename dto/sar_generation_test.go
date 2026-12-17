package dto

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSarDocumentUpdateInput_PatchFields(t *testing.T) {
	fileID := uuid.New()

	t.Run("omitted fields stay unset", func(t *testing.T) {
		raw := `{"case_file_id":"` + fileID.String() + `","selected":true,"delivery_mode":"listed_only"}`
		var in SarDocumentUpdateInput
		require.NoError(t, json.Unmarshal([]byte(raw), &in))

		assert.Equal(t, fileID, in.CaseFileId)
		require.NotNil(t, in.Selected)
		assert.True(t, *in.Selected)
		assert.True(t, in.DeliveryMode.Set)
		require.True(t, in.DeliveryMode.Valid)
		assert.Equal(t, "listed_only", in.DeliveryMode.Value())
		assert.False(t, in.AttachmentType.Set)
		assert.False(t, in.Label.Set)
		assert.False(t, in.IdentityDetails.Set)
	})

	t.Run("explicit null marks field as set with nil value", func(t *testing.T) {
		raw := `{"case_file_id":"` + fileID.String() + `","selected":false,"attachment_type":null,"label":null,"identity_details":null}`
		var in SarDocumentUpdateInput
		require.NoError(t, json.Unmarshal([]byte(raw), &in))

		require.NotNil(t, in.Selected)
		assert.False(t, *in.Selected)
		assert.True(t, in.AttachmentType.Set)
		assert.False(t, in.AttachmentType.Valid)
		assert.True(t, in.Label.Set)
		assert.False(t, in.Label.Valid)
		assert.True(t, in.IdentityDetails.Set)
		assert.False(t, in.IdentityDetails.Valid)

		updates := AdaptSarDocumentUpdates([]SarDocumentUpdateInput{in})
		require.Len(t, updates, 1)
		assert.False(t, updates[0].Selected)
		assert.True(t, updates[0].AttachmentTypeSet)
		assert.Nil(t, updates[0].AttachmentType)
		assert.True(t, updates[0].LabelSet)
		assert.Nil(t, updates[0].Label)
		assert.True(t, updates[0].IdentityDetailsSet)
		assert.Nil(t, updates[0].IdentityDetails)
	})
}
