package sargen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

func seedCaseFile(t *testing.T, f *fakes, caseId uuid.UUID, name, contentType string, body []byte) uuid.UUID {
	t.Helper()
	id := uuid.New()
	ref := fmt.Sprintf("%s/%s/%s", f.OrgId, caseId, id)
	f.CaseFiles.Add(models.CaseFile{
		Id:            id.String(),
		CaseId:        caseId.String(),
		CreatedAt:     f.Clock.Now(),
		BucketName:    "mem://bucket",
		FileReference: ref,
		FileName:      name,
	})
	if body != nil {
		f.Blobs.Put(ref, body, contentType)
	}
	return id
}

func TestDocuments_ListAndConstraints(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	pdfId := seedCaseFile(t, f, f.CaseId, "passport.pdf", "application/pdf", []byte("pdf-bytes"))
	txtId := seedCaseFile(t, f, f.CaseId, "notes.txt", "", nil)

	docs, err := uc.ListDocuments(f.Ctx, st.Declaration.Id)
	require.NoError(t, err)
	assert.Equal(t, st.Declaration.Version, docs.Version)
	assert.False(t, docs.Frozen)
	assert.False(t, docs.ExportInvalidated)
	assert.Equal(t, []models.SarDocumentDeliveryMode{models.SarDeliveryModeListedOnly}, docs.DeliveryModes)
	assert.Equal(t, []string{"application/pdf"}, docs.Constraints.AllowedMimeTypes)
	require.NotNil(t, docs.Constraints.MaxCount)
	assert.Equal(t, 15, *docs.Constraints.MaxCount)
	require.NotNil(t, docs.Constraints.LabelMaxLength)
	assert.Equal(t, 30, *docs.Constraints.LabelMaxLength)
	assert.Equal(t, []string{"TA2", "TA3", "TA5"}, docs.Constraints.IdentityTypeCodes)
	require.NotNil(t, docs.Constraints.TypeCodeList)
	assert.Equal(t, "liste_ref_piece_jointe.csv", docs.Constraints.TypeCodeList.Name)
	require.Len(t, docs.Documents, 2)

	byId := map[uuid.UUID]core.DeclarationDocumentView{}
	for _, d := range docs.Documents {
		byId[d.CaseFileId] = d
	}
	assert.Equal(t, "application/pdf", byId[pdfId].MimeType)
	assert.Nil(t, byId[pdfId].Size, "unselected files do not trigger blob metadata lookups")
	assert.False(t, byId[pdfId].Selected)
	assert.Equal(t, "text/plain", byId[txtId].MimeType)
	assert.Nil(t, byId[txtId].Size)
}

