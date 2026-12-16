package sargen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/usecases/sargen/formats"
	"github.com/checkmarble/marble-backend/utils"
)

// TRACFIN fixture constants and the testFormat wrapper below are test fixtures
// only: package sargen itself holds no TRACFIN knowledge.
const (
	tracfinFamily    = "tracfin"
	tracfinFormatKey = "tracfin:FR:1.4.0"
	// minimalDocumentPath is a complete, blocking-free TRACFIN pivot document.
	minimalDocumentPath = "formats/tracfin/testdata/minimal.json"
)

// testFormat wraps the real TRACFIN 1.4.0 format: status can be overridden
// (deprecated / retired) and extra issues are appended to Validate's output.
type testFormat struct {
	core.Format
	status core.VersionStatus
	extra  []core.Issue
}

func (f testFormat) Status() core.VersionStatus {
	if f.status != "" {
		return f.status
	}
	return f.Format.Status()
}

func (f testFormat) Validate(doc *core.Document) []core.Issue {
	return append(f.Format.Validate(doc), f.extra...)
}

// useFormat makes uc resolve every format key to the wrapped TRACFIN format.
func useFormat(t *testing.T, uc *Usecase, wrap testFormat) {
	t.Helper()
	base, ok := formats.Get(core.FormatKey{Family: tracfinFamily, Country: "FR", Version: "1.4.0"})
	require.True(t, ok, "TRACFIN 1.4.0 must be a known format")
	wrap.Format = base
	uc.formatGetter = func(core.FormatKey) (core.Format, bool) { return wrap, true }
}

// createFresh creates an empty TRACFIN declaration on the test case.
func createFresh(t *testing.T, uc *Usecase, f *fakes) core.DeclarationState {
	t.Helper()
	st, err := uc.CreateDeclaration(f.Ctx, f.CaseId, tracfinFormatKey)
	require.NoError(t, err)
	return st
}

// seedValidDeclaration creates a declaration and replaces its document by the
// minimal complete TRACFIN document (no blocking issue).
func seedValidDeclaration(t *testing.T, uc *Usecase, f *fakes) models.SarDeclaration {
	t.Helper()
	st := createFresh(t, uc, f)
	raw, err := os.ReadFile(minimalDocumentPath)
	require.NoError(t, err)
	d := f.Repo.Declarations[st.Declaration.Id]
	d.Document = raw
	f.Repo.Declarations[d.Id] = d
	return d
}

func decodeDoc(t *testing.T, raw []byte) *core.Document {
	t.Helper()
	var doc core.Document
	require.NoError(t, json.Unmarshal(raw, &doc))
	return &doc
}

func isForbiddenOrNotFound(err error) bool {
	return errors.Is(err, models.ForbiddenError) || errors.Is(err, models.NotFoundError)
}

func TestCreateDeclaration_ForbiddenCase(t *testing.T) {
	uc, f := newTestUsecase(t)
	f.Security.Forbid()

	_, err := uc.CreateDeclaration(f.Ctx, f.CaseId, tracfinFormatKey)
	require.ErrorIs(t, err, models.ForbiddenError)
	require.Empty(t, f.Repo.Declarations)
}

func TestCreateDeclaration_UnknownFormat(t *testing.T) {
	uc, f := newTestUsecase(t)

	_, err := uc.CreateDeclaration(f.Ctx, f.CaseId, "tracfin:FR:9.9.9")
	require.ErrorIs(t, err, models.BadParameterError)
	require.Empty(t, f.Repo.Declarations)
}

