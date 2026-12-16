package tracfin

import (
	"encoding/json"
	"io"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/cockroachdb/errors"
)

// exportDateLayout is the date format of the TRACFIN XSD (t_date, DD/MM/YYYY).
const exportDateLayout = "02/01/2006"

type manifestStatus struct {
	Status core.VersionStatus `json:"status"`
}

type format struct {
	key    core.FormatKey
	status core.VersionStatus
	spec   *core.Spec
}

// New returns the TRACFIN format of a known version. The instance is built
// once per version (spec and manifest parsed once) and shared: it is
// immutable, and its spec must not be modified.
func New(version string) (core.Format, bool) {
	l := load(version)
	if l == nil {
		return nil, false
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if !l.manifestRead {
		if raw, err := versionsFS.ReadFile("versions/" + version + "/manifest.json"); err == nil {
			status, err := parseStatus(raw)
			if err != nil {
				// Embedded and checked by tests: a bad manifest is a build bug.
				panic("tracfin " + version + ": " + err.Error())
			}
			l.format = &format{key: Key(version), status: status, spec: l.spec}
		}
		l.manifestRead = true
	}
	if l.format == nil {
		return nil, false
	}
	return l.format, true
}

func (f *format) Key() core.FormatKey        { return f.key }
func (f *format) Status() core.VersionStatus { return f.status }
func (f *format) Spec() *core.Spec           { return f.spec }

// InstructionsPromptPath is the prompt of the TRACFIN conventions shared by every
// step (the task template writes it before each step prompt).
func (f *format) InstructionsPromptPath() string {
	return models.SarGenerationTracfinFormatPromptPath
}

func (f *format) Validate(doc *core.Document) []core.Issue { return Validate(f.spec, doc) }

// Plan, ApplyStructured, Compute and Tools: see planner.go, placement.go, compute.go and tools.go.

// RequiredSettings lists the organization settings needed to generate a
// declaration: the declarant contact is optional in the XSD but always needed
// to file (core.Format.RequiredSettings).
func (f *format) RequiredSettings() []core.Path {
	return []core.Path{
		"declarant.coordonnees.nom",
		"declarant.coordonnees.prenom",
		"declarant.coordonnees.tel",
		"declarant.coordonnees.courriel",
	}
}

// DocumentConstraints describes TRACFIN attachment rules from t_pieceJointe
// (up to 15 attachments, 30-character libelle, liste_ref_piece_jointe.csv types,
// liste_ref_typemime.csv MIME types, and conditional identity details for TA2,
// TA3 and TA5). Delivery is restricted to listed_only until t_pieceJointe XML
// embedding is supported. The 20 MB per-file cap matches the frontend upload
// limit (SAR_CASE_DOCUMENT_MAX_BYTES) and 50 MB total is provisional.
func (f *format) DocumentConstraints() core.DocumentConstraints {
	maxCount := 15
	maxFileSize := int64(20 * 1024 * 1024)
	maxTotalSize := int64(50 * 1024 * 1024)
	labelMaxLen := 30
	allowedMimes := []string{}
	if mimeList, ok := f.spec.CodeLists["liste_ref_typemime.csv"]; ok {
		for _, c := range mimeList.Codes {
			if c.Value != "" {
				allowedMimes = append(allowedMimes, c.Value)
			}
		}
	}
	out := core.DocumentConstraints{
		DeliveryModes: []models.SarDocumentDeliveryMode{
			models.SarDeliveryModeListedOnly,
		},
		MaxCount:          &maxCount,
		MaxFileSizeBytes:  &maxFileSize,
		MaxTotalSizeBytes: &maxTotalSize,
		AllowedMimeTypes:  allowedMimes,
		LabelMaxLength:    &labelMaxLen,
		IdentityTypeCodes: []string{"TA2", "TA3", "TA5"},
	}
	if list, ok := f.spec.CodeLists["liste_ref_piece_jointe.csv"]; ok {
		cl := core.SchemaCodeListOf(list)
		out.TypeCodeList = &cl
	}
	return out
}

func (f *format) WriteXML(doc *core.Document, w io.Writer) error {
	if f.status == core.VersionRetired {
		return &core.ExportError{Code: core.ExportVersionRetired, Params: core.Params("version", f.key.Version),
			Message: "TRACFIN " + f.key.Version + " is retired: export refused"}
	}
	return errors.Wrap(core.WriteXML(f.spec, doc, exportDateLayout, w), "export TRACFIN")
}

// parseStatus reads the version status from a manifest.json.
func parseStatus(manifest []byte) (core.VersionStatus, error) {
	var m manifestStatus
	if err := json.Unmarshal(manifest, &m); err != nil {
		return "", errors.Wrap(err, "unreadable manifest.json")
	}
	if !m.Status.Valid() {
		return "", errors.Newf("unknown version status %q", m.Status)
	}
	return m.Status, nil
}
