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

// MediaFilenames returns every name an <img src> in a note's fields or templates could be stored
// under in media_refs, including a src the template builds from a field (<img src="{{Image}}">).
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
		mapImgSrcs(f, func(src string) string {
			names = append(names, mediaNames(strings.TrimSpace(src))...)
			return src
		})
	}
	return names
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