func TestCreateDeclaration_NonActiveVersionRefused(t *testing.T) {
	uc, f := newTestUsecase(t)
	existing := seedValidDeclaration(t, uc, f)

	// The version becomes deprecated after the declaration was opened.
	useFormat(t, uc, testFormat{status: core.VersionDeprecated})

	_, err := uc.CreateDeclaration(f.Ctx, f.CaseId, tracfinFormatKey)
	require.ErrorIs(t, err, models.BadParameterError)
	var sarErr *models.SarError
	require.ErrorAs(t, err, &sarErr)
	require.Equal(t, models.SarCodeFormatNotActive, sarErr.Code)
	require.Len(t, f.Repo.Declarations, 1, "no new declaration may be created on a deprecated version")

	st, err := uc.GetDeclaration(f.Ctx, existing.Id)
	require.NoError(t, err, "an existing declaration on a deprecated version stays readable")
	require.Equal(t, existing.Id, st.Declaration.Id)

	exp, err := uc.Export(f.Ctx, existing.Id, st.Declaration.Version)
	require.NoError(t, err, "an existing declaration on a deprecated version stays exportable")
	require.NotEqual(t, uuid.Nil, exp.Id)
}

func TestCreateDeclaration_AppliesOrgSettings(t *testing.T) {
	uc, f := newTestUsecase(t)
	f.Repo.Settings[settingsKey(f.OrgId, tracfinFamily)] = models.SarOrgFormatSettings{
		OrganizationId: f.OrgId,
		FormatFamily:   tracfinFamily,
		Values: map[string]string{
			"organisme.libelle":         "Banque Exemple",
			"declarant.coordonnees.nom": "Dupont",
		},
	}

	st := createFresh(t, uc, f)

	v, ok := st.Doc.Values["organisme.libelle"]
	require.True(t, ok, "org setting must be applied at creation")
	require.Equal(t, "Banque Exemple", v.Value)
	require.Equal(t, core.OriginOrgSetting, v.Origin)

	n, ok := st.Doc.Values["declarant.coordonnees.nom"]
	require.True(t, ok)
	require.Equal(t, "Dupont", n.Value)
	require.Equal(t, core.OriginOrgSetting, n.Origin)
}

func TestCreateDeclaration_AppliesFormatDefaults(t *testing.T) {
	uc, f := newTestUsecase(t)

	st := createFresh(t, uc, f)

	ref, ok := st.Doc.Values["context.general.refInterne"]
	require.True(t, ok, "default refInterne must be set")
	require.Equal(t, f.CaseId.String(), ref.Value, "the {case_id} marker must be replaced by the case id")
	require.Equal(t, core.OriginComputed, ref.Origin)

	for _, p := range []core.Path{"context.general.estPrecisionSignalement", "context.general.estRequisitionJudiciaire"} {
		v, ok := st.Doc.Values[p]
		require.True(t, ok, "default %s must be set", p)
		require.Equal(t, "false", v.Value)
		require.Equal(t, core.OriginComputed, v.Origin)
	}
}

func TestUpdateFields_AllowedAfterExport(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	exp1, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err)
	firstDoc := append([]byte(nil), exp1.Document...)

	st, err := uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{
		{Path: "declarant.coordonnees.prenom", Value: "Paul"},
	})
	require.NoError(t, err, "a declaration stays editable after an export")
	require.Greater(t, st.Declaration.Version, d.Version)

	exp2, err := uc.Export(f.Ctx, d.Id, st.Declaration.Version)
	require.NoError(t, err)
	require.NotEqual(t, exp1.Id, exp2.Id, "each export is a new archive")
	require.NotEqual(t, exp1.DeclarationVersion, exp2.DeclarationVersion)

	stored, ok := f.Repo.Exports[exp1.Id]
	require.True(t, ok)
	require.Equal(t, firstDoc, stored.Document, "the first export's document copy must not change")
	require.NotEqual(t, firstDoc, exp2.Document)

	got, err := uc.GetDeclaration(f.Ctx, d.Id)
	require.NoError(t, err)
	require.Equal(t, 2, got.ExportsCount)
	require.NotNil(t, got.LastExportAt)
}

