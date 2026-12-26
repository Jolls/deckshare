package render

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"regexp"
	"strings"
)

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)

func stripHTMLTags(s string) string {
	return htmlTagRe.ReplaceAllString(stripMarks.Replace(s), "")
}

// imgSrcRe extracts an <img>'s src so fieldHasContent can see it as text. [sound:file.mp3]
// already survives stripHTMLTags untouched (it's bracket syntax, not a tag), but an <img> tag
// strips to nothing, and a field that is only an image is extremely common in real templates
// ({{#Flag}}/{{#Map}} gating a card's whole question side on an image field, e.g. the Ultimate
// Geography and BetterVectorMaps shared decks).
var imgSrcRe = regexp.MustCompile(`(?i)<img\b[^>]*\bsrc\s*=\s*["']([^"']*)["'][^>]*>`)

// fieldHasContent reports whether value counts as non-empty for {{#Field}}/{{^Field}} sections
// and {{hint:Field}} -- both documented as "emitted iff the field is non-empty" (§3.1). Anki
// treats a field consisting of only a media reference as non-empty even though it strips to no
// text; a <br>-only or whitespace-only field must still count as empty, so images get their src
// substituted in as a stand-in for "there is content here" before the usual strip-and-trim check.
func fieldHasContent(value string) bool {
	return strings.TrimSpace(stripHTMLTags(imgSrcRe.ReplaceAllString(value, "$1"))) != ""
}

// applyFilters resolves name to a value and applies filters right-to-left over it (§3.3):
// filters[len-1] (nearest the field name) applies first, filters[0] (outermost) applies last.
// type: is only legal as the outermost filter (index 0), followed by any mix of cloze, ci and nc
// (#342); anywhere else, or with another filter, it degrades to inert bracketed text rather than
// failing the whole render (§0.6).
func applyFilters(name string, filters []string, ctx *context) (string, error) {
	raw, ok := lookupName(name, ctx)
	if !ok {
		return html.EscapeString("[unknown field: " + name + "]"), nil
	}
	if len(filters) == 0 {
		return raw, nil
	}

	if filters[0] == "type" {
		return typeFilter(name, raw, filters[1:], ctx)
	}
	for _, f := range filters {
		if f == "type" {
			return html.EscapeString("[unsupported: type: not outermost]"), nil
		}
	}

	value := raw
	for i := len(filters) - 1; i >= 0; i-- {
		value = applyFilter(name, filters[i], value, ctx)
	}
	return value, nil
}

func applyFilter(fieldName, filterName, value string, ctx *context) string {
	switch filterName {
	case "text":
		return textFilter(value)
	case "furigana":
		return furiganaFilter(value, furiganaFull, ctx)
	case "kanji":
		return furiganaFilter(value, furiganaKanjiOnly, ctx)
	case "kana":
		return furiganaFilter(value, furiganaKanaOnly, ctx)
	case "hint":
		return hintFilter(fieldName, value)
	case "cloze":
		return clozeFilter(value, ctx)
	case "tts":
		return "[unsupported: tts]"
	case "cloze-only":
		return "[unsupported: cloze-only]"
	default:
		return html.EscapeString("[unknown filter: " + filterName + "]")
	}
}

// textFilter: HTML stripped, entities decoded, result HTML-escaped -> plain text.
func textFilter(value string) string {
	stripped := stripHTMLTags(value)
	decoded := html.UnescapeString(stripped)
	return html.EscapeString(decoded)
}

type furiganaMode int

const (
	furiganaFull furiganaMode = iota
	furiganaKanjiOnly
	furiganaKanaOnly
)

// furiganaRe matches Anki's "base[reading]" furigana notation.
var furiganaRe = regexp.MustCompile(`([^\s\[\]]+)\[([^\]]+)\]`)

