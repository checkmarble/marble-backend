package sargen

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

func markDeclarationFiled(t *testing.T, f *fakes, id uuid.UUID, receiptRef string) {
	t.Helper()
	d, ok := f.Repo.Declarations[id]
	require.True(t, ok)
	d.Status = models.SarStatusFiled
	ack := models.SarAcknowledgment{Id: uuid.New(), DeclarationId: id, FileName: "ar.pdf", Size: 3}
	f.Repo.Acknowledgments[ack.Id] = ack
	d.Filing = &models.SarFiling{
		ExportId:         uuid.New(),
		ReceiptReference: receiptRef,
		FiledAt:          f.Clock.Now().UTC().Truncate(24 * time.Hour),
		RecordedAt:       f.Clock.Now(),
		AcknowledgmentId: &ack.Id,
	}
	f.Repo.Declarations[id] = d
	f.Repo.Transitions = append(f.Repo.Transitions, models.SarDeclarationTransition{
		Id:            uuid.New(),
		DeclarationId: id,
		Action:        models.SarActionFile,
		FromStatus:    models.SarStatusInReview,
		ToStatus:      models.SarStatusFiled,
		CreatedAt:     f.Clock.Now(),
	})
}

func TestComplement_AllowedActionAndPreFilledCreation(t *testing.T) {
	uc, f := newTestUsecase(t)
	useActionsSection(t, uc)
	src := seedValidDeclaration(t, uc, f)
	fileId := seedCaseFile(t, f, f.CaseId, "evidence.pdf", "application/pdf", []byte("pdf"))

	// Add structured context and a linked document to the source SAR before filing.
	st, err := uc.UpdateStructuredContext(f.Ctx, src.Id, src.Version,
		models.SarContextSectionActions, utils.Ptr("Blocked outgoing transfer."), nil)
	require.NoError(t, err)
	st, _, err = uc.UpdateDocuments(f.Ctx, src.Id, st.Declaration.Version, []core.DocumentUpdate{{
		CaseFileId: fileId,
		Selected:   true,
	}})
	require.NoError(t, err)

	// Seed a selection exclusion on the source SAR so we verify it is copied too.
	require.NoError(t, f.Selection.AddSarSelectionExclusions(f.Ctx, nil, src.Id, []models.CaseEntityRef{
		{TableName: "accounts", ObjectId: "acc-excluded"},
	}))

	markDeclarationFiled(t, f, src.Id, "TRACFIN-2026-00042")

	// Filed SAR exposes draft_complement when no current SAR exists.
	filedState, err := uc.GetDeclaration(f.Ctx, src.Id)
	require.NoError(t, err)
	assert.Contains(t, filedState.AllowedActions, models.SarActionDraftComplement)

	// Create complement: pre-fills document, analysis/structured_context, exclusions and linked documents.
	comp, err := uc.CreateDeclarationWithComplement(f.Ctx, f.CaseId, tracfinFormatKey, &src.Id)
	require.NoError(t, err)
	assert.NotEqual(t, src.Id, comp.Declaration.Id)
	assert.Equal(t, models.SarStatusPending, comp.Declaration.Status)
	require.NotNil(t, comp.Declaration.ComplementOf)
	assert.Equal(t, src.Id, *comp.Declaration.ComplementOf)
	require.NotNil(t, comp.Declaration.ComplementOfReceiptReference)
	assert.Equal(t, "TRACFIN-2026-00042", *comp.Declaration.ComplementOfReceiptReference)
	assert.Equal(t, "Blocked outgoing transfer.", comp.StructuredContext.Actions.Text)
	assert.Equal(t, 1, comp.LinkedDocumentsCount)
	assert.Equal(t, filedState.Doc.Values[core.Path("declarant.coordonnees.nom")].Value,
		comp.Doc.Values[core.Path("declarant.coordonnees.nom")].Value)
	copiedExclusions, err := f.Selection.ListSarSelectionExclusions(f.Ctx, nil, comp.Declaration.Id)
	require.NoError(t, err)
	assert.Equal(t, []models.CaseEntityRef{{TableName: "accounts", ObjectId: "acc-excluded"}}, copiedExclusions)

	// Exporting a complement SAR is blocked on TRACFIN 1.4.0 until context.general.complement is supported.
	_, err = uc.Export(f.Ctx, comp.Declaration.Id, comp.Declaration.Version)
	requireSarCode(t, err, models.SarCodeExportBlocked)

	// While a current complement SAR exists, the source Filed SAR no longer offers draft_complement.
	filedAfter, err := uc.GetDeclaration(f.Ctx, src.Id)
	require.NoError(t, err)
	assert.NotContains(t, filedAfter.AllowedActions, models.SarActionDraftComplement)
	assert.Equal(t, models.SarStatusFiled, filedAfter.Declaration.Status, "original Filed SAR stays untouched")

	// A second complement is refused by the single current SAR rule.
	_, err = uc.CreateDeclarationWithComplement(f.Ctx, f.CaseId, tracfinFormatKey, &src.Id)
	requireSarCode(t, err, models.SarCodeCurrentExists)
}

func TestComplement_Guards(t *testing.T) {
	uc, f := newTestUsecase(t)
	pending := createFresh(t, uc, f)

	t.Run("rejects non-filed source SAR", func(t *testing.T) {
		_, err := uc.CreateDeclarationWithComplement(f.Ctx, f.CaseId, tracfinFormatKey, &pending.Declaration.Id)
		requireSarCode(t, err, models.SarCodeTransitionNotAllowed)
	})

	t.Run("rejects source SAR from another case", func(t *testing.T) {
		sibling, err := uc.CreateDeclaration(f.Ctx, f.SiblingCaseId, tracfinFormatKey)
		require.NoError(t, err)
		markDeclarationFiled(t, f, sibling.Declaration.Id, "REF-SIBLING")

		// Cancel current SAR on main case so single-current rule isn't the blocker.
		_, err = uc.Transition(f.Ctx, pending.Declaration.Id, pending.Declaration.Version, models.SarActionCancel, "cleanup")
		require.NoError(t, err)

		_, err = uc.CreateDeclarationWithComplement(f.Ctx, f.CaseId, tracfinFormatKey, &sibling.Declaration.Id)
		requireSarCode(t, err, models.SarCodeInvalidRequest)
	})

	t.Run("rejects unknown source SAR", func(t *testing.T) {
		unknown := uuid.New()
		_, err := uc.CreateDeclarationWithComplement(f.Ctx, f.CaseId, tracfinFormatKey, &unknown)
		require.ErrorIs(t, err, models.NotFoundError)
	})
}