func TestUpdateFields_StaleVersionConflict(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	id, base := st.Declaration.Id, st.Declaration.Version

	after, err := uc.UpdateFields(f.Ctx, id, base, []core.Fill{
		{Path: "declarant.coordonnees.nom", Value: "Dupont"},
	})
	require.NoError(t, err)
	require.Greater(t, after.Declaration.Version, base)

	_, err = uc.UpdateFields(f.Ctx, id, base, []core.Fill{
		{Path: "declarant.coordonnees.prenom", Value: "Paul"},
	})
	require.ErrorIs(t, err, models.ErrSarVersionConflict)
	require.Equal(t, after.Declaration.Version, f.Repo.Declarations[id].Version, "stale write must not bump the version")
}

func TestUpdateFields_RejectedBatchSavesNothing(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	_, err := uc.UpdateFields(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.Fill{
		{Path: "declarant.coordonnees.nom", Value: "Dupont"},
		{Path: "operations.dateDebut", Value: "pas une date"},
	})
	require.ErrorIs(t, err, models.BadParameterError)

	got, err := uc.GetDeclaration(f.Ctx, st.Declaration.Id)
	require.NoError(t, err)
	require.Equal(t, st.Declaration.Version, got.Declaration.Version, "version must be unchanged")
	_, ok := got.Doc.Values["declarant.coordonnees.nom"]
	require.False(t, ok, "the valid fill of a rejected batch must not be saved")
}

func TestUpdateFields_ComputedLineFieldRejected(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	_, err := uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{
		{Path: "operations.operation[op-1].montantTotal", Value: "100.00"},
	})
	require.ErrorIs(t, err, models.BadParameterError)
	// The code lives in the structured issue, not in the message.
	var carrier interface{ SarIssues() []core.Issue }
	require.True(t, errors.As(err, &carrier))
	require.Len(t, carrier.SarIssues(), 1)
	require.Equal(t, "computed_line", carrier.SarIssues()[0].Code)
}

func TestUpdateFields_NonLineComputedFieldAllowed(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	st, err := uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{
		{Path: "operations.montantTotal", Value: "13000.00"},
	})
	require.NoError(t, err, "operations.montantTotal is computed but editable (not inside a line)")
	require.Equal(t, "13000.00", st.Doc.Values["operations.montantTotal"].Value)
}

func TestExport_RefusedWithBlockingIssues(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f) // mandatory TRACFIN fields are missing

	_, err := uc.Export(f.Ctx, st.Declaration.Id, st.Declaration.Version)
	require.ErrorIs(t, err, models.BadParameterError)
	var carrier issuesCarrier
	require.True(t, errors.As(err, &carrier), "the refusal must expose its structured issues")
	require.NotEmpty(t, carrier.SarIssues())
	for _, is := range carrier.SarIssues() {
		require.True(t, is.Blocks())
		require.NotEmpty(t, is.Path)
		require.NotEmpty(t, is.Code)
		require.NotEmpty(t, is.Message)
	}
	msg := carrier.Error()
	require.True(t, strings.HasPrefix(msg, "export is impossible: blocking issues remain: "), msg)
	require.NotContains(t, msg, "Error executing transaction")
	require.Empty(t, f.Blobs.Keys(), "nothing may be written to the bucket")
	require.Empty(t, f.Repo.Exports)
}

func TestExport_AllowedWithWarningsAndLowConfidenceValues(t *testing.T) {
	uc, f := newTestUsecase(t)
	warning := core.Issue{
		Path:     "operations.dateFin",
		Code:     "test_warning",
		Message:  "avertissement de test",
		Severity: core.SeverityWarning,
	}
	useFormat(t, uc, testFormat{extra: []core.Issue{warning}})

	d := seedValidDeclaration(t, uc, f)
	// One low-confidence value that has not been reviewed.
	doc := decodeDoc(t, d.Document)
	v := doc.Values["declarant.coordonnees.prenom"]
	v.Confidence = core.ConfidenceLow
	v.Reviewed = false
	doc.Values["declarant.coordonnees.prenom"] = v
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	d.Document = raw
	f.Repo.Declarations[d.Id] = d
	f.SeedQuestion(t, d.Id, []core.Path{"operations.dateFin"}, "Date de fin à établir ?", nil)
	f.SeedReviewFinding(t, d.Id, []core.Path{"declarant.coordonnees.nom"}, "major", "Nom à relire")

	exp, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err, "warnings, unreviewed low-confidence values, open questions and findings do not block the export")
	require.Contains(t, f.Repo.Exports, exp.Id)
}

