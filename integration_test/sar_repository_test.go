package integration

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

func sarTestFixture(t *testing.T) (uuid.UUID, uuid.UUID, *repositories.MarbleDbRepository, repositories.Executor) {
	t.Helper()
	ctx := t.Context()
	tenantID, orgID, inboxID, caseID := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	_, err := pgPool.Exec(ctx, "INSERT INTO tenants (id, name) VALUES ($1, $2)", tenantID, tenantID.String())
	require.NoError(t, err)
	_, err = pgPool.Exec(ctx, "INSERT INTO organizations (id, name, tenant_id) VALUES ($1, $2, $3)", orgID, orgID.String(), tenantID)
	require.NoError(t, err)
	_, err = pgPool.Exec(ctx, "INSERT INTO inboxes (id, name, organization_id) VALUES ($1, $2, $3)", inboxID, "sar-inbox-"+inboxID.String(), orgID)
	require.NoError(t, err)

	repo := repositories.NewMarbleDbRepository(0)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	require.NoError(t, repo.CreateCase(ctx, exec, models.CreateCaseAttributes{
		InboxId: inboxID, Name: "sar case", OrganizationId: orgID, Type: models.CaseTypeDecision,
	}, caseID.String()))

	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pgPool.Exec(bg, "DELETE FROM sar_declarations WHERE organization_id = $1", orgID)
		_, _ = pgPool.Exec(bg, "DELETE FROM cases WHERE org_id = $1", orgID)
		_, _ = pgPool.Exec(bg, "DELETE FROM inboxes WHERE organization_id = $1", orgID)
		_, _ = pgPool.Exec(bg, "DELETE FROM organizations WHERE id = $1", orgID)
		_, _ = pgPool.Exec(bg, "DELETE FROM tenants WHERE id = $1", tenantID)
	})
	return orgID, caseID, repo, exec
}

func newTestSarDeclaration(orgID, caseID uuid.UUID) models.SarDeclaration {
	return models.SarDeclaration{
		Id: uuid.New(), OrganizationId: orgID, CaseId: caseID,
		FormatKey: "tracfin:FR:1.4.0", Document: []byte(`{}`), Version: 1,
	}
}

func TestSarDeclaration_NarrativeDraft(t *testing.T) {
	ctx := t.Context()
	orgID, caseID, repo, exec := sarTestFixture(t)
	declaration := newTestSarDeclaration(orgID, caseID)
	require.NoError(t, repo.CreateSarDeclaration(ctx, exec, declaration))

	before, err := repo.GetSarDeclaration(ctx, exec, declaration.Id)
	require.NoError(t, err)
	require.Nil(t, before.StructuredContext)

	at := time.Now().UTC().Truncate(time.Microsecond)
	narrative := "Un récit."
	require.NoError(t, repo.UpdateSarDeclarationNarrative(ctx, exec, declaration.Id, models.SarStructuredContext{
		Analysis: models.SarStructuredContextSection{Text: narrative, DraftText: &narrative, Origin: "llm", UpdatedAt: &at},
	}))

	after, err := repo.GetSarDeclaration(ctx, exec, declaration.Id)
	require.NoError(t, err)
	require.NotNil(t, after.StructuredContext)
	require.Equal(t, "Un récit.", after.StructuredContext.Analysis.Text)
	require.Equal(t, "llm", after.StructuredContext.Analysis.Origin)
	require.Equal(t, before.Version, after.Version, "the draft does not bump the version")
}

func TestSarDeclaration_StatesAndTransitions(t *testing.T) {
	ctx := t.Context()
	orgID, caseID, repo, exec := sarTestFixture(t)
	first := newTestSarDeclaration(orgID, caseID)
	require.NoError(t, repo.CreateSarDeclaration(ctx, exec, first))

	created, err := repo.GetSarDeclaration(ctx, exec, first.Id)
	require.NoError(t, err)
	require.Equal(t, models.SarStatusPending, created.Status)

	second := first
	second.Id = uuid.New()
	err = repo.CreateSarDeclaration(ctx, exec, second)
	require.ErrorIs(t, err, models.ErrSarCurrentExists, "one current SAR per case")

	reason := "Opened by mistake"
	now := time.Now().UTC().Truncate(time.Microsecond)
	created.Status, created.CancelledAt, created.CancelReason = models.SarStatusCancelled, &now, &reason
	require.NoError(t, repo.UpdateSarDeclarationStatus(ctx, exec, created, models.SarDeclarationTransition{
		Id: uuid.New(), DeclarationId: created.Id, Action: models.SarActionCancel,
		FromStatus: models.SarStatusPending, ToStatus: models.SarStatusCancelled, Note: reason, CreatedAt: now,
	}))

	cancelled, err := repo.GetSarDeclaration(ctx, exec, first.Id)
	require.NoError(t, err)
	require.Equal(t, models.SarStatusCancelled, cancelled.Status)
	require.Equal(t, reason, *cancelled.CancelReason)
	require.Equal(t, now, cancelled.CancelledAt.UTC())
	require.Equal(t, created.Version, cancelled.Version, "a state change does not bump the version")

	ts, err := repo.ListSarDeclarationTransitions(ctx, exec, first.Id)
	require.NoError(t, err)
	require.Len(t, ts, 1)
	assert.Equal(t, models.SarActionCancel, ts[0].Action)
	assert.Equal(t, reason, ts[0].Note)

	require.NoError(t, repo.CreateSarDeclaration(ctx, exec, second), "a new SAR once the current one is cancelled")
}

