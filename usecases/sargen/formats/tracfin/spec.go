// Package tracfin holds the TRACFIN (France, ERMES "financier" XSD) format:
// the generated description of each supported version and its loader.
//
// Each format version lives in versions/<version>/ (pinned inputs, hand-edited
// constraints, generated spec.gen.json). The generator is gen/generate.py.
package tracfin

import (
	"embed"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// CurrentVersion is the version used for new declarations.
const CurrentVersion = "1.4.0"

const (
	familyTracfin = "tracfin"
	countryFR     = "FR"
)

//go:embed versions/*/spec.gen.json versions/*/manifest.json
var versionsFS embed.FS

// loaded is a version parsed from its embedded files. The manifest is read by
// New only (manifestRead), so Spec never depends on it; format stays nil when
// the version has no manifest.
type loaded struct {
	spec         *core.Spec
	manifestRead bool
	format       *format
}

var (
	cacheMu sync.Mutex
	cache   = map[string]*loaded{}
)

// Key returns the format key of a TRACFIN version.
func Key(version string) core.FormatKey {
	return core.FormatKey{Family: familyTracfin, Country: countryFR, Version: version}
}

// Spec returns the generated description of a version, loaded once per version.
// The returned value is shared: callers must not modify it.
func Spec(version string) (*core.Spec, bool) {
	l := load(version)
	if l == nil {
		return nil, false
	}
	return l.spec, true
}

// load parses the spec of a version once and caches it. It returns nil for an
// unknown version, which is not cached.
func load(version string) *loaded {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if l, ok := cache[version]; ok {
		return l
	}
	raw, err := versionsFS.ReadFile("versions/" + version + "/spec.gen.json")
	if err != nil {
		// Unknown version (or a name that is not a version folder).
		return nil
	}
	var spec core.Spec
	if err := json.Unmarshal(raw, &spec); err != nil {
		// The file is embedded and checked by tests: a parse failure is a build bug.
		panic(fmt.Sprintf("tracfin %s: unreadable spec.gen.json: %v", version, err))
	}
	l := &loaded{spec: &spec}
	cache[version] = l
	return l
}