func TestExport_DeprecatedVersionStillExports(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	useFormat(t, uc, testFormat{status: core.VersionDeprecated})

	_, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err, "a deprecated version still exports")
	require.Len(t, f.Blobs.Keys(), 1)
}

func TestExport_RetiredVersionRefused(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	useFormat(t, uc, testFormat{status: core.VersionRetired})

	_, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.ErrorIs(t, err, models.BadParameterError)
	require.Empty(t, f.Blobs.Keys())
	require.Empty(t, f.Repo.Exports)
}

func TestExport_WritesArchive(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	exp, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err)

	key := fmt.Sprintf("%s/%s/sar-declarations/%s/%s.xml",
		f.OrgId.String(), f.CaseId.String(), d.Id.String(), exp.Id.String())
	require.Equal(t, []string{key}, f.Blobs.Keys())

	content, ok := f.Blobs.Content(key)
	require.True(t, ok)
	require.True(t, bytes.Contains(content, []byte("<ds")), "the archive must be the XML document")

	sum := sha256.Sum256(content)
	require.Equal(t, hex.EncodeToString(sum[:]), exp.Sha256)

	stored, ok := f.Repo.Exports[exp.Id]
	require.True(t, ok, "export row must be recorded")
	require.Equal(t, d.Id, stored.DeclarationId)
	require.Equal(t, d.Version, stored.DeclarationVersion)
	require.Equal(t, f.Repo.Declarations[d.Id].Document, stored.Document, "the document copy must be recorded")
}

func TestDownloadExport_OtherDeclarationExportForbidden(t *testing.T) {
	uc, f := newTestUsecase(t)
	a := seedValidDeclaration(t, uc, f)
	expA, err := uc.Export(f.Ctx, a.Id, a.Version)
	require.NoError(t, err)

	blob, err := uc.DownloadExport(f.Ctx, a.Id, expA.Id)
	require.NoError(t, err)
	require.NotNil(t, blob.ReadCloser)

	other, err := uc.CreateDeclaration(f.Ctx, f.SiblingCaseId, tracfinFormatKey)
	require.NoError(t, err)
	_, err = uc.DownloadExport(f.Ctx, other.Declaration.Id, expA.Id)
	require.Error(t, err)
	require.True(t, isForbiddenOrNotFound(err), "got %v", err)
}

func TestGetDeclaration_OtherOrgForbidden(t *testing.T) {
	uc, f := newTestUsecase(t)
	foreign := models.SarDeclaration{
		Id:             uuid.New(),
		OrganizationId: uuid.New(), // another organization
		CaseId:         f.CaseId,
		FormatKey:      tracfinFormatKey,
		Version:        1,
		Document:       []byte(`{"values":{},"items":{},"next_key":{}}`),
	}
	require.NoError(t, f.Repo.CreateSarDeclaration(f.Ctx, nil, foreign))

	_, err := uc.GetDeclaration(f.Ctx, foreign.Id)
	require.Error(t, err)
	require.True(t, isForbiddenOrNotFound(err), "got %v", err)
}

func TestPutOrgSettings_RejectsNonSettingPath(t *testing.T) {
	uc, f := newTestUsecase(t)

	// context.general.refInterne is a computed field, not an organization setting.
	_, _, err := uc.PutOrgSettings(f.Ctx, tracfinFamily, map[string]string{
		"context.general.refInterne": "REF-1",
	})
	require.ErrorIs(t, err, models.BadParameterError)
	_, stored := f.Repo.Settings[settingsKey(f.OrgId, tracfinFamily)]
	require.False(t, stored, "a rejected settings write must not be stored")
}

