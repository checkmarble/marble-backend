package ai_agent

import (
	"regexp"
	"strings"
)

var (
	// Inline image: ![alt](url "title")
	inlineImageRe = regexp.MustCompile(`!\[([^\]]*)\]\(\s*[^)]*\)`)
	// Full reference image: ![alt][label] (empty label = collapsed ![alt][])
	fullRefImageRe = regexp.MustCompile(`!\[([^\]]*)\]\[([^\]]*)\]`)
	// Shortcut reference image: ![label] not followed by ( or [ (inline or full
	// reference). The trailing char is captured and re-emitted because RE2 has
	// no lookahead.
	shortcutImageRe = regexp.MustCompile(`!\[([^\]]+)\]([^\[(]|$)`)
	// Reference definition line: [label]: url "title"
	refDefRe = regexp.MustCompile(`(?m)^[ \t]{0,3}\[([^\]]+)\]:[ \t]*\S[^\n]*\n?`)
	// Ordinary links that reference a label: [text][label] and shortcut [text].
	// Images have already been replaced by the time these run. The trailing
	// char excludes ':' so a definition line ([label]: url) is not mistaken
	// for a shortcut link.
	fullRefLinkRe  = regexp.MustCompile(`\[([^\]]*)\]\[([^\]]*)\]`)
	shortcutLinkRe = regexp.MustCompile(`\[([^\]]+)\]([^\[(:]|$)`)
)

// normalizeLabel normalizes a reference label the way CommonMark does for
// matching: case-insensitive, internal whitespace collapsed.
func normalizeLabel(label string) string {
	return strings.Join(strings.Fields(strings.ToLower(label)), " ")
}

// SanitizeLLMMarkdown strips markdown image syntax (inline and reference-style)
// from LLM-generated text before it is stored and rendered. Images in the UI
// are never loaded from remote URLs (see the Markdown component), but
// sanitizing server-side as well keeps the stored data safe regardless of the
// render path. Images are replaced by their alt text, so no information is
// silently lost, and ordinary links (inline or reference-style) are unchanged,
// including reference definitions shared with an image label.
func SanitizeLLMMarkdown(s string) string {
	// Repeat until stable: nested ( ![a![b](/one)](/two) ) or adjacent
	// ( ![a]![b] ) images can leave new image syntax after one pass.
	for i := 0; i < 10; i++ {
		next := sanitizeLLMMarkdownOnce(s)
		if next == s {
			return next
		}
		s = next
	}
	return s
}

func sanitizeLLMMarkdownOnce(s string) string {
	// Labels referenced by images, so only their definitions are removed —
	// and only if no ordinary link uses the same label.
	imageLabels := map[string]bool{}
	linkLabels := map[string]bool{}

	s = fullRefImageRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := fullRefImageRe.FindStringSubmatch(m)
		label := parts[2]
		if label == "" {
			label = parts[1] // collapsed reference ![alt][]
		}
		imageLabels[normalizeLabel(label)] = true
		return parts[1]
	})

	s = replaceShortcutImages(s, imageLabels)
	s = inlineImageRe.ReplaceAllString(s, "$1")

	// By now no image syntax remains, so remaining reference-style constructs
	// are ordinary links: record their labels so shared definitions survive.
	s = fullRefLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		parts := fullRefLinkRe.FindStringSubmatch(m)
		label := parts[2]
		if label == "" {
			label = parts[1]
		}
		linkLabels[normalizeLabel(label)] = true
		return m
	})
	for _, m := range shortcutLinkRe.FindAllStringSubmatch(s, -1) {
		linkLabels[normalizeLabel(m[1])] = true
	}

	s = refDefRe.ReplaceAllStringFunc(s, func(m string) string {
		label := normalizeLabel(refDefRe.FindStringSubmatch(m)[1])
		if imageLabels[label] && !linkLabels[label] {
			return ""
		}
		return m
	})

	return s
}

// replaceShortcutImages rewrites ![label] (not followed by ( or [) to its alt
// text, recording the label so its reference definition can be removed later.
func replaceShortcutImages(s string, imageLabels map[string]bool) string {
	matches := shortcutImageRe.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(s[last:m[0]])
		alt := s[m[2]:m[3]]
		imageLabels[normalizeLabel(alt)] = true
		b.WriteString(alt)
		if m[4] != -1 { // re-emit the trailing char captured by the regex
			b.WriteString(s[m[4]:m[5]])
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}
