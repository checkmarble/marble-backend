package tracfin

import (
	"encoding/json"

	"github.com/cockroachdb/errors"
	"github.com/invopop/jsonschema"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// maxNarrativeLen bounds the drafted narrative (characters): the analyst field
// of the declaration is a free text, not a book.
const maxNarrativeLen = 20000

func narrativeSchema() jsonschema.Schema {
	const raw = `{"type":"object","additionalProperties":false,"required":["narrative"],"properties":{
 "narrative":{"type":"string","minLength":1,"description":"The analyst's narrative of the suspicion, drafted from the case context and the selected objects"}}}`
	var s jsonschema.Schema
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		panic("narrative schema: " + err.Error()) // constant above: a programming error
	}
	return s
}

// applyNarrative checks the narrative drafted by the Case Agent and writes it
// in the analyst field of the document. An analyst-nature field refuses LLM
// fills, so it is set directly, like the "lien" of the placement step.
func (f *format) applyNarrative(doc *core.Document, raw json.RawMessage) error {
	narrative, ok := core.NarrativeOf(raw)
	if !ok {
		return errors.New("invalid structured output: the narrative is empty")
	}
	if len([]rune(narrative)) > maxNarrativeLen {
		return errors.Newf("invalid structured output: the narrative exceeds %d characters", maxNarrativeLen)
	}
	leaf, err := f.spec.AnalystLeaf()
	if err != nil {
		return err
	}
	if leaf == "" {
		return nil // the format has no analyst field: the draft is only stored
	}
	doc.Values[leaf] = core.Value{Value: narrative, Origin: core.OriginLLM}
	return nil
}