// The family is a path parameter of the settings routes: an unknown one is a
// 404, like an unknown format key of the spec route.
func TestOrgSettings_UnknownFamilyNotFound(t *testing.T) {
	uc, f := newTestUsecase(t)

	_, _, err := uc.GetOrgSettings(f.Ctx, "unknown")
	require.ErrorIs(t, err, models.NotFoundError)

	_, _, err = uc.PutOrgSettings(f.Ctx, "unknown", map[string]string{})
	require.ErrorIs(t, err, models.NotFoundError)
	require.Empty(t, f.Repo.Settings, "nothing is stored for an unknown family")
}

func TestMarkReviewed_SetsReviewed(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	path := core.Path("context.general.refInterne")
	require.False(t, st.Doc.Values[path].Reviewed)

	after, err := uc.MarkReviewed(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.Path{path})
	require.NoError(t, err)
	require.True(t, after.Doc.Values[path].Reviewed)
	require.Greater(t, after.Declaration.Version, st.Declaration.Version)
}

func TestAddItem_RemoveItem(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	id := st.Declaration.Id

	item, added, err := uc.AddItem(f.Ctx, id, st.Declaration.Version, "personnes.pp")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(item), "personnes.pp["), "item %s must sit in the container", item)
	require.Len(t, added.Doc.ItemKeys("personnes.pp"), 1)

	removed, err := uc.RemoveItem(f.Ctx, id, added.Declaration.Version, item)
	require.NoError(t, err)
	require.Empty(t, removed.Doc.ItemKeys("personnes.pp"))
}

func TestPutOrgSettings_ScopedByCredentialsOrg(t *testing.T) {
	uc, f := newTestUsecase(t)
	ctxB := context.WithValue(context.Background(), utils.ContextKeyCredentials,
		models.Credentials{OrganizationId: uuid.New()})

	_, _, err := uc.PutOrgSettings(f.Ctx, tracfinFamily, map[string]string{"organisme.libelle": "Banque A"})
	require.NoError(t, err)

	gotB, _, err := uc.GetOrgSettings(ctxB, tracfinFamily)
	require.NoError(t, err)
	require.Empty(t, gotB.Values, "org B must not see org A settings")

	_, _, err = uc.PutOrgSettings(ctxB, tracfinFamily, map[string]string{"organisme.libelle": "Banque B"})
	require.NoError(t, err)

	gotA, _, err := uc.GetOrgSettings(f.Ctx, tracfinFamily)
	require.NoError(t, err)
	require.Equal(t, "Banque A", gotA.Values["organisme.libelle"], "org B must not overwrite org A settings")
}

func TestPutOrgSettings_InvalidValueReturnsIssuesAndSavesNothing(t *testing.T) {
	uc, f := newTestUsecase(t)

	_, issues, err := uc.PutOrgSettings(f.Ctx, tracfinFamily, map[string]string{
		"declarant.coordonnees.nom": strings.Repeat("x", 5000),
	})
	require.ErrorIs(t, err, models.BadParameterError)
	require.NotEmpty(t, issues)
	_, stored := f.Repo.Settings[settingsKey(f.OrgId, tracfinFamily)]
	require.False(t, stored)
}

func TestExport_StaleVersionConflict(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	_, err := uc.Export(f.Ctx, d.Id, d.Version+7)
	require.ErrorIs(t, err, models.ErrSarVersionConflict)
	require.Empty(t, f.Blobs.Keys())
	require.Empty(t, f.Repo.Exports)
}

func TestDownloadExport_UnknownExportNotFound(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	_, err := uc.DownloadExport(f.Ctx, d.Id, uuid.New())
	require.ErrorIs(t, err, models.NotFoundError)
}

func TestRemoveItem_UnknownItemNotFound(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	_, err := uc.RemoveItem(f.Ctx, st.Declaration.Id, st.Declaration.Version, "personnes.pp[nope-1]")
	require.ErrorIs(t, err, models.NotFoundError)
	require.Equal(t, st.Declaration.Version, f.Repo.Declarations[st.Declaration.Id].Version)
}