func TestDocuments_SelectUpdateDeselectAndExportInvalidation(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	fileId := seedCaseFile(t, f, f.CaseId, "id-card.pdf", "application/pdf", []byte("identity-scan"))

	// Export before linking documents.
	exp1, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err)
	assert.Empty(t, exp1.Documents)
	require.Len(t, exp1.Artifacts, 1)
	assert.Equal(t, models.SarExportArtifactXML, exp1.Artifacts[0].Kind)
	require.NotNil(t, exp1.Artifacts[0].Size)
	assert.Greater(t, *exp1.Artifacts[0].Size, int64(0))
	require.NotNil(t, exp1.Artifacts[0].DownloadPath)
	assert.Contains(t, *exp1.Artifacts[0].DownloadPath, exp1.Id.String())

	// Select the file: bumps version and invalidates previous export.
	sarAfter, docsAfter, err := uc.UpdateDocuments(f.Ctx, d.Id, d.Version, []core.DocumentUpdate{{
		CaseFileId: fileId,
		Selected:   true,
	}})
	require.NoError(t, err)
	assert.Equal(t, d.Version+1, sarAfter.Declaration.Version)
	assert.Equal(t, 1, sarAfter.LinkedDocumentsCount)
	assert.Equal(t, sarAfter.Declaration.Version, docsAfter.Version)
	assert.True(t, docsAfter.ExportInvalidated)
	require.Len(t, docsAfter.Documents, 1)
	assert.True(t, docsAfter.Documents[0].Selected)
	require.NotNil(t, docsAfter.Documents[0].DeliveryMode)
	assert.Equal(t, models.SarDeliveryModeListedOnly, *docsAfter.Documents[0].DeliveryMode)

	// No-op update does not bump version.
	sarNoop, _, err := uc.UpdateDocuments(f.Ctx, d.Id, sarAfter.Declaration.Version, []core.DocumentUpdate{{
		CaseFileId: fileId,
		Selected:   true,
	}})
	require.NoError(t, err)
	assert.Equal(t, sarAfter.Declaration.Version, sarNoop.Declaration.Version)

	// Update attachment type TA2 with identity details and label.
	attType := "TA2"
	label := "Client CNI"
	sarMeta, docsMeta, err := uc.UpdateDocuments(f.Ctx, d.Id, sarAfter.Declaration.Version, []core.DocumentUpdate{{
		CaseFileId:         fileId,
		Selected:           true,
		AttachmentTypeSet:  true,
		AttachmentType:     &attType,
		LabelSet:           true,
		Label:              &label,
		IdentityDetailsSet: true,
		IdentityDetails: &models.SarDocumentIdentityDetails{
			DocumentNumber:   utils.Ptr("CNI-12345"),
			IssuingAuthority: utils.Ptr("Prefecture de Paris"),
			IssuingCountry:   utils.Ptr("FR"),
			IssueDate:        utils.Ptr("2020-01-15"),
			ExpiryDate:       utils.Ptr("2030-01-14"),
		},
	}})
	require.NoError(t, err)
	assert.Equal(t, sarAfter.Declaration.Version+1, sarMeta.Declaration.Version)
	require.NotNil(t, docsMeta.Documents[0].AttachmentType)
	assert.Equal(t, "TA2", *docsMeta.Documents[0].AttachmentType)
	require.NotNil(t, docsMeta.Documents[0].Label)
	assert.Equal(t, "Client CNI", *docsMeta.Documents[0].Label)
	require.NotNil(t, docsMeta.Documents[0].IdentityDetails)
	assert.Equal(t, "CNI-12345", *docsMeta.Documents[0].IdentityDetails.DocumentNumber)

	// Fresh export snapshots linked documents and clears export_invalidated.
	exp2, err := uc.Export(f.Ctx, d.Id, sarMeta.Declaration.Version)
	require.NoError(t, err)
	require.Len(t, exp2.Documents, 1)
	assert.Equal(t, fileId, exp2.Documents[0].CaseFileId)
	assert.Equal(t, "id-card.pdf", exp2.Documents[0].FileName)
	assert.Equal(t, "TA2", *exp2.Documents[0].AttachmentType)
	assert.Equal(t, "Client CNI", *exp2.Documents[0].Label)

	docsFresh, err := uc.ListDocuments(f.Ctx, d.Id)
	require.NoError(t, err)
	assert.False(t, docsFresh.ExportInvalidated)

	// Deselecting bumps version and invalidates exp2 again.
	sarDeselect, docsDeselect, err := uc.UpdateDocuments(f.Ctx, d.Id, sarMeta.Declaration.Version, []core.DocumentUpdate{{
		CaseFileId: fileId,
		Selected:   false,
	}})
	require.NoError(t, err)
	assert.Equal(t, 0, sarDeselect.LinkedDocumentsCount)
	assert.Equal(t, sarMeta.Declaration.Version+1, sarDeselect.Declaration.Version)
	assert.True(t, docsDeselect.ExportInvalidated)
}

