package render

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRewriteMediaSrcs_ResolvesRelativeFilename(t *testing.T) {
	resolve := func(filename string) (string, bool) {
		if filename == "paris.jpg" {
			return "abc123", true
		}
		return "", false
	}
	got := RewriteMediaSrcs(`<img src="paris.jpg" alt="Paris">`, resolve)
	want := `<img src="/media/abc123?v=` + mediaURLVersion + `" alt="Paris">`
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRewriteMediaSrcs_UnresolvedFilenameLeftAlone(t *testing.T) {
	resolve := func(string) (string, bool) { return "", false }
	got := RewriteMediaSrcs(`<img src="missing.jpg">`, resolve)
	want := `<img src="missing.jpg">`
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRewriteMediaSrcs_AbsoluteURLLeftAlone(t *testing.T) {
	resolve := func(string) (string, bool) {
		t.Fatal("resolve should not be called for an absolute URL")
		return "", false
	}
	got := RewriteMediaSrcs(`<img src="https://example.com/paris.jpg">`, resolve)
	want := `<img src="https://example.com/paris.jpg">`
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRewriteMediaSrcs_NoImgIsNoop(t *testing.T) {
	resolve := func(string) (string, bool) {
		t.Fatal("resolve should not be called when there is no <img>")
		return "", false
	}
	got := RewriteMediaSrcs(`<p>no images here</p>`, resolve)
	if got != `<p>no images here</p>` {
		t.Errorf("got %q, want unchanged input", got)
	}
}

func TestRewriteMediaSrcs_NilResolverIsNoop(t *testing.T) {
	got := RewriteMediaSrcs(`<img src="paris.jpg">`, nil)
	if got != `<img src="paris.jpg">` {
		t.Errorf("got %q, want unchanged input", got)
	}
}

// The sanitiser's URL validation used to drop a src containing a space or a stray "%", and to
// percent-encode non-ASCII names so they no longer matched media_refs. Both sides are checked: the
// answer side's {{FrontSide}} goes through the sanitiser twice.
func TestRenderCard_MediaFilenamesResolve(t *testing.T) {
	tests := []struct{ name, img, stored string }{
		{"plain", `<img src="ug-map-greece.png">`, "ug-map-greece.png"},
		{"self-closing", `<img src="ug-flag-greece.svg" />`, "ug-flag-greece.svg"},
		{"space", `<img src="my cat.jpg">`, "my cat.jpg"},
		{"space, already encoded", `<img src="my%20cat.jpg">`, "my cat.jpg"},
		{"stored name is itself encoded", `<img src="my%20cat.jpg">`, "my%20cat.jpg"},
		{"stored name has an escaped plus", `<img src="a%2Bb.jpg">`, "a%2Bb.jpg"},
		{"stored name has lowercase escapes", `<img src="caf%c3%a9.jpg">`, "caf%c3%a9.jpg"},
		{"stored name has an escaped colon", `<img src="a%3Ab.png">`, "a%3Ab.png"},
		{"non-ASCII", `<img src="猫.png">`, "猫.png"},
		{"decomposed accent", "<img src=\"cafe\u0301.jpg\">", "caf\u00e9.jpg"},
		{"stray percent", `<img src="50%.jpg">`, "50%.jpg"},
		{"parentheses and plus", `<img src="a+b (1).jpg">`, "a+b (1).jpg"},
		{"hash", `<img src="a#b.jpg">`, "a#b.jpg"},
		{"uppercase tag", `<IMG SRC="my cat.jpg">`, "my cat.jpg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := RenderCard(Template{Qfmt: "{{Front}}", Afmt: "{{FrontSide}}"}, note(Field{"Front", tt.img}), 0, false)
			if err != nil {
				t.Fatalf("RenderCard: %v", err)
			}
			resolve := func(filename string) (string, bool) { return "abc123", filename == tt.stored }
			for side, h := range map[string]string{"question": string(c.Question.HTML), "answer": string(c.Answer.HTML)} {
				if got := RewriteMediaSrcs(h, resolve); !strings.Contains(got, `src="/media/abc123?v=`) {
					t.Errorf("%s: %q did not resolve: %q", side, tt.stored, got)
				}
			}
		})
	}
}

// Encoding a src before sanitising must not smuggle a remote URL past imgSrcLocalRe.
func TestSanitiseCardHTML_EncodedRemoteImgSrcStaysLocal(t *testing.T) {
	for _, src := range []string{
		"https://evil.example/x.png", "//evil.example/x.png",
		"https%3A%2F%2Fevil.example/x.png", "https%3A%2F%2Fevil.example%2Fx.png",
		"%2F%2Fevil.example%2Fx.png", `\\evil.example\x.png`, "%5C%5Cevil.example%5Cx.png",
		"javascript%3Aalert(1)", " https://evil.example/x.png",
	} {
		out := sanitiseCardHTML(`<img src="` + src + `">`)
		mapImgSrcs(out, func(got string) string {
			if strings.ContainsAny(got, `:/\`) {
				t.Errorf("src %q sanitised to %q, want no scheme or path separator", src, got)
			}
			return got
		})
	}
}

// An attribute's escaped quotes must survive the post-sanitisation rewrite as escapes.
func TestRewriteMediaSrcs_LeavesOtherMarkupUntouched(t *testing.T) {
	in := `<span title="x&#34; hx-get=&#34;/evil">hi</span>`
	got := RewriteMediaSrcs(`<img src="a.jpg">`+in, func(string) (string, bool) { return "", false })
	if want := `<img src="a.jpg">` + in; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestMediaFilenames(t *testing.T) {
	got := MediaFilenames(
		[]Field{
			{"Front", `<img src="flag.svg" /> text`},
			{"Back", `{{c1::<img src="my%20map.png">}}`},
			{"Image", "photo.jpg"},
			{"Bad", `<img src="caf%E9.jpg"><img src="%00.jpg">`},
		},
		[]Template{{Qfmt: `<img src="_logo.png"><img src="{{Image}}">`, Afmt: `<img src="big_{{text:Image}}">`}},
	)
	for _, want := range []string{"flag.svg", "my map.png", "_logo.png", "photo.jpg", "big_photo.jpg"} {
		if !slices.Contains(got, want) {
			t.Errorf("MediaFilenames = %q, missing %q", got, want)
		}
	}
	for _, name := range got {
		if !utf8.ValidString(name) || strings.Contains(name, "\x00") {
			t.Errorf("MediaFilenames returned %q, which Postgres rejects as text", name)
		}
	}
}