func TestAddItem_MissingParentRefused(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	_, _, err := uc.AddItem(f.Ctx, st.Declaration.Id, st.Declaration.Version, "personnes.pp[nope-1].adresse")
	require.Error(t, err)
	require.Equal(t, st.Declaration.Version, f.Repo.Declarations[st.Declaration.Id].Version)
}

func TestUpdateFields_ManualEditKeepsOnlyPathAndValue(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	taskId := uuid.New()

	st, err := uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{
		Path: "declarant.coordonnees.nom", Value: "Durand", Origin: core.OriginLLM,
		Reviewed: true, Confidence: core.ConfidenceHigh, Justification: "j", RuleIDs: []string{"r1"},
		Sources:     []core.SourceRef{{Object: core.ObjectRef{Table: "t", ObjectID: "1"}, Field: "x", RawValue: "y"}},
		Computation: &core.Computation{Name: "sum"}, TaskID: &taskId,
	}})
	require.NoError(t, err)

	v := st.Doc.Values["declarant.coordonnees.nom"]
	require.Equal(t, "Durand", v.Value)
	require.Equal(t, core.OriginManual, v.Origin)
	require.False(t, v.Reviewed, "typing a value is not reviewing it")
	require.Empty(t, v.Sources)
	require.Empty(t, v.RuleIDs)
	require.Empty(t, v.Justification)
	require.Equal(t, core.ConfidenceNone, v.Confidence)
	require.Nil(t, v.Computation)
	require.Nil(t, v.TaskID)
}

func TestUpdateFields_AnalystPathRejected(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	_, err := uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: "analyse", Value: "texte"}})
	require.ErrorIs(t, err, models.BadParameterError)
	require.ErrorContains(t, err, "use the analysis update")
	require.Equal(t, d.Version, f.Repo.Declarations[d.Id].Version)
}

func TestAddItem_ChecksEveryKeyedAncestor(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	const missing = "personnes.pp[nope-1].referencesFinancieres.referenceFinanciereIban"

	_, _, err := uc.AddItem(f.Ctx, d.Id, d.Version, core.Path(missing))
	require.ErrorIs(t, err, models.BadParameterError)
	require.Equal(t, d.Version, f.Repo.Declarations[d.Id].Version)

	item, _, err := uc.AddItem(f.Ctx, d.Id, d.Version,
		"personnes.pp[pp-1].referencesFinancieres.referenceFinanciereIban")
	require.NoError(t, err, "the existing parent item is accepted")
	require.NotEmpty(t, item)
}

func TestAddRemoveItem_ComputedContainerRefused(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	_, _, err := uc.AddItem(f.Ctx, d.Id, d.Version, "operations.operation")
	require.ErrorIs(t, err, models.BadParameterError)
	require.ErrorContains(t, err, "is computed")

	_, err = uc.RemoveItem(f.Ctx, d.Id, d.Version, "operations.operation[op-1]")
	require.ErrorIs(t, err, models.BadParameterError)
	require.ErrorContains(t, err, "is computed")
	require.Equal(t, d.Version, f.Repo.Declarations[d.Id].Version)
}

func TestNewerVersion_Semantic(t *testing.T) {
	require.True(t, newerVersion("1.10.0", "1.4.0"))
	require.False(t, newerVersion("1.4.0", "1.10.0"))
	require.False(t, newerVersion("1.4.0", "1.4.0"))
	require.True(t, newerVersion("2.0.0", "1.99.9"))
}

func TestListExports_ReturnsExportsAndChecksOrg(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	exp, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err)

	list, err := uc.ListExports(f.Ctx, d.Id)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, exp.Id, list[0].Id)

	_, err = uc.ListExports(selOtherOrgCtx(), d.Id)
	require.ErrorIs(t, err, models.ForbiddenError)
}

func TestExport_BlobDeletedWhenExportRowCannotBeCreated(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	f.Repo.FailExportCreate = errors.New("db down")

	_, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.Error(t, err)
	require.Empty(t, f.Blobs.Keys(), "the orphan blob must be deleted")
	require.Empty(t, f.Repo.Exports)
}

