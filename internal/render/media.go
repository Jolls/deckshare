package render

import (
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/unicode/norm"
)

// mediaURLVersion is part of every media URL because GET /media/{sha256} is cached as immutable
// for a year: the hash pins the bytes, but not the headers they were served with. Bump it whenever
// internal/http/media.go changes how an existing blob is served, or browsers that already hold the
// old response never see the change (#309).
const mediaURLVersion = "2"

var imgTagRe = regexp.MustCompile(`(?i)<img`)

// urlSafeFilenameRe matches a src that is already a valid URL path segment.
var urlSafeFilenameRe = regexp.MustCompile(`^(?:[A-Za-z0-9._~!$&'()*+,;=@\[\]-]|%[0-9A-Fa-f]{2})+$`)

// fieldTagRe matches {{Field}} and {{filter:Field}}, capturing the field name.
var fieldTagRe = regexp.MustCompile(`\{\{(?:[^{}]*:)?([^{}:]+)\}\}`)

// Where a field, template or stylesheet names a media file. Each regexp's group 1 is the name as
// written, quotes included; soundRe (filters.go) is the fourth place.
var (
	startTagRe  = regexp.MustCompile(`(?i)<[a-z](?:[^>"']|"[^"]*"|'[^']*')*>`)
	mediaAttrRe = regexp.MustCompile(`(?i)[\s"'/](?:src|poster|data|(?:xlink:)?href)\s*=\s*("[^"]*"|'[^']*'|[^\s"'>]+)`)
	cssImportRe = regexp.MustCompile(`(?i)@import\s*("[^"]*"|'[^']*')`)
	cssURLRe    = regexp.MustCompile(`(?i)url\(\s*("[^"]*"|'[^']*'|[^)"'\s]+)\s*\)`)
)

// MediaResolver looks up the blob stored for an Anki media filename, as extracted from an
// <img src="filename.jpg"> the .apkg import left untouched in note field HTML (§7). ok is false
// when the import never saw that filename on this deck.
type MediaResolver func(filename string) (sha256 string, ok bool)

// RewriteMediaSrcs rewrites every relative <img src="..."> in already-rendered, sanitised card
// HTML to the /media/{sha256} route (docs/routes.md, Media section). Anki fields reference media
// by bare filename; resolve maps that filename (see mediaNames) to its content-addressed blob. An
// absolute URL is left alone (not an Anki media reference); an unresolved filename is left alone
// too, so the <img> 404s harmlessly instead of being silently hidden.
func RewriteMediaSrcs(cardHTML string, resolve MediaResolver) string {
	if resolve == nil {
		return cardHTML
	}
	return mapImgSrcs(cardHTML, func(src string) string {
		if isAbsoluteURL(src) {
			return src
		}
		for _, name := range mediaNames(src) {
			if sha, ok := resolve(name); ok {
				return "/media/" + sha + "?v=" + mediaURLVersion
			}
		}
		return src
	})
}

// MediaFilenames returns every name a media reference in a note's fields or templates could be stored
// under in media_refs, including one the template builds from a field (<img src="{{Image}}">).
// Names that aren't media references are included too; they just match no row.
func MediaFilenames(fields []Field, templates []Template) []string {
	values := make(map[string]string, len(fields))
	fragments := make([]string, 0, len(fields)+2*len(templates))
	for _, f := range fields {
		values[f.Name] = f.Value
		fragments = append(fragments, f.Value)
	}
	for _, t := range templates {
		for _, side := range []string{t.Qfmt, t.Afmt} {
			fragments = append(fragments, fieldTagRe.ReplaceAllStringFunc(side, func(tag string) string {
				if v, ok := values[strings.TrimSpace(fieldTagRe.FindStringSubmatch(tag)[1])]; ok {
					return v
				}
				return tag
			}))
		}
	}

	names := []string{}
	for _, f := range fragments {
		names = append(names, MediaNamesIn(f)...)
	}
	return names
}

// MediaNamesIn returns every name a media reference in text could be stored under in media_refs. text
// is a field, a template side or a stylesheet.
func MediaNamesIn(text string) []string {
	var names []string
	mapMediaRefs(text, func(ref string) string {
		names = append(names, refNames(ref)...)
		return ref
	})
	// The regexps skip a tag with a stray quote (<img src="a.jpg"">), which browsers and
	// RewriteMediaSrcs still read.
	mapImgSrcs(text, func(src string) string {
		names = append(names, mediaNames(strings.TrimSpace(src))...)
		return src
	})
	return names
}

// RenameMediaRefs adds a suffix to the file name in each media reference in text. suffix returns what to
// add for a file, or false for a name that is not one. Only the name's own spelling is touched, so
// whatever escapes it has are kept.
func RenameMediaRefs(text string, suffix func(name string) (string, bool)) string {
	return mapMediaRefs(text, func(ref string) string { return RenameMediaRef(ref, suffix) })
}

