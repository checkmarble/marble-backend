package repositories

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
)

func TestUpdateSarDeclarationDocument_SQLChecksVersion(t *testing.T) {
	id := uuid.New()
	expectedVersion := 3
	document := []byte(`{"a":1}`)

	query := updateSarDeclarationDocumentQuery(id, expectedVersion, document, "analysis", "extra")

	sql, args, err := query.ToSql()
	require.NoError(t, err)
	require.Contains(t, sql, "UPDATE sar_declarations")
	require.Contains(t, sql, "version = version + 1")
	require.Contains(t, sql, "version = $")
	require.Contains(t, sql, "id = $")
	require.Contains(t, args, id)
	require.Contains(t, args, expectedVersion)
}

func TestCreateSarDeclarationExport_SQLStoresTheGivenDateAndAList(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.UTC)
	e := models.SarDeclarationExport{Id: uuid.New(), DeclarationId: uuid.New(), Outstanding: []byte("null"), CreatedAt: at}

	sql, args, err := createSarDeclarationExportQuery(e).ToSql()
	require.NoError(t, err)
	require.Contains(t, sql, "created_at", "the returned export and the stored row must share their date")
	require.Contains(t, args, at)
	require.Contains(t, args, json.RawMessage("[]"), "a null outstanding list is stored as an empty list")
}