func TestUpdateFields_NoChangeKeepsVersion(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	id, v := st.Declaration.Id, st.Declaration.Version
	path := core.Path("context.general.refInterne")

	got, err := uc.UpdateFields(f.Ctx, id, v, nil)
	require.NoError(t, err)
	require.Equal(t, v, got.Declaration.Version, "an empty batch must not bump the version")

	got, err = uc.UpdateFields(f.Ctx, id, v, []core.Fill{{Path: path, Value: "REF-1"}})
	require.NoError(t, err)
	require.Equal(t, v+1, got.Declaration.Version)

	got, err = uc.UpdateFields(f.Ctx, id, v+1, []core.Fill{{Path: path, Value: "REF-1"}})
	require.NoError(t, err)
	require.Equal(t, v+1, got.Declaration.Version, "retyping the stored value changes nothing")
	require.Equal(t, v+1, f.Repo.Declarations[id].Version)

	_, err = uc.UpdateFields(f.Ctx, id, v, nil)
	require.ErrorIs(t, err, models.ErrSarVersionConflict, "a stale version is refused even when nothing changes")
}

func TestMarkReviewed_NoChangeKeepsVersion(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	id, v := st.Declaration.Id, st.Declaration.Version
	path := core.Path("context.general.refInterne")

	got, err := uc.MarkReviewed(f.Ctx, id, v, nil)
	require.NoError(t, err)
	require.Equal(t, v, got.Declaration.Version, "an empty list must not bump the version")

	got, err = uc.MarkReviewed(f.Ctx, id, v, []core.Path{path})
	require.NoError(t, err)
	require.Equal(t, v+1, got.Declaration.Version)

	got, err = uc.MarkReviewed(f.Ctx, id, v+1, []core.Path{path})
	require.NoError(t, err)
	require.Equal(t, v+1, got.Declaration.Version, "a value already reviewed changes nothing")
}

func TestUpdateAnalysis_SameTextsKeepVersion(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	id, v := st.Declaration.Id, st.Declaration.Version

	got, err := uc.UpdateAnalysis(f.Ctx, id, v, "Analyse du dossier.", "Infos.")
	require.NoError(t, err)
	require.Equal(t, v+1, got.Declaration.Version)

	got, err = uc.UpdateAnalysis(f.Ctx, id, v+1, "Analyse du dossier.", "Infos.")
	require.NoError(t, err)
	require.Equal(t, v+1, got.Declaration.Version, "the same texts change nothing")

	got, err = uc.UpdateAnalysis(f.Ctx, id, v+1, "Analyse du dossier.", "Autres infos.")
	require.NoError(t, err)
	require.Equal(t, v+2, got.Declaration.Version, "a change of the extra info alone is saved")
	require.Equal(t, "Autres infos.", f.Repo.Declarations[id].ExtraInfo)
}

func TestExport_BlobDeletedEvenWhenTheRequestIsCancelled(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	f.Repo.FailExportCreate = errors.New("db down")
	ctx, cancel := context.WithCancel(f.Ctx)
	cancel() // the client went away: the fakes still run, the cleanup must too

	_, err := uc.Export(ctx, d.Id, d.Version)
	require.Error(t, err)
	require.Empty(t, f.Blobs.Keys(), "the orphan blob must be deleted even after a cancellation")
}

func TestUpdateFields_ExposesResolvedProvisionalKeys(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	item, st, err := uc.AddItem(f.Ctx, d.Id, d.Version, "personnes.pp")
	require.NoError(t, err)
	prenom := core.Path(string(item) + ".etatCivil.prenom")

	st, err = uc.UpdateFields(f.Ctx, d.Id, st.Declaration.Version, []core.Fill{
		{Path: core.Path(string(prenom) + "[+a]"), Value: "Jean"},
	})
	require.NoError(t, err)
	real, ok := st.Resolved[core.Path(string(prenom)+"[+a]")]
	require.True(t, ok, "resolved: %v", st.Resolved)
	require.NotContains(t, string(real), "+")
	require.Equal(t, "Jean", st.Doc.Values[real].Value)

	// A batch without provisional keys resolves nothing.
	st, err = uc.UpdateFields(f.Ctx, d.Id, st.Declaration.Version, []core.Fill{
		{Path: "declarant.coordonnees.prenom", Value: "Paul"},
	})
	require.NoError(t, err)
	require.Empty(t, st.Resolved)
}