func furiganaFilter(value string, mode furiganaMode, ctx *context) string {
	return furiganaRe.ReplaceAllStringFunc(value, func(m string) string {
		if ctx.isQuestionSide && strings.Contains(m, activeOpen+"[") {
			return m // "[...]" is the cloze's blank, not a reading
		}
		sub := furiganaRe.FindStringSubmatch(stripMarks.Replace(m))
		if sub == nil {
			return m // only cloze marks before the "["
		}
		base, reading := sub[1], sub[2]
		var ruby string
		switch mode {
		case furiganaKanjiOnly:
			ruby = base
		case furiganaKanaOnly:
			ruby = reading
		default:
			ruby = "<ruby>" + base + "<rt>" + reading + "</rt></ruby>"
		}
		// Cloze marks caught in the match go outside the ruby, so a span never splits it.
		rest := strings.TrimLeft(m, clozeMarks)
		var before, after strings.Builder
		before.WriteString(m[:len(m)-len(rest)])
		for _, r := range rest {
			switch mark := string(r); mark {
			case inactiveOpen, activeOpen:
				before.WriteString(mark)
			case inactiveClose, activeClose:
				after.WriteString(mark)
			}
		}
		return before.String() + ruby + after.String()
	})
}

// hintFilter: <details><summary>Field</summary>value</details>; empty field -> nothing.
func hintFilter(fieldName, value string) string {
	if !fieldHasContent(value) {
		return ""
	}
	return "<details><summary>" + html.EscapeString(fieldName) + "</summary>" + value + "</details>"
}

// typeGapRe matches what a typed answer reads as a gap: line breaks, block elements and audio.
var typeGapRe = regexp.MustCompile(`(?i)<br\b[^>]*>|</?(?:div|p|li|ul|ol|tr|td|h[1-6])\b[^>]*>|\[sound:[^\]]*\]`)

// typeExpected is the text a learner has to type for a field: one line, no markup or audio (#226).
// ListText shows the same text, so a rule that is only about typing does not belong here.
func typeExpected(value string) string {
	text := html.UnescapeString(stripHTMLTags(typeGapRe.ReplaceAllString(value, " ")))
	return strings.Join(strings.Fields(text), " ")
}

var soundRe = regexp.MustCompile(`\[sound:([^\]]*)\]`)

// ListText is what a list of notes shows for a field: its text on one line or, when it has none, the
// names of its image and audio files (#351). Plain text, not HTML: the caller escapes it.
func ListText(value string) string {
	if text := typeExpected(value); text != "" {
		return text
	}
	var names []string
	mapImgSrcs(value, func(src string) string {
		names = append(names, decodeFilename(src))
		return src
	})
	for _, m := range soundRe.FindAllStringSubmatch(value, -1) {
		names = append(names, html.UnescapeString(m[1]))
	}
	return strings.Join(names, " ")
}

// typeFilter builds the {{type:Field}} placeholder (architecture.md §8's fourth bullet): no
// HTML is emitted here at all, just an unguessable per-render token the caller splices a real
// <input>/expected-answer widget into post-sanitisation (typeanswer.go). The token must actually
// be unguessable -- a caller could otherwise spoof the splice point with field content -- so a
// rand.Read failure is a hard error, not a silently-degraded placeholder.
//
// modifiers follow type: in the tag, in any order: ci and nc make the comparison ignore case and
// accents, cloze asks for the card's hidden cloze text instead of the whole field (#342).
func typeFilter(fieldName, rawValue string, modifiers []string, ctx *context) (string, error) {
	ta := &TypeAnswer{Field: fieldName}
	cloze := false
	for _, m := range modifiers {
		switch m {
		case "ci":
			ta.IgnoreCase = true
		case "nc":
			ta.IgnoreAccents = true
		case "cloze":
			cloze = true
		default:
			return html.EscapeString("[unsupported: type:" + m + ":" + fieldName + "]"), nil
		}
	}
	if ctx.typeAnswer != nil {
		return html.EscapeString("[duplicate type: " + fieldName + "]"), nil
	}
	if cloze {
		ta.Expected = clozeExpected(rawValue, ctx)
		if ta.Expected == "" {
			return "", nil // nothing on this card to type
		}
	} else {
		ta.Expected = typeExpected(rawValue)
	}
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("render: generating type-answer token: %w", err)
	}
	ta.Placeholder = "DECKSHARETYPEANSWER" + hex.EncodeToString(buf[:]) + "DECKSHAREEND"
	ctx.typeAnswer = ta
	return ta.Placeholder, nil
}
