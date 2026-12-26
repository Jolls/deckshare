package render

import (
	"html"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	nethtml "golang.org/x/net/html"
)

// These bracket a cloze until markClozes turns them into a span. A span written directly would
// break an attribute the cloze sits in. All are Unicode noncharacters, so real field text never
// contains them.
const (
	inactiveOpen  = "\uFDD0"
	inactiveClose = "\uFDD1"
	activeOpen    = "\uFDD2"
	activeClose   = "\uFDD3"

	clozeMarks = inactiveOpen + inactiveClose + activeOpen + activeClose
)

var (
	stripMarks = strings.NewReplacer(inactiveOpen, "", inactiveClose, "", activeOpen, "", activeClose, "")
	spanMarks  = strings.NewReplacer(inactiveOpen, `<span class="cloze-inactive">`, inactiveClose, `</span>`,
		activeOpen, `<span class="cloze">`, activeClose, `</span>`)
)

// markClozes turns the markers in text into spans and drops those inside tags and comments. What looks
// like a tag may be a stray "<", as in "a<b then {{c1::c}}", which would take the cloze and everything up
// to the next ">" with it. A tag that holds a marker is therefore written as text if strayTag says so.
func markClozes(fragment string) string {
	if !strings.ContainsAny(fragment, clozeMarks) {
		return fragment
	}
	var out strings.Builder
	writeText := func(s string) { out.WriteString(spanMarks.Replace(strings.ReplaceAll(s, "<", "&lt;"))) }
	z := nethtml.NewTokenizer(strings.NewReader(fragment))
	for {
		kind := z.Next()
		raw := string(z.Raw())
		switch kind {
		case nethtml.ErrorToken: // what is left: nothing, or a tag that never ends
			if strings.ContainsAny(fragment, clozeMarks) {
				writeText(fragment)
			}
			return out.String()
		case nethtml.TextToken:
			out.WriteString(spanMarks.Replace(raw))
		default:
			end := strayTag(raw)
			if end == 0 || strings.HasPrefix(raw, "<!--") { // "</" and a marker is a comment to the tokenizer too
				out.WriteString(stripMarks.Replace(raw))
				break
			}
			writeText(raw[:end])
			if end < len(raw) { // a real tag may start there
				fragment = fragment[end:]
				z = nethtml.NewTokenizer(strings.NewReader(fragment))
				continue
			}
		}
		fragment = fragment[len(raw):]
	}
}

var (
	quotedValueRe = regexp.MustCompile(`=\s*(?:"[^"]*"|'[^']*')`)
	// One- and two-letter SVG names are left out: "a<b and x=5" is not a tag.
	htmlAttrRe = regexp.MustCompile(`(?i)[\s/"'](?:src|alt|href|class|id|style|title|lang|dir|rel|target|width|height|` +
		`align|valign|(?:col|row)?span|border|color|face|size|fill|stroke|points|viewbox|data-[\w-]+)=`)
)

// strayTag is how much of a tag that holds a marker is really text: 0 for a real tag. It is text up to
// another "<" outside quotes, or all of it if none of its attributes is one HTML has.
func strayTag(raw string) int {
	if !strings.ContainsAny(raw, clozeMarks) {
		return 0
	}
	unquoted := quotedValueRe.ReplaceAllStringFunc(raw, func(v string) string { return strings.Repeat("=", len(v)) })
	if i := strings.LastIndexByte(unquoted, '<'); i > 0 {
		return i
	}
	if htmlAttrRe.MatchString(stripMarks.Replace(unquoted)) {
		return 0
	}
	return len(raw)
}

// clozeSpan is one {{cN::text::hint}} marker in field content.
type clozeSpan struct {
	num        int    // 0 when the marker's number was out of range (c0, or overflow) -- never
	start, end int    // an "active" ordinal, so it always renders as revealed
	text       string // the hidden content, verbatim (may itself contain nested spans)
	hint       string // "" when absent
}