// AddItem counts the items of a field list like the validator and UpdateFields:
// a cleared value is not an item, so it does not use up the maximum.
func TestAddItem_ClearedValuesDoNotCountTowardsTheMaximum(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)
	list := core.Path("context.general.aav.reference")
	fills := make([]core.Fill, 0, 30)
	for i := 1; i <= 30; i++ {
		fills = append(fills, core.Fill{Path: core.Path(fmt.Sprintf("%s[+k%d]", list, i)), Value: strconv.Itoa(i)})
	}
	st, err := uc.UpdateFields(f.Ctx, st.Declaration.Id, st.Declaration.Version, fills)
	require.NoError(t, err)
	_, _, err = uc.AddItem(f.Ctx, st.Declaration.Id, st.Declaration.Version, list)
	require.Error(t, err, "30 filled values: the list is full")

	first := st.Resolved[core.Path(string(list)+"[+k1]")]
	require.NotEmpty(t, first)
	st, err = uc.UpdateFields(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.Fill{{Path: first, Value: ""}})
	require.NoError(t, err)

	_, added, err := uc.AddItem(f.Ctx, st.Declaration.Id, st.Declaration.Version, list)
	require.NoError(t, err, "a cleared value frees a place, as for UpdateFields")
	assert.Equal(t, st.Declaration.Version+1, added.Declaration.Version)
}

// A retried transaction (deadlock, serialization failure) rewrites the same
// file: one export, one file.
func TestExport_RetriedTransactionWritesOneFile(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	f.Repo.FailExportCreateOnce = errFakeRetriable

	out, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err)
	require.Len(t, f.Repo.Exports, 1)
	keys := f.Blobs.Keys()
	require.Len(t, keys, 1, "the retry must not leave the file of the first attempt behind")
	assert.True(t, strings.HasSuffix(keys[0], out.FileReference), "%s must be the file of the export", keys[0])
}

// An error after the row was written (COMMIT outcome unknown) keeps the file
// when the row exists: a recorded export never loses its file.
func TestExport_FileKeptWhenTheRowExistsDespiteTheError(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	f.Tx.FailAfterCommit = errors.New("connection lost during commit")

	_, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.Error(t, err)
	require.Len(t, f.Repo.Exports, 1, "the fake keeps the row, as if the commit happened")
	assert.Len(t, f.Blobs.Keys(), 1, "the file of a recorded export must stay")
}

// The state returned by a write is read in the write's transaction: once the
// write is committed, the call cannot fail on the read-back (and a retry of the
// caller cannot create a second declaration).
func TestWrites_ReadTheStateBackInTheTransaction(t *testing.T) {
	uc, f := newTestUsecase(t)

	st, err := uc.CreateDeclaration(f.Ctx, f.CaseId, tracfinFormatKey)
	require.NoError(t, err)
	require.True(t, f.Repo.CreatedInTx, "creation in a transaction")
	require.Equal(t, []bool{true}, f.Repo.SummaryReadsInTx, "creation read back in the same transaction")

	f.Repo.SummaryReadsInTx = nil
	st, err = uc.UpdateFields(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		[]core.Fill{{Path: "context.general.refInterne", Value: "REF-1"}})
	require.NoError(t, err)
	require.Equal(t, []bool{true}, f.Repo.SummaryReadsInTx, "edit read back in its transaction")

	f.Repo.SummaryReadsInTx = nil
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1"})
	_, err = uc.UpdateSelection(f.Ctx, st.Declaration.Id, st.Declaration.Version,
		[]core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	require.Equal(t, []bool{true}, f.Repo.SummaryReadsInTx, "selection change read back in its transaction")
}
