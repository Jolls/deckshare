package render

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

func note(fields ...Field) Note {
	return Note{Fields: fields, Tags: []string{"tag1", "tag2"}, NoteType: "Basic", Deck: "Parent::Child", Subdeck: "Child"}
}

func TestRenderCard_FieldPlain(t *testing.T) {
	c, err := RenderCard(Template{Name: "Card 1", Qfmt: "{{Front}}", Afmt: "{{Back}}"},
		note(Field{"Front", "hello"}, Field{"Back", "world"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "hello" {
		t.Errorf("question = %q", c.Question.HTML)
	}
	if string(c.Answer.HTML) != "world" {
		t.Errorf("answer = %q", c.Answer.HTML)
	}
}

func TestRenderCard_FieldHTMLPassthrough(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{Front}}", Afmt: "{{Back}}"},
		note(Field{"Front", "<b>bold</b>"}, Field{"Back", ""}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "<b>bold</b>" {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_UnknownFieldName(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{Missing}}", Afmt: "{{Back}}"}, note(Field{"Back", "x"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), "[unknown field: Missing]") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_SpecialTags(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{Type}}/{{Deck}}/{{Subdeck}}/{{Tags}}/{{Card}}", Afmt: "{{Back}}"},
		note(Field{"Back", "x"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	want := "Basic/Parent::Child/Child/tag1 tag2/"
	if !strings.HasPrefix(string(c.Question.HTML), want) {
		t.Errorf("question = %q, want prefix %q", c.Question.HTML, want)
	}
}

func TestRenderCard_SectionTruthy(t *testing.T) {
	tmpl := Template{Qfmt: "{{#Front}}yes{{/Front}}{{^Front}}no{{/Front}}", Afmt: "{{Back}}"}
	c, err := RenderCard(tmpl, note(Field{"Front", "x"}, Field{"Back", ""}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "yes" {
		t.Errorf("question = %q, want yes", c.Question.HTML)
	}

	c2, err := RenderCard(tmpl, note(Field{"Front", ""}, Field{"Back", ""}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c2.Question.HTML) != "no" {
		t.Errorf("question = %q, want no", c2.Question.HTML)
	}
}

func TestRenderCard_SectionWhitespaceAndHTMLOnlyIsEmpty(t *testing.T) {
	tmpl := Template{Qfmt: "{{#Front}}yes{{/Front}}", Afmt: "{{Back}}"}
	c, err := RenderCard(tmpl, note(Field{"Front", "<br> \n "}, Field{"Back", ""}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "" {
		t.Errorf("question = %q, want empty (whitespace/HTML-only field is falsy)", c.Question.HTML)
	}
}

func TestRenderCard_SectionImageOnlyFieldIsTruthy(t *testing.T) {
	// A field that is only an <img> tag strips to no text at all, but Anki still counts it as
	// present -- otherwise a real template like {{#Map}}...{{/Map}} gating a card's whole
	// question on an image field (Ultimate Geography, BetterVectorMaps) would render blank.
	tmpl := Template{Qfmt: "{{#Front}}yes{{/Front}}", Afmt: "{{Back}}"}
	c, err := RenderCard(tmpl, note(Field{"Front", `<img src="map.png">`}, Field{"Back", ""}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "yes" {
		t.Errorf("question = %q, want yes (image-only field is non-empty)", c.Question.HTML)
	}
}

func TestRenderCard_SectionNested(t *testing.T) {
	tmpl := Template{Qfmt: "{{#A}}{{#B}}both{{/B}}{{/A}}", Afmt: "x"}
	c, err := RenderCard(tmpl, note(Field{"A", "1"}, Field{"B", "1"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "both" {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_SectionCNActiveInactive(t *testing.T) {
	tmpl := Template{Qfmt: "{{#c1}}active{{/c1}}{{^c1}}inactive{{/c1}}", Afmt: "x"}
	c, err := RenderCard(tmpl, note(Field{"Text", "{{c1::x}}"}), 0, true) // ordinal 0 -> cloze number 1
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "active" {
		t.Errorf("question = %q, want active", c.Question.HTML)
	}

	c2, err := RenderCard(tmpl, note(Field{"Text", "{{c1::x}}"}), 1, true) // ordinal 1 -> cloze number 2, not 1
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c2.Question.HTML) != "inactive" {
		t.Errorf("question = %q, want inactive", c2.Question.HTML)
	}
}

func TestRenderCard_SectionUnclosed(t *testing.T) {
	_, err := RenderCard(Template{Qfmt: "{{#A}}x", Afmt: "y"}, note(), 0, false)
	if !errors.Is(err, ErrUnclosedSection) {
		t.Fatalf("err = %v, want ErrUnclosedSection", err)
	}
}

func TestRenderCard_SectionMismatchedClose(t *testing.T) {
	_, err := RenderCard(Template{Qfmt: "{{#A}}x{{/B}}", Afmt: "y"}, note(), 0, false)
	if !errors.Is(err, ErrSectionMismatch) {
		t.Fatalf("err = %v, want ErrSectionMismatch", err)
	}
}

func TestRenderCard_SectionCloseWithoutOpen(t *testing.T) {
	_, err := RenderCard(Template{Qfmt: "x{{/A}}", Afmt: "y"}, note(), 0, false)
	if !errors.Is(err, ErrSectionMismatch) {
		t.Fatalf("err = %v, want ErrSectionMismatch", err)
	}
}

func TestRenderCard_MalformedSectionInFalseBranchStillErrors(t *testing.T) {
	// The false branch of {{^Front}} is never emitted, but its unclosed {{#X}} inside must
	// still be a structural error (§3.1): a template that only breaks for some notes is worse.
	_, err := RenderCard(Template{Qfmt: "{{^Front}}{{#X}}oops{{/Front}}", Afmt: "y"},
		note(Field{"Front", "present"}), 0, false)
	if err == nil {
		t.Fatal("expected a structural error from the unreached branch")
	}
}

func TestRenderCard_FrontSideBasic(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{Front}}", Afmt: "{{FrontSide}}<hr>{{Back}}"},
		note(Field{"Front", "Q"}, Field{"Back", "A"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Answer.HTML) != "Q<hr>A" {
		t.Errorf("answer = %q", c.Answer.HTML)
	}
}

func TestRenderCard_FrontSideOnQuestionSideUnsupported(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{FrontSide}}", Afmt: "x"}, note(), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), "[unsupported: FrontSide on the question side]") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_FilterText(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{text:Front}}", Afmt: "x"},
		note(Field{"Front", "<b>bold</b> &amp; more"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if strings.Contains(string(c.Question.HTML), "<b>") {
		t.Errorf("text filter left HTML tags: %q", c.Question.HTML)
	}
	if !strings.Contains(string(c.Question.HTML), "bold") || !strings.Contains(string(c.Question.HTML), "&amp;") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_FilterFurigana(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{furigana:Front}}", Afmt: "x"},
		note(Field{"Front", "漢字[かんじ]"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	want := "<ruby>漢字<rt>かんじ</rt></ruby>"
	if string(c.Question.HTML) != want {
		t.Errorf("question = %q, want %q", c.Question.HTML, want)
	}
}

func TestRenderCard_FilterKanjiKana(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{kanji:Front}}", Afmt: "{{kana:Front}}"},
		note(Field{"Front", "漢字[かんじ]"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "漢字" {
		t.Errorf("kanji = %q", c.Question.HTML)
	}
	if string(c.Answer.HTML) != "かんじ" {
		t.Errorf("kana = %q", c.Answer.HTML)
	}
}

func TestRenderCard_FilterHint(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{hint:Front}}", Afmt: "x"}, note(Field{"Front", "the hint"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), "<summary>Front</summary>") {
		t.Errorf("question = %q", c.Question.HTML)
	}
	if !strings.Contains(string(c.Question.HTML), "the hint") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_FilterHintEmptyField(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{hint:Front}}", Afmt: "x"}, note(Field{"Front", ""}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "" {
		t.Errorf("question = %q, want empty", c.Question.HTML)
	}
}

func TestRenderCard_FilterHintImageOnlyField(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{hint:Front}}", Afmt: "x"}, note(Field{"Front", `<img src="x.jpg">`}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), "<summary>Front</summary>") {
		t.Errorf("question = %q, want a hint disclosure (image-only field is non-empty)", c.Question.HTML)
	}
}

func TestRenderCard_FilterChainedTextCloze(t *testing.T) {
	// {{text:cloze:Text}}: cloze applies first (nearest the name), text applies to its output.
	c, err := RenderCard(Template{Qfmt: "{{text:cloze:Text}}", Afmt: "x"},
		note(Field{"Text", "a <b>{{c1::hidden}}</b> b"}), 0, true)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if strings.Contains(string(c.Question.HTML), "<b>") || strings.Contains(string(c.Question.HTML), "<span") {
		t.Errorf("text filter should have stripped the cloze span's HTML: %q", c.Question.HTML)
	}
}

func TestRenderCard_FilterUnknownName(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{bogus:Front}}", Afmt: "x"}, note(Field{"Front", "x"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), "[unknown filter: bogus]") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_FilterUnsupportedTTS(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{tts:Front}}", Afmt: "x"}, note(Field{"Front", "x"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), "[unsupported: tts]") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_ClozeSingleFrontAndBack(t *testing.T) {
	tmpl := Template{Qfmt: "{{cloze:Text}}", Afmt: "{{cloze:Text}}"}
	c, err := RenderCard(tmpl, note(Field{"Text", "the {{c1::answer}} here"}), 0, true)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), `<span class="cloze">[...]</span>`) {
		t.Errorf("question = %q", c.Question.HTML)
	}
	if !strings.Contains(string(c.Answer.HTML), `<span class="cloze">answer</span>`) {
		t.Errorf("answer = %q", c.Answer.HTML)
	}
}

func TestRenderCard_ClozeWithHintFront(t *testing.T) {
	tmpl := Template{Qfmt: "{{cloze:Text}}", Afmt: "x"}
	c, err := RenderCard(tmpl, note(Field{"Text", "{{c1::answer::a hint}}"}), 0, true)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), `[a hint]`) {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

// The §8 rule's own fixture: the non-active numbers must appear as text on BOTH sides.
func TestRenderCard_ClozeMultiActiveBlankedOthersRevealed(t *testing.T) {
	tmpl := Template{Qfmt: "{{cloze:Text}}", Afmt: "{{cloze:Text}}"}
	c, err := RenderCard(tmpl, note(Field{"Text", "{{c1::one}} and {{c2::two}}"}), 0, true) // active = c1
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), "[...]") {
		t.Errorf("active cloze not blanked on question: %q", c.Question.HTML)
	}
	if !strings.Contains(string(c.Question.HTML), "two") {
		t.Errorf("inactive cloze not revealed on question: %q", c.Question.HTML)
	}
	if !strings.Contains(string(c.Answer.HTML), "one") || !strings.Contains(string(c.Answer.HTML), "two") {
		t.Errorf("both clozes should be revealed on answer: %q", c.Answer.HTML)
	}
}

func TestRenderCard_ClozeNested(t *testing.T) {
	tmpl := Template{Qfmt: "{{cloze:Text}}", Afmt: "{{cloze:Text}}"}
	c, err := RenderCard(tmpl, note(Field{"Text", "{{c1::a {{c2::b}}}}"}), 1, true) // active = c2
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	// c1 (inactive) revealed, recursing into its nested c2 (active) which blanks.
	if !strings.Contains(string(c.Question.HTML), "a") || !strings.Contains(string(c.Question.HTML), "[...]") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_ClozeUnterminatedMarkerIsLiteral(t *testing.T) {
	tmpl := Template{Qfmt: "{{cloze:Text}}", Afmt: "x"}
	c, err := RenderCard(tmpl, note(Field{"Text", "{{c1:not a marker}}"}), 0, true)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), "not a marker") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_ClozeFilterOnNonClozeNoteTypeRevealsAll(t *testing.T) {
	tmpl := Template{Qfmt: "{{cloze:Text}}", Afmt: "x"}
	c, err := RenderCard(tmpl, note(Field{"Text", "{{c1::x}}"}), 0, false) // isCloze=false
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if strings.Contains(string(c.Question.HTML), "[...]") {
		t.Errorf("non-cloze note type must never blank: %q", c.Question.HTML)
	}
	if !strings.Contains(string(c.Question.HTML), "x") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_TypeQuestionSidePlaceholderOnly(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{type:Front}}", Afmt: "{{Front}}"}, note(Field{"Front", "answer"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if c.Question.Type == nil {
		t.Fatal("Question.Type should be set")
	}
	if strings.Contains(string(c.Question.HTML), "<") {
		t.Errorf("question side should contain no HTML, only the placeholder: %q", c.Question.HTML)
	}
}

func TestRenderCard_TypeExpectedStripsHTML(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{type:Front}}", Afmt: "x"}, note(Field{"Front", "<b>answer</b>"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if c.Question.Type.Expected != "answer" {
		t.Errorf("Expected = %q, want %q", c.Question.Type.Expected, "answer")
	}
}

func TestRenderCard_TypeDuplicateOnOneSide(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{type:Front}}{{type:Front}}", Afmt: "x"}, note(Field{"Front", "x"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Question.HTML), "[duplicate type: Front]") {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_FrontSideCarriesTypePlaceholder(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{type:Front}}", Afmt: "{{FrontSide}}<hr>{{Back}}"},
		note(Field{"Front", "ans"}, Field{"Back", "b"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if c.Answer.Type == nil {
		t.Fatal("Answer.Type should be adopted from the question side via FrontSide")
	}
	if c.Answer.Type.Placeholder != c.Question.Type.Placeholder {
		t.Error("answer side's placeholder should be identical to the question's, not a fresh nonce")
	}
}

func TestRenderCard_SanitisesAssembledHTML(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "<div>{{Front}}", Afmt: "{{Front}}</div><script>alert(1)</script>{{Back}}"},
		note(Field{"Front", ""}, Field{"Back", "safe"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if strings.Contains(string(c.Answer.HTML), "<script") || strings.Contains(string(c.Answer.HTML), "alert(1)") {
		t.Errorf("answer = %q", c.Answer.HTML)
	}
}

// The expected answer is what a learner can type (#226): a line break is a space, and audio isn't text.
func TestRenderCard_TypeExpectedIsTypable(t *testing.T) {
	for _, tt := range []struct{ value, want string }{
		{"New York<br>USA", "New York USA"},
		{"New York<br />USA", "New York USA"},
		{"<div>New York</div><div>USA</div>", "New York USA"},
		{"New&nbsp;York", "New York"},
		{"perro[sound:perro.mp3]", "perro"},
		{"<b>per</b>ro", "perro"},
		{"a [b] c", "a [b] c"},
	} {
		c, err := RenderCard(Template{Qfmt: "{{type:Front}}", Afmt: "x"}, note(Field{"Front", tt.value}), 0, false)
		if err != nil {
			t.Fatalf("RenderCard(%q): %v", tt.value, err)
		}
		if got := c.Question.Type.Expected; got != tt.want {
			t.Errorf("Expected for %q = %q, want %q", tt.value, got, tt.want)
		}
	}
}

func TestTypeFilter_UnsupportedCombinations(t *testing.T) {
	for _, tt := range []struct{ tmpl, want string }{
		{"{{type:text:Front}}", "[unsupported: type:text:Front]"},
		{"{{text:type:Front}}", "[unsupported: type: not outermost]"},
	} {
		c, err := RenderCard(Template{Qfmt: tt.tmpl, Afmt: "x"}, note(Field{"Front", "x"}), 0, false)
		if err != nil {
			t.Fatalf("RenderCard(%q): %v", tt.tmpl, err)
		}
		if got := string(c.Question.HTML); got != tt.want {
			t.Errorf("%s = %q, want %q", tt.tmpl, got, tt.want)
		}
		if c.Question.Type != nil {
			t.Errorf("%s asked for an answer box", tt.tmpl)
		}
	}
}

// #342: ci, nc and cloze after type:, in any order, on either side.
func TestTypeFilter_Modifiers(t *testing.T) {
	for _, tt := range []struct {
		filters                   string
		ignoreCase, ignoreAccents bool
		want                      string
	}{
		{"type:ci", true, false, "the {{c1::Élan}}"},
		{"type:nc", false, true, "the {{c1::Élan}}"},
		{"type:nc:ci", true, true, "the {{c1::Élan}}"},
		{"type:ci:nc", true, true, "the {{c1::Élan}}"},
		{"type:ci:ci", true, false, "the {{c1::Élan}}"},
		{"type:cloze", false, false, "Élan"},
		{"type:cloze:ci", true, false, "Élan"},
		{"type:ci:cloze", true, false, "Élan"},
		{"type:nc:cloze:ci", true, true, "Élan"},
	} {
		tag := "{{" + tt.filters + ":Text}}"
		c, err := RenderCard(Template{Qfmt: tag, Afmt: tag}, note(Field{"Text", "the {{c1::Élan}}"}), 0, true)
		if err != nil {
			t.Fatalf("RenderCard(%q): %v", tag, err)
		}
		for side, r := range map[string]Rendered{"question": c.Question, "answer": c.Answer} {
			if r.Type == nil {
				t.Errorf("%s %s: no answer box, got %q", tag, side, r.HTML)
				continue
			}
			if r.Type.IgnoreCase != tt.ignoreCase || r.Type.IgnoreAccents != tt.ignoreAccents || r.Type.Expected != tt.want {
				t.Errorf("%s %s = %+v, want ignoreCase=%v ignoreAccents=%v Expected=%q",
					tag, side, *r.Type, tt.ignoreCase, tt.ignoreAccents, tt.want)
			}
		}
	}
}

func TestTypeFilter_ClozeExpected(t *testing.T) {
	for _, tt := range []struct{ name, value, want string }{
		{"one part", "the {{c1::answer}} here", "answer"},
		{"hint left out", "{{c1::answer::a hint}}", "answer"},
		{"markup stripped", "{{c1::<b>an</b>swer&nbsp;two[sound:a.mp3]}}", "answer two"},
		{"several parts", "{{c1::one}} and {{c1::two}}", "one, two"},
		{"same part twice", "{{c1::one}} and {{c1::<i>one</i>}}", "one"},
		{"repeat among others", "{{c1::a}} {{c1::b}} {{c1::a}}", "a, b, a"},
		{"other numbers left out", "{{c2::no}} {{c1::yes}} {{c3::no}}", "yes"},
		{"other number inside", "{{c1::big {{c2::red::hue}} dog}}", "big red dog"},
		{"inside another number", "{{c2::big {{c1::red}} dog}}", "red"},
		{"empty part left out", "{{c1::<br>}} {{c1::two}}", "two"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, err := RenderCard(Template{Qfmt: "{{type:cloze:Text}}", Afmt: "x"}, note(Field{"Text", tt.value}), 0, true)
			if err != nil {
				t.Fatalf("RenderCard: %v", err)
			}
			if c.Question.Type == nil {
				t.Fatalf("no answer box, got %q", c.Question.HTML)
			}
			if got := c.Question.Type.Expected; got != tt.want {
				t.Errorf("Expected = %q, want %q", got, tt.want)
			}
		})
	}
}

// With no hidden text to type, type:cloze shows nothing rather than a box no answer can satisfy.
func TestTypeFilter_ClozeWithNothingHidden(t *testing.T) {
	for _, tt := range []struct {
		name, value string
		isCloze     bool
	}{
		{"another card's number", "{{c2::no}} plain", true},
		{"only audio hidden", "{{c1::[sound:a.mp3]}}", true},
		{"not a cloze note type", "{{c1::no}}", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tmpl := Template{Qfmt: "Q{{type:cloze:Text}}", Afmt: "{{FrontSide}}A"}
			c, err := RenderCard(tmpl, note(Field{"Text", tt.value}), 0, tt.isCloze)
			if err != nil {
				t.Fatalf("RenderCard: %v", err)
			}
			if c.Question.Type != nil || c.Answer.Type != nil {
				t.Error("asked for an answer")
			}
			if c.Question.HTML != "Q" || c.Answer.HTML != "QA" {
				t.Errorf("question = %q, answer = %q, want Q and QA", c.Question.HTML, c.Answer.HTML)
			}
		})
	}
}

func TestListText(t *testing.T) {
	for _, tc := range []struct{ name, value, want string }{
		{"formatting and entities", "<b>AT&amp;T</b>&nbsp;history", "AT&T history"},
		{"an escaped entity decodes once", "&amp;lt;", "&lt;"},
		{"one line", "<div>one</div><div>two<br>three</div>\nfour", "one two three four"},
		{"media beside text is left out", `Hund [sound:hund.mp3]<img src="hund.png">`, "Hund"},
		{"image only", `<div><img class="x" src="map france.png"></div>`, "map france.png"},
		{"unquoted filename", `<img src=map.png><img src=b.png class=x>`, "map.png b.png"},
		{"percent-encoded filename", `<img src="map%20france.png">`, "map france.png"},
		{"apostrophe in a filename", `<img src="it's.jpg">`, "it's.jpg"},
		{"sound only", "[sound:hund.mp3]", "hund.mp3"},
		{"several files", `<img src="a.png"><img src='b.png'>[sound:c.mp3]`, "a.png b.png c.mp3"},
		{"cloze marker kept", "The {{c1::<i>cat</i>}} sat", "The {{c1::cat}} sat"},
		{"nothing at all", "<br>", ""},
	} {
		if got := ListText(tc.value); got != tc.want {
			t.Errorf("%s: ListText(%q) = %q, want %q", tc.name, tc.value, got, tc.want)
		}
	}
}

// Inactive clozes inside an attribute stay bare text (#257).
func TestRenderCard_ClozeInactiveInAttribute(t *testing.T) {
	for _, tc := range []struct{ name, tmpl, field, want string }{
		{"href", "{{cloze:Text}}", `<a href="https://e.com/{{c2::a}}">l</a>`, `href="https://e.com/a"`},
		{"alt", "{{cloze:Text}}", `<img src="x.jpg" alt="{{c2::a}}">`, `alt="a"`},
		{"src", "{{cloze:Text}}", `<img src="{{c2::my pic}}.jpg">`, `src="my%20pic.jpg"`},
		{"template attribute", `<a href="{{cloze:Text}}">l</a>`, `{{c2::https://e.com}}`, `href="https://e.com"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := RenderCard(Template{Qfmt: tc.tmpl, Afmt: tc.tmpl}, note(Field{"Text", tc.field}), 0, true)
			if err != nil {
				t.Fatalf("RenderCard: %v", err)
			}
			for _, side := range []string{string(c.Question.HTML), string(c.Answer.HTML)} {
				if !strings.Contains(side, tc.want) {
					t.Errorf("side = %q, want %q", side, tc.want)
				}
			}
		})
	}
}

func TestRenderCard_ClozeInactiveThroughFilters(t *testing.T) {
	question := func(t *testing.T, qfmt, field string) string {
		t.Helper()
		c, err := RenderCard(Template{Qfmt: qfmt, Afmt: "x"}, note(Field{"Text", field}), 0, true)
		if err != nil {
			t.Fatalf("RenderCard: %v", err)
		}
		return string(c.Question.HTML)
	}
	if got := question(t, "{{text:cloze:Text}}", "{{c1::a}} <b>{{c2::b}}</b>"); got != "[...] b" {
		t.Errorf("text: question = %q", got)
	}
	for _, field := range []string{"{{c2::}}", "{{c2::<br>}}"} {
		if got := question(t, "{{hint:cloze:Text}}", field); got != "" {
			t.Errorf("hint %q: question = %q, want empty", field, got)
		}
	}
	for _, field := range []string{"{{c2::漢字}}[かんじ]", "{{c2::字[じ]}}"} {
		got := question(t, "{{furigana:cloze:Text}}", field)
		if !regexp.MustCompile(`<ruby>[^<]+<rt>[^<]+</rt></ruby>`).MatchString(got) {
			t.Errorf("furigana %q: question = %q", field, got)
		}
	}
	if got := question(t, "{{furigana:cloze:Text}}", "{{c2::漢字 }}[x]"); !strings.Contains(got, "[x]") {
		t.Errorf("furigana with no base: question = %q", got)
	}
}

func TestRenderCard_ClozeNonClozeTypeHasNoSpans(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{cloze:Text}}", Afmt: "{{cloze:Text}}"},
		note(Field{"Text", "{{c1::a {{c2::b}}}}"}), 0, false)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if string(c.Question.HTML) != "a b" || string(c.Answer.HTML) != "a b" {
		t.Errorf("question = %q, answer = %q", c.Question.HTML, c.Answer.HTML)
	}
}

func TestRenderCard_ClozeInactiveMarked(t *testing.T) {
	const field = "{{c1::Paris is the capital of {{c2::France}}}}, which lies in {{c3::Europe}}."
	c, err := RenderCard(Template{Qfmt: "{{cloze:Text}}", Afmt: "{{cloze:Text}}"}, note(Field{"Text", field}), 0, true)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	const answer = `<span class="cloze">Paris is the capital of <span class="cloze-inactive">France</span></span>, which lies in <span class="cloze-inactive">Europe</span>.`
	if string(c.Answer.HTML) != answer {
		t.Errorf("answer = %q", c.Answer.HTML)
	}
	const question = `<span class="cloze">[...]</span>, which lies in <span class="cloze-inactive">Europe</span>.`
	if string(c.Question.HTML) != question {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_ClozeActiveInsideInactive(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{cloze:Text}}", Afmt: "x"}, note(Field{"Text", "{{c1::a {{c2::b}}}}"}), 1, true)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	const want = `<span class="cloze-inactive">a <span class="cloze">[...]</span></span>`
	if string(c.Question.HTML) != want {
		t.Errorf("question = %q", c.Question.HTML)
	}
}

func TestRenderCard_ClozeInactiveViaFrontSide(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "{{cloze:Text}}", Afmt: "{{FrontSide}}"}, note(Field{"Text", "{{c1::a}} {{c2::b}}"}), 0, true)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	if !strings.Contains(string(c.Answer.HTML), `<span class="cloze-inactive">b</span>`) {
		t.Errorf("answer = %q", c.Answer.HTML)
	}
}

func TestRenderCard_ClozeInactiveFurigana(t *testing.T) {
	c, err := RenderCard(Template{Qfmt: "x", Afmt: "{{furigana:cloze:Text}}"}, note(Field{"Text", "{{c2::漢字}}[かんじ]"}), 0, true)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	const want = `<span class="cloze-inactive"><ruby>漢字<rt>かんじ</rt></ruby></span>`
	if string(c.Answer.HTML) != want {
		t.Errorf("answer = %q", c.Answer.HTML)
	}
}

// renderCloze renders card 1 of a cloze note, with one format for both sides.
func renderCloze(t *testing.T, format, field string) (question, answer string) {
	t.Helper()
	c, err := RenderCard(Template{Qfmt: format, Afmt: format}, note(Field{"Text", field}), 0, true)
	if err != nil {
		t.Fatalf("RenderCard: %v", err)
	}
	return string(c.Question.HTML), string(c.Answer.HTML)
}

func TestRenderCard_ClozeActive(t *testing.T) {
	for _, tc := range []struct{ name, format, field, question, answer string }{
		{"text filter", "{{text:cloze:Text}}", "a {{c1::<b>b</b>}}", "a [...]", "a b"},
		{"hint is escaped", "{{cloze:Text}}", `{{c1::a::<i>"x" & y}}`,
			`<span class="cloze">[&lt;i&gt;&#34;x&#34; &amp; y]</span>`, `<span class="cloze">a</span>`},
		{"around a tag", "{{cloze:Text}}", "{{c1::<b>x</b>}}", `<span class="cloze">[...]</span>`, `<span class="cloze"><b>x</b></span>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, a := renderCloze(t, tc.format, tc.field)
			if q != tc.question {
				t.Errorf("question = %q, want %q", q, tc.question)
			}
			if a != tc.answer {
				t.Errorf("answer = %q, want %q", a, tc.answer)
			}
		})
	}
}

// A span written into an attribute would close it (#357). The attribute gets the text alone.
func TestRenderCard_ClozeActiveInAttribute(t *testing.T) {
	for _, tc := range []struct{ name, format, field, question, answer string }{
		{"href", "{{cloze:Text}}", `<a href="https://e.com/{{c1::secret}}">l</a>`, `href="https://e.com/[...]"`, `href="https://e.com/secret"`},
		{"alt", "{{cloze:Text}}", `<img src="x.jpg" alt="{{c1::secret}}">`, `alt="[...]"`, `alt="secret"`},
		{"alt with a hint", "{{cloze:Text}}", `<img src="x.jpg" alt="{{c1::secret::a &quot;hint&quot;}}">`, `alt="[a &amp;`, `alt="secret"`},
		{"template attribute", `<a href="https://e.com/{{cloze:Text}}">l</a>`, `{{c1::secret}}`, `href="https://e.com/[...]"`, `href="https://e.com/secret"`},
		{"nested", "{{cloze:Text}}", `<img src="x.jpg" alt="{{c1::a {{c2::secret}}}}">`, `alt="[...]"`, `alt="a secret"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, a := renderCloze(t, tc.format, tc.field)
			if !strings.Contains(q, tc.question) || strings.Contains(q, "secret") {
				t.Errorf("question = %q, want %q and nothing hidden", q, tc.question)
			}
			if !strings.Contains(a, tc.answer) {
				t.Errorf("answer = %q, want %q", a, tc.answer)
			}
			if strings.Contains(q+a, "cloze") {
				t.Errorf("question = %q, answer = %q, want no span", q, a)
			}
		})
	}
}

func TestRenderCard_ClozeActiveFurigana(t *testing.T) {
	const ruby = "<ruby>漢字<rt>かんじ</rt></ruby>"
	for _, tc := range []struct{ name, field, question, answer string }{
		{"base and reading", "{{c1::漢字[かんじ]}}", `<span class="cloze">[...]</span>`, `<span class="cloze">` + ruby + `</span>`},
		{"base only", "{{c1::漢字}}[かんじ]", `<span class="cloze">[...]</span>[かんじ]`, `<span class="cloze">` + ruby + `</span>`},
		{"reading only", "漢字{{c1::[かんじ]}}", `漢字<span class="cloze">[...]</span>`, `<span class="cloze">` + ruby + `</span>`},
		{"after text", "東京{{c1::x}}", `東京<span class="cloze">[...]</span>`, `東京<span class="cloze">x</span>`},
		{"before another", "{{c1::x}} {{c2::漢字[かんじ]}}", `<span class="cloze">[...]</span> <span class="cloze-inactive">` + ruby + `</span>`,
			`<span class="cloze">x</span> <span class="cloze-inactive">` + ruby + `</span>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, a := renderCloze(t, "{{furigana:cloze:Text}}", tc.field)
			if q != tc.question {
				t.Errorf("question = %q, want %q", q, tc.question)
			}
			if a != tc.answer {
				t.Errorf("answer = %q, want %q", a, tc.answer)
			}
		})
	}
}

// "x<y" starts a tag as far as a browser is concerned, and would hide everything up to the next ">",
// cloze included.
func TestRenderCard_ClozeStrayAngleBracket(t *testing.T) {
	for _, tc := range []struct{ name, field, question, answer string }{
		{"inside", "if {{c1::x<y}} then <b>swap</b>", `if <span class="cloze">[...]</span> then <b>swap</b>`,
			`if <span class="cloze">x&lt;y</span> then <b>swap</b>`},
		{"inside, no tag after", "if {{c1::x<y}} then swap", `if <span class="cloze">[...]</span> then swap`,
			`if <span class="cloze">x&lt;y</span> then swap`},
		{"inside an inactive one", "if {{c2::x<y}} then <b>swap</b>", `if <span class="cloze-inactive">x&lt;y</span> then <b>swap</b>`,
			`if <span class="cloze-inactive">x&lt;y</span> then <b>swap</b>`},
		{"inside a nested one", "{{c1::if {{c2::x<y}}}} then swap", `<span class="cloze">[...]</span> then swap`,
			`<span class="cloze">if <span class="cloze-inactive">x&lt;y</span></span> then swap`},
		{"twice", "{{c1::x<y}} {{c1::y<z}} end", `<span class="cloze">[...]</span> <span class="cloze">[...]</span> end`,
			`<span class="cloze">x&lt;y</span> <span class="cloze">y&lt;z</span> end`},
		{"before", "if a<b then {{c1::c}} and more", `if a&lt;b then <span class="cloze">[...]</span> and more`,
			`if a&lt;b then <span class="cloze">c</span> and more`},
		{"before, tag after", "if a<b then {{c1::c}}<br>more", `if a&lt;b then <span class="cloze">[...]</span><br>more`,
			`if a&lt;b then <span class="cloze">c</span><br>more`},
		{"between < and >", "a<b then {{c1::c}} > d", `a&lt;b then <span class="cloze">[...]</span> &gt; d`,
			`a&lt;b then <span class="cloze">c</span> &gt; d`},
		{"before, with an apostrophe", "a<b isn't {{c1::c}}<br>it's", `a&lt;b isn&#39;t <span class="cloze">[...]</span><br>it&#39;s`,
			`a&lt;b isn&#39;t <span class="cloze">c</span><br>it&#39;s`},
		{"after an =", "i<n and x={{c1::5}}, so n>2", `i&lt;n and x=<span class="cloze">[...]</span>, so n&gt;2`,
			`i&lt;n and x=<span class="cloze">5</span>, so n&gt;2`},
		{"after a tag's letter and an =", "if a<b and c={{c1::5}} then x->y", `if a&lt;b and c=<span class="cloze">[...]</span> then x-&gt;y`,
			`if a&lt;b and c=<span class="cloze">5</span> then x-&gt;y`},
		{"real tag, words without quotes", "<img src=x.jpg alt={{c2::the heart}}>", `<img src="x.jpg" alt="the">`, `<img src="x.jpg" alt="the">`},
		{"real tag, around an attribute", `<img {{c2::src="x.jpg"}}>`, `<img src="x.jpg">`, `<img src="x.jpg">`},
		{"closing tag's name", "</{{c1::div}}> ends it", `&lt;/<span class="cloze">[...]</span>&gt; ends it`,
			`&lt;/<span class="cloze">div</span>&gt; ends it`},
		{"at the end of a cloze", "{{c1::a</}}b", `<span class="cloze">[...]</span>b`, `<span class="cloze">a&lt;/</span>b`},
		{"in a comment", "a<!-- {{c1::b}} -->c", "ac", "ac"},
		{"in an attribute", `<img src="x.jpg" alt="a<b {{c1::c}}">`, `<img src="x.jpg" alt="a&lt;b [...]">`, `<img src="x.jpg" alt="a&lt;b c">`},
		{"attribute without quotes", `<img src=x.jpg alt={{c1::c}}>`, `<img src="x.jpg" alt="[...]">`, `<img src="x.jpg" alt="c">`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, a := renderCloze(t, "{{cloze:Text}}", tc.field)
			if q != tc.question {
				t.Errorf("question = %q, want %q", q, tc.question)
			}
			if a != tc.answer {
				t.Errorf("answer = %q, want %q", a, tc.answer)
			}
		})
	}
}

// The field's quotes end the template's attribute early. It is still a link.
func TestRenderCard_ClozeQuotesInTemplateAttribute(t *testing.T) {
	q, a := renderCloze(t, `<a href="https://e.com/?q={{cloze:Text}}">look up</a>`, `say "hi" to {{c1::Bob}}`)
	for _, side := range []string{q, a} {
		if !strings.HasPrefix(side, `<a href="https://e.com/?q=say`) || !strings.HasSuffix(side, "look up</a>") || strings.Contains(side, "&lt;") {
			t.Errorf("side = %q, want a link", side)
		}
	}
}

// A shared deck's field is somebody else's text, so a long one must not take quadratic time.
func TestMarkClozes_ManyStrayAngleBrackets(t *testing.T) {
	stray := strings.Repeat("<x "+activeOpen+"a"+activeClose, 100_000)
	for _, fragment := range []string{stray, stray + ">", strings.Repeat(`<x a="`+activeOpen+`" `, 100_000)} {
		start := time.Now()
		markClozes(fragment)
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("took %v", d)
		}
	}
}