// RenameMediaRef is RenameMediaRefs for text that is nothing but one reference, such as a field a
// template puts inside <img src="{{Image}}">.
func RenameMediaRef(ref string, suffix func(name string) (string, bool)) string {
	for _, part := range refParts(ref) {
		for _, name := range partNames(part) {
			if s, ok := suffix(name); ok {
				return AddNameSuffix(part, s) + ref[len(part):]
			}
		}
	}
	return ref
}

// AddNameSuffix puts suffix before the extension: "cat.jpg" and "-2" make "cat-2.jpg".
func AddNameSuffix(name, suffix string) string {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		i = len(name)
	}
	return name[:i] + suffix + name[i:]
}

// refParts lists the parts of a reference that could be its file name: all of it, or what comes before a
// "?" or "#" (font.eot?#iefix, icons.svg#star). A name can contain either, so every cut is a candidate.
func refParts(ref string) []string {
	parts := []string{ref}
	for i, c := range ref {
		if c == '?' || c == '#' {
			parts = append(parts, ref[:i])
		}
	}
	return parts
}

// refNames is mediaNames for a reference as it is spelled in markup.
func refNames(ref string) []string {
	var names []string
	for _, part := range refParts(ref) {
		names = append(names, partNames(part)...)
	}
	return names
}

func partNames(part string) []string {
	return mediaNames(strings.Trim(html.UnescapeString(part), " \t\r\n\"'"))
}

// mapMediaRefs replaces each media reference in text with f(reference), leaving everything else
// byte-for-byte: tag attributes, [sound:...] and CSS url(...) or @import "...". f gets the reference as spelled, without
// its surrounding quotes. Regexps rather than mapImgSrcs's tokenizer, which rewrites a whole tag and
// would mangle the {{...}} a template can have inside one.
func mapMediaRefs(text string, f func(ref string) string) string {
	text = startTagRe.ReplaceAllStringFunc(text, func(tag string) string { return mapGroup(mediaAttrRe, tag, f) })
	text = mapGroup(soundRe, text, f)
	text = mapGroup(cssImportRe, text, f)
	return mapGroup(cssURLRe, text, f)
}

// mapGroup replaces group 1 of every match of re in s with f(group 1), less any quotes around it.
func mapGroup(re *regexp.Regexp, s string, f func(string) string) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if matches == nil {
		return s
	}
	var out strings.Builder
	last := 0
	for _, m := range matches {
		start, end := m[2], m[3]
		if end-start >= 2 && (s[start] == '"' || s[start] == '\'') && s[end-1] == s[start] {
			start, end = start+1, end-1
		}
		out.WriteString(s[last:start])
		out.WriteString(f(s[start:end]))
		last = end
	}
	out.WriteString(s[last:])
	return out.String()
}

// mediaNames lists the filenames src may refer to, in lookup order: as written, then
// percent-decoded. Both are NFC-normalised the way collectMedia normalised them at import time
// (internal/apkg/media.go). A decoding Postgres could not store as text ("caf%E9.jpg" is Latin-1)
// can't be a stored filename, and would fail any query it was passed to, so it is left out.
func mediaNames(src string) []string {
	names := []string{norm.NFC.String(src)}
	if d := decodeFilename(src); d != src && utf8.ValidString(d) && !strings.Contains(d, "\x00") {
		names = append(names, norm.NFC.String(d))
	}
	return names
}

// encodeLocalImgSrcs percent-encodes bare-filename <img src> values so they survive the URL
// validation in cardPolicy, which drops any src with a space or a stray "%". It runs before
// sanitisation and decides nothing about safety: a src containing ":" or "/" is passed through for
// imgSrcLocalRe to drop. A src that is already URL-safe keeps its exact spelling, since the stored
// filename may itself contain escapes; that also makes this idempotent, which {{FrontSide}} needs
// because it is sanitised twice.
func encodeLocalImgSrcs(raw string) string {
	return mapImgSrcs(raw, func(src string) string {
		src = strings.TrimSpace(src)
		if strings.ContainsAny(src, ":/") || urlSafeFilenameRe.MatchString(src) {
			return src
		}
		return url.PathEscape(decodeFilename(src))
	})
}

func decodeFilename(src string) string {
	if decoded, err := url.PathUnescape(src); err == nil {
		return decoded
	}
	return src // a literal "%", e.g. "50%.jpg"
}

// mapImgSrcs replaces each <img src> value with f(value), leaving all other markup byte-for-byte.
func mapImgSrcs(fragment string, f func(src string) string) string {
	if !imgTagRe.MatchString(fragment) {
		return fragment
	}

	var out strings.Builder
	z := html.NewTokenizer(strings.NewReader(fragment))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return out.String()
		case html.StartTagToken, html.SelfClosingTagToken:
			raw := string(z.Raw()) // copied first: Token may modify the buffer Raw points into
			tok := z.Token()
			if tok.Data != "img" {
				out.WriteString(raw)
				continue
			}
			for i, a := range tok.Attr {
				if a.Key == "src" {
					tok.Attr[i].Val = f(a.Val)
				}
			}
			out.WriteString(tok.String())
		default:
			out.Write(z.Raw())
		}
	}
}

func isAbsoluteURL(raw string) bool {
	u, err := url.Parse(raw)
	return err != nil || u.IsAbs()
}