func TestSarDeclaration_StructuredContext(t *testing.T) {
	ctx := t.Context()
	orgID, caseID, repo, exec := sarTestFixture(t)

	decl := newTestSarDeclaration(orgID, caseID)
	require.NoError(t, repo.CreateSarDeclaration(ctx, exec, decl))

	// Structured context update.
	now := time.Now().UTC().Truncate(time.Microsecond)
	sc := &models.SarStructuredContext{
		Analysis: models.SarStructuredContextSection{Text: "Suspicious activity", Origin: "manual", Reviewed: true, UpdatedAt: &now},
		Actions:  models.SarStructuredContextSection{Text: "Account frozen", Origin: "manual", Reviewed: true, UpdatedAt: &now},
	}
	v2, err := repo.UpdateSarDeclarationStructuredContext(ctx, exec, decl.Id, 1, []byte(`{"values":{}}`), sc)
	require.NoError(t, err)
	require.Equal(t, 2, v2)

	loaded, err := repo.GetSarDeclaration(ctx, exec, decl.Id)
	require.NoError(t, err)
	require.NotNil(t, loaded.StructuredContext)
	assert.Equal(t, "Account frozen", loaded.StructuredContext.Actions.Text)
}

func TestSarDeclaration_Filing(t *testing.T) {
	ctx := t.Context()
	orgID, caseID, repo, exec := sarTestFixture(t)
	d := newTestSarDeclaration(orgID, caseID)
	require.NoError(t, repo.CreateSarDeclaration(ctx, exec, d))

	now := time.Now().UTC().Truncate(time.Microsecond)
	export := models.SarDeclarationExport{
		Id: uuid.New(), DeclarationId: d.Id, DeclarationVersion: d.Version, Document: []byte(`{}`),
		FileReference: "x.xml", Sha256: "sha", CreatedAt: now,
	}
	require.NoError(t, repo.CreateSarDeclarationExport(ctx, exec, export))
	ack := models.SarAcknowledgment{
		Id: uuid.New(), DeclarationId: d.Id, FileName: "ar.pdf", ContentType: "application/pdf",
		Size: 42, FileReference: "ack", CreatedAt: now,
	}
	require.NoError(t, repo.CreateSarAcknowledgment(ctx, exec, ack))
	gotAck, err := repo.GetSarAcknowledgment(ctx, exec, ack.Id)
	require.NoError(t, err)
	gotAck.CreatedAt = gotAck.CreatedAt.UTC()
	require.Equal(t, ack, gotAck)
	_, err = repo.GetSarAcknowledgment(ctx, exec, uuid.New())
	require.ErrorIs(t, err, models.NotFoundError)

	filedAt := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	d.Status = models.SarStatusFiled
	d.Filing = &models.SarFiling{
		ExportId: export.Id, ReceiptReference: "ERMES-1", FiledAt: filedAt, AcknowledgmentId: &ack.Id,
	}
	require.NoError(t, repo.UpdateSarDeclarationStatus(ctx, exec, d, models.SarDeclarationTransition{
		Id: uuid.New(), DeclarationId: d.Id, Action: models.SarActionFile, FromStatus: models.SarStatusPending,
		ToStatus: models.SarStatusFiled, ExportId: &export.Id, CreatedAt: now,
	}))

	filed, err := repo.GetSarDeclaration(ctx, exec, d.Id)
	require.NoError(t, err)
	require.Equal(t, models.SarStatusFiled, filed.Status)
	require.NotNil(t, filed.Filing)
	assert.Equal(t, export.Id, filed.Filing.ExportId)
	assert.Equal(t, "ERMES-1", filed.Filing.ReceiptReference)
	assert.Equal(t, "2026-12-17", filed.Filing.FiledAt.Format(time.DateOnly))
	assert.Equal(t, &ack.Id, filed.Filing.AcknowledgmentId)

	// The filing columns are set together or not at all.
	_, err = pgPool.Exec(ctx, "UPDATE sar_declarations SET receipt_reference = NULL WHERE id = $1", d.Id)
	require.Error(t, err)

	// The acknowledgment of receipt is optional on a filing.
	_, err = pgPool.Exec(ctx, "UPDATE sar_declarations SET acknowledgment_id = NULL WHERE id = $1", d.Id)
	require.NoError(t, err)
	filed, err = repo.GetSarDeclaration(ctx, exec, d.Id)
	require.NoError(t, err)
	require.NotNil(t, filed.Filing)
	assert.Nil(t, filed.Filing.AcknowledgmentId)

	// Deleting the SAR deletes its exports and acknowledgments, which it refers to.
	_, err = pgPool.Exec(ctx, "DELETE FROM sar_declarations WHERE id = $1", d.Id)
	require.NoError(t, err)
}
