package engine

import (
	"encoding/json"
	"testing"

	"github.com/invopop/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// walkObjects calls fn on every object schema (a "properties" map) of a decoded
// JSON schema.
func walkObjects(v any, fn func(m map[string]any)) {
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x["properties"]; ok {
			fn(x)
		}
		for _, c := range x {
			walkObjects(c, fn)
		}
	case []any:
		for _, c := range x {
			walkObjects(c, fn)
		}
	}
}

func TestOutputSchemas_AreStrictCompatible(t *testing.T) {
	for name, sc := range map[string]jsonschema.Schema{"fills": FillsOutputSchema(), "review": ReviewOutputSchema()} {
		b, err := json.Marshal(sc)
		require.NoError(t, err)
		var decoded any
		require.NoError(t, json.Unmarshal(b, &decoded))
		walkObjects(decoded, func(m map[string]any) {
			props := m["properties"].(map[string]any)
			required := map[string]bool{}
			for _, r := range m["required"].([]any) {
				required[r.(string)] = true
			}
			for p := range props {
				assert.True(t, required[p], "%s: property %q must be required (optional ones are nullable)", name, p)
			}
			assert.Equal(t, false, m["additionalProperties"], name)
		})
	}
	// Optional properties accept null.
	assert.Contains(t, mustJSON(t, FillsOutputSchema()), `"table":{"anyOf":[{"type":"string"},{"type":"null"}]`)
}
