package engine

import (
	"bytes"
	"context"
	"strings"
	"text/template"

	"github.com/cockroachdb/errors"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

// The text the model reads lives in the prompts repository, as text/template
// files; the engine only renders the data blocks and passes them in.
//
//   - models.SarGenerationSystemPromptPath, the system instruction of every
//     task. Data: data_tag (the tag of UntrustedBlock) and client_data_type
//     (the type of the envelope of client data in tool results).
//   - models.SarGenerationTaskPromptPath, the layout of every task prompt.
//     Data: see taskPromptData.
//   - the format conventions (core.Format.InstructionsPromptPath) and the step
//     prompt (core.TaskSpec.PromptPath): plain text, passed to the layout as is.
//
// A template is executed with missingkey=error: a key the engine does not pass
// fails the task instead of silently writing nothing. A template that cannot be
// read, parsed or executed fails the job like a missing prompt (ErrPromptMissing).

// dataTag is the tag UntrustedBlock writes around client data.
const dataTag = "data"

func systemPromptData() map[string]any {
	return map[string]any{
		"data_tag":         dataTag,
		"client_data_type": clientDataType,
	}
}

// taskPromptData is the data of the task prompt layout. Every key is always
// set: a block that does not apply is empty (false, 0).
type taskPromptData struct {
	// DataModel is the data model block (DataModelSection), first in the
	// layout so that the provider can reuse its prompt cache.
	DataModel          string
	DataModelTruncated bool
	// FormatConventions and StepPrompt are the prompt texts of the format and
	// of the step.
	FormatConventions string
	StepPrompt        string
	// Review: the task is a final review; ExportIssues, OpenQuestions and
	// OpenFindings are its data blocks, OpenQuestionsOmitted the number of open
	// questions not listed.
	Review               bool
	ExportIssues         string
	OpenQuestions        string
	OpenQuestionsOmitted int
	OpenFindings         string
	// Part is the part of the document a fill task fills (DescribeSubtree).
	Part PartDescription
	// SelectedObjects is the data block listing the task inputs;
	// InlinedObjects and ReferencedObjects the blocks of the objects written
	// in the prompt and of those too large to be. ContextOnly tells that an
	// inlined object carries ContextOnlyMarker.
	SelectedObjects   string
	InlinedObjects    string
	ReferencedObjects string
	ContextOnly       bool
	ContextOnlyMarker string
	// CaseContext is the data block of the case (decisions, rules, events),
	// for the tasks that need it (core.TaskSpec.NeedsCaseContext).
	CaseContext string
	// TaskData is the data block of the task payload.
	TaskData string
}

func (d taskPromptData) asMap() map[string]any {
	return map[string]any{
		"data_model":             d.DataModel,
		"data_model_truncated":   d.DataModelTruncated,
		"format_conventions":     d.FormatConventions,
		"step_prompt":            d.StepPrompt,
		"review":                 d.Review,
		"export_issues":          d.ExportIssues,
		"open_questions":         d.OpenQuestions,
		"open_questions_omitted": d.OpenQuestionsOmitted,
		"open_findings":          d.OpenFindings,
		"part_fields":            d.Part.Fields,
		"part_code_lists":        d.Part.CodeLists,
		"part_items":             d.Part.Items,
		"selected_objects":       d.SelectedObjects,
		"inlined_objects":        d.InlinedObjects,
		"referenced_objects":     d.ReferencedObjects,
		"context_only":           d.ContextOnly,
		"context_only_marker":    d.ContextOnlyMarker,
		"case_context":           d.CaseContext,
		"task_data":              d.TaskData,
	}
}

// renderPrompt reads the template at path and executes it with data, without
// the blank space around it (a template file ends with a newline). A failure is
// logged with its cause; the error returned carries only the public message.
func renderPrompt(ctx context.Context, prompts PromptReader, path string, data map[string]any) (string, error) {
	fail := func(public func(string, error) error, cause error) (string, error) {
		utils.LoggerFromContext(ctx).ErrorContext(ctx, "sar generation: prompt cannot be rendered",
			"path", path, "error", cause.Error())
		return "", public(path, cause)
	}
	text, err := prompts.Read(path)
	if err != nil {
		return fail(promptMissing, err)
	}
	t, err := template.New(path).Option("missingkey=error").Parse(text)
	if err != nil {
		return fail(promptUnusable, err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return fail(promptUnusable, err)
	}
	return strings.TrimSpace(buf.String()), nil
}

// promptUnusable is the error of a prompt template that exists but cannot be
// parsed or executed: like a missing prompt, a fault of the prompts, which
// fails the job.
func promptUnusable(path string, cause error) error {
	return errors.WithSecondaryError(
		errors.Mark(errors.Newf("unusable prompt: %s", path), ErrPromptMissing), cause)
}

// genericPromptPaths are the prompts every task reads, whatever its format.
var genericPromptPaths = []string{models.SarGenerationSystemPromptPath, models.SarGenerationTaskPromptPath}