// scanCloze returns every top-level cloze marker in s, in source order. A nested marker (e.g.
// {{c2::...}} inside {{c1::...}}) is returned inside its parent's text, not as a top-level span
// -- recurse into span.text to find it.
func scanCloze(s string) []clozeSpan {
	var spans []clozeSpan
	i := 0
	for i < len(s) {
		rel := strings.Index(s[i:], "{{c")
		if rel < 0 {
			break
		}
		start := i + rel

		j := start + 3
		numStart := j
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j == numStart || j+2 > len(s) || s[j:j+2] != "::" {
			i = start + 3
			continue
		}
		numStr := s[numStart:j]
		contentStart := j + 2

		depth := 0
		sepIdx := -1
		end := -1
		k := contentStart
		for k < len(s) {
			switch {
			case strings.HasPrefix(s[k:], "{{"):
				depth++
				k += 2
			case strings.HasPrefix(s[k:], "}}"):
				if depth == 0 {
					end = k + 2
				} else {
					depth--
					k += 2
				}
			case depth == 0 && sepIdx < 0 && strings.HasPrefix(s[k:], "::"):
				sepIdx = k
				k++
			default:
				k++
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			// Unterminated marker: not a marker at all -- stays literal text (§0.2).
			i = start + 3
			continue
		}

		num := 0
		if v, err := strconv.ParseInt(numStr, 10, 64); err == nil && v >= 1 && v <= math.MaxInt32 {
			num = int(v)
		}

		var text, hint string
		if sepIdx >= 0 {
			text = s[contentStart:sepIdx]
			hint = s[sepIdx+2 : end-2]
		} else {
			text = s[contentStart : end-2]
		}
		spans = append(spans, clozeSpan{num: num, start: start, end: end, text: text, hint: hint})
		i = end
	}
	return spans
}

// ClozeOrdinals returns the distinct cloze numbers appearing in fields, ascending, including
// numbers found in nested markers. A cloze note generates one card per number (architecture.md
// §8). {{c0::...}} and numbers that overflow int32 are ignored -- Anki numbers clozes from 1.
func ClozeOrdinals(fields []string) []int32 {
	seen := map[int32]struct{}{}
	var collect func(s string)
	collect = func(s string) {
		for _, sp := range scanCloze(s) {
			if sp.num >= 1 {
				seen[int32(sp.num)] = struct{}{}
			}
			collect(sp.text)
		}
	}
	for _, f := range fields {
		collect(f)
	}
	if len(seen) == 0 {
		return nil
	}
	ordinals := make([]int32, 0, len(seen))
	for n := range seen {
		ordinals = append(ordinals, n)
	}
	slices.Sort(ordinals)
	return ordinals
}

// clozeFilter renders {{cloze:Field}} per architecture.md §8's rule: the active cloze number
// (ordinal+1) blanks on the question side and reveals highlighted on the answer side; every
// OTHER cloze number reveals its text on BOTH sides, recursively, marked cloze-inactive on a
// cloze note type.
func clozeFilter(value string, ctx *context) string {
	var out strings.Builder
	renderClozeRecursive(value, ctx, &out)
	return out.String()
}

func renderClozeRecursive(s string, ctx *context, out *strings.Builder) {
	pos := 0
	for _, sp := range scanCloze(s) {
		out.WriteString(s[pos:sp.start])
		active := ctx.isCloze && sp.num == int(ctx.ordinal)+1
		switch {
		case active && ctx.isQuestionSide:
			hint := "..."
			if sp.hint != "" {
				hint = html.EscapeString(sp.hint)
			}
			out.WriteString(activeOpen + "[" + hint + "]" + activeClose)
		case active && !ctx.isQuestionSide:
			out.WriteString(activeOpen)
			renderClozeRecursive(sp.text, ctx, out)
			out.WriteString(activeClose)
		case ctx.isCloze:
			out.WriteString(inactiveOpen)
			renderClozeRecursive(sp.text, ctx, out)
			out.WriteString(inactiveClose)
		default:
			renderClozeRecursive(sp.text, ctx, out)
		}
		pos = sp.end
	}
	out.WriteString(s[pos:])
}

// clozeExpected is what a learner types for {{type:cloze:Field}}: the active number's hidden
// text, in source order, comma-separated. Parts that all read the same are asked for once.
func clozeExpected(value string, ctx *context) string {
	var parts []string
	var collect func(s string)
	collect = func(s string) {
		for _, sp := range scanCloze(s) {
			if !ctx.isCloze || sp.num != int(ctx.ordinal)+1 {
				collect(sp.text)
				continue
			}
			// A context with no active cloze reveals any marker nested in the hidden text.
			if part := typeExpected(clozeFilter(sp.text, &context{})); part != "" {
				parts = append(parts, part)
			}
		}
	}
	collect(value)
	if len(slices.Compact(slices.Clone(parts))) == 1 {
		return parts[0]
	}
	return strings.Join(parts, ", ")
}