func TestDocuments_ValidationAndGuards(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	fileId := seedCaseFile(t, f, f.CaseId, "doc.pdf", "application/pdf", []byte("abc"))
	otherCaseFileId := seedCaseFile(t, f, f.SiblingCaseId, "other.pdf", "application/pdf", []byte("xyz"))

	t.Run("rejects file from another case", func(t *testing.T) {
		_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.DocumentUpdate{{
			CaseFileId: otherCaseFileId,
			Selected:   true,
		}})
		requireSarCode(t, err, models.SarCodeDocumentsInvalid)
	})

	t.Run("rejects TA2 without identity document number", func(t *testing.T) {
		attType := "TA2"
		_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.DocumentUpdate{{
			CaseFileId:        fileId,
			Selected:          true,
			AttachmentTypeSet: true,
			AttachmentType:    &attType,
		}})
		requireSarCode(t, err, models.SarCodeDocumentsInvalid)
	})

	t.Run("rejects label over 30 chars", func(t *testing.T) {
		longLabel := strings.Repeat("a", 31)
		_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.DocumentUpdate{{
			CaseFileId: fileId,
			Selected:   true,
			LabelSet:   true,
			Label:      &longLabel,
		}})
		requireSarCode(t, err, models.SarCodeDocumentsInvalid)
	})

	t.Run("rejects unknown attachment type code", func(t *testing.T) {
		badCode := "UNKNOWN"
		_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.DocumentUpdate{{
			CaseFileId:        fileId,
			Selected:          true,
			AttachmentTypeSet: true,
			AttachmentType:    &badCode,
		}})
		requireSarCode(t, err, models.SarCodeDocumentsInvalid)
	})

	t.Run("rejects unsupported delivery mode", func(t *testing.T) {
		for _, badMode := range []models.SarDocumentDeliveryMode{models.SarDeliveryModeZipPackage, models.SarDeliveryModeEmbeddedXML} {
			_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.DocumentUpdate{{
				CaseFileId:      fileId,
				Selected:        true,
				DeliveryModeSet: true,
				DeliveryMode:    &badMode,
			}})
			requireSarCode(t, err, models.SarCodeDocumentsInvalid)
		}
	})

	t.Run("rejects unsupported MIME type", func(t *testing.T) {
		txtId := seedCaseFile(t, f, f.CaseId, "notes.txt", "text/plain", []byte("hello"))
		_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.DocumentUpdate{{
			CaseFileId: txtId,
			Selected:   true,
		}})
		requireSarCode(t, err, models.SarCodeDocumentsInvalid)
	})

	t.Run("rejects missing blob size instead of bypassing size limits", func(t *testing.T) {
		missingBlobId := seedCaseFile(t, f, f.CaseId, "missing.pdf", "application/pdf", nil)
		_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.DocumentUpdate{{
			CaseFileId: missingBlobId,
			Selected:   true,
		}})
		requireSarCode(t, err, models.SarCodeDocumentsInvalid)
	})

	t.Run("rejects invalid identity date", func(t *testing.T) {
		attType := "TA3"
		_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.DocumentUpdate{{
			CaseFileId:         fileId,
			Selected:           true,
			AttachmentTypeSet:  true,
			AttachmentType:     &attType,
			IdentityDetailsSet: true,
			IdentityDetails: &models.SarDocumentIdentityDetails{
				DocumentNumber: utils.Ptr("PP-1"),
				ExpiryDate:     utils.Ptr("31/12/2030"),
			},
		}})
		requireSarCode(t, err, models.SarCodeDocumentsInvalid)
	})

	t.Run("rejects exceeding max_count of 15", func(t *testing.T) {
		var updates []core.DocumentUpdate
		for i := 0; i < 16; i++ {
			id := seedCaseFile(t, f, f.CaseId, fmt.Sprintf("f-%d.pdf", i), "application/pdf", []byte("x"))
			updates = append(updates, core.DocumentUpdate{CaseFileId: id, Selected: true})
		}
		_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, updates)
		requireSarCode(t, err, models.SarCodeDocumentsInvalid)
	})

	t.Run("rejects stale version", func(t *testing.T) {
		_, _, err := uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version+1, []core.DocumentUpdate{{
			CaseFileId: fileId, Selected: true,
		}})
		require.ErrorIs(t, err, models.ErrSarVersionConflict)
	})

	t.Run("rejects outside pending with sar_locked and marks list frozen", func(t *testing.T) {
		_, err := uc.Transition(f.Ctx, st.Declaration.Id, st.Declaration.Version, models.SarActionSendForReview, "")
		require.NoError(t, err)

		docs, err := uc.ListDocuments(f.Ctx, st.Declaration.Id)
		require.NoError(t, err)
		assert.True(t, docs.Frozen)

		_, _, err = uc.UpdateDocuments(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.DocumentUpdate{{
			CaseFileId: fileId, Selected: true,
		}})
		requireSarCode(t, err, models.SarCodeLocked)
	})
}
