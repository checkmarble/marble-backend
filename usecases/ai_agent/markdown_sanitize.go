package ai_agent

import "regexp"

// markdownImageRegex matches markdown image syntax: ![alt](url "title")
var markdownImageRegex = regexp.MustCompile(`!\[([^\]]*)\]\(\s*[^)]*\)`)

// SanitizeLLMMarkdown strips markdown image syntax from LLM-generated text
// before it is stored and rendered. Images in the UI are never loaded from
// remote URLs (see the Markdown component), but sanitizing server-side as
// well keeps the stored data safe regardless of the render path.
// The image is replaced by its alt text, so no information is silently lost.
func SanitizeLLMMarkdown(s string) string {
	return markdownImageRegex.ReplaceAllString(s, "$1")
}
