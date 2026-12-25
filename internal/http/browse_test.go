package http

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// browseFixture is a statsEnv with one deck to put notes in.
type browseFixture struct {
	*statsEnv
	deckID string
}

func newBrowseFixture(t *testing.T) browseFixture {
	t.Helper()
	e := newStatsEnv(t)
	deckID, _ := e.deck("D", 0)
	return browseFixture{statsEnv: e, deckID: deckID}
}

// add inserts one note; front is what the results list shows for it.
func (f browseFixture) add(deckID, front, back string, tags ...string) {
	f.t.Helper()
	if tags == nil {
		tags = []string{}
	}
	if _, err := f.tx.Exec(f.ctx, `INSERT INTO notes (guid, owner_id, note_type_id, deck_id, fields, tags, checksum)
		SELECT gen_random_uuid()::text, d.owner_id, $1, d.id, jsonb_build_array($2::text, $3::text), $4, 0 FROM decks d WHERE d.id = $5`,
		f.noteTypeID, front, back, tags, deckID); err != nil {
		f.t.Fatalf("insert note %q: %v", front, err)
	}
}

var browseRowRe = regexp.MustCompile(`<tr>\s*<td>([^<]*)</td>`)

// browse fetches path and returns the notes listed, in order, and the page.
func browse(t *testing.T, handler http.Handler, cookie *http.Cookie, path string) (fronts []string, body string) {
	t.Helper()
	w := doRequest(handler, "GET", path, "", cookie, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d: %s", path, w.Code, w.Body.String())
	}
	body = w.Body.String()
	for _, m := range browseRowRe.FindAllStringSubmatch(body, -1) {
		fronts = append(fronts, html.UnescapeString(m[1]))
	}
	return fronts, body
}

func TestBrowse_Search(t *testing.T) {
	f := newBrowseFixture(t)
	f.add(f.deckID, "Photosynthesis", "Light into sugar")
	f.add(f.deckID, "Respiration", "Sugar into energy")
	f.add(f.deckID, "食べる", "to eat")
	f.add(f.deckID, "50% off", `a_b C:\temp`)

	f.add(f.deckID, "Telephone", `<div class="x">AT&amp;T&nbsp;history, 1 &lt; 2</div>`)
	f.add(f.deckID, "Bold", "chloro<b>phy</b>ll &amp;lt;")

	for _, tc := range []struct {
		name, q string
		want    []string
	}{
		{"no search, newest first", "", []string{"Bold", "Telephone", "50% off", "食べる", "Respiration", "Photosynthesis"}},
		{"part of a word", "synth", []string{"Photosynthesis"}},
		{"case ignored, any field", "SUGAR", []string{"Respiration", "Photosynthesis"}},
		{"words in different fields", "sugar photo", []string{"Photosynthesis"}},
		{"every word required", "photo energy", nil},
		{"Japanese inside a word", "食", []string{"食べる"}},
		{"percent is literal", "%", []string{"50% off"}},
		{"underscore is literal", "a_b", []string{"50% off"}},
		{"underscore is no wildcard", "s_gar", nil},
		{"backslash is literal", `c:\t`, []string{"50% off"}},
		{"entity", "at&t", []string{"Telephone"}},
		{"less-than sign", "< history", []string{"Telephone"}},
		{"formatting inside a word", "chlorophyll", []string{"Bold"}},
		{"an escaped entity decodes once", "&lt;", []string{"Bold"}},
		{"markup is not text", "div", nil},
	} {
		got, _ := browse(t, f.handler, f.owner, "/notes?"+url.Values{"q": {tc.q}}.Encode())
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: q=%q found %q, want %q", tc.name, tc.q, got, tc.want)
		}
	}
}

func TestBrowse_TagAndDeckFilters(t *testing.T) {
	f := newBrowseFixture(t)
	other, _ := f.deck("Other", 0)
	f.add(f.deckID, "parent", "x", "course")
	f.add(f.deckID, "child", "x", "Course::Unit1", "exam")
	f.add(f.deckID, "lookalike", "x", "coursework")
	f.add(f.deckID, "untagged", "x")
	f.add(other, "elsewhere", "x", "course::unit1")

	for _, tc := range []struct {
		name   string
		params url.Values
		want   []string
	}{
		{"tag and nested tags", url.Values{"tag": {"course"}}, []string{"elsewhere", "child", "parent"}},
		{"nested tag", url.Values{"tag": {"course::unit1"}}, []string{"elsewhere", "child"}},
		{"every tag required", url.Values{"tag": {"course exam"}}, []string{"child"}},
		{"deck", url.Values{"deck_id": {other}}, []string{"elsewhere"}},
		{"all three", url.Values{"tag": {"course"}, "deck_id": {f.deckID}, "q": {"par x"}}, []string{"parent"}},
	} {
		got, _ := browse(t, f.handler, f.owner, "/notes?"+tc.params.Encode())
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: found %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestBrowse_AccessControl(t *testing.T) {
	f := newBrowseFixture(t)
	f.add(f.deckID, "secret", "x", "hidden")

	cookie, id := f.user()
	const nowhere = "00000000-0000-0000-0000-000000000000"

	for _, step := range []struct {
		name, access string
		sees, edits  bool
	}{
		{"stranger", "", false, false},
		{"can_view", `INSERT INTO deck_access (deck_id, user_id, can_view) VALUES ($1, $2, true)`, true, false},
		{"can_edit_content", `UPDATE deck_access SET can_edit_content = true WHERE deck_id = $1 AND user_id = $2`, true, true},
		{"can_view off", `UPDATE deck_access SET can_view = false WHERE deck_id = $1 AND user_id = $2`, false, false},
		{"revoked", `DELETE FROM deck_access WHERE deck_id = $1 AND user_id = $2`, false, false},
	} {
		if step.access != "" {
			if _, err := f.tx.Exec(f.ctx, step.access, f.deckID, id); err != nil {
				t.Fatalf("%s: %v", step.name, err)
			}
		}
		for _, path := range []string{"/notes", "/notes?q=secret", "/notes?tag=hidden", "/notes?deck_id=" + f.deckID} {
			got, body := browse(t, f.handler, cookie, path)
			if sees := slices.Contains(got, "secret"); sees != step.sees {
				t.Errorf("%s: GET %s lists the note = %v, want %v", step.name, path, sees, step.sees)
			}
			if edits := strings.Contains(body, "/edit"); edits != step.edits {
				t.Errorf("%s: GET %s has an Edit link = %v, want %v", step.name, path, edits, step.edits)
			}
		}
		if !step.sees {
			_, hidden := browse(t, f.handler, cookie, "/notes?deck_id="+f.deckID)
			_, missing := browse(t, f.handler, cookie, "/notes?deck_id="+nowhere)
			if hidden != missing {
				t.Errorf("%s: a deck the user can't view looks different from one that doesn't exist", step.name)
			}
		}
	}
}

func TestBrowse_Paging(t *testing.T) {
	f := newBrowseFixture(t)
	f.add(f.deckID, "not matching", "x")
	want := make([]string, 0, notesPageSize+1)
	for i := range notesPageSize + 1 {
		front := fmt.Sprintf("match %03d", i)
		f.add(f.deckID, front, "a&b", "t")
		want = append(want, front)
	}
	slices.Reverse(want)

	nextRe := regexp.MustCompile(`<a href="([^"]*before=[^"]*)"`)
	first, body := browse(t, f.handler, f.owner, "/notes?"+url.Values{"q": {"match a&b"}, "tag": {"t"}, "deck_id": {f.deckID}}.Encode())
	next := nextRe.FindStringSubmatch(body)
	if len(first) != notesPageSize || next == nil {
		t.Fatalf("first page has %d notes and next link %v, want %d and a link", len(first), next, notesPageSize)
	}
	second, body := browse(t, f.handler, f.owner, html.UnescapeString(next[1]))
	if got := append(first, second...); !slices.Equal(got, want) {
		t.Errorf("the two pages list %d notes, want the %d matching ones, newest first", len(got), len(want))
	}
	if nextRe.MatchString(body) {
		t.Error("the last page offers a Next link")
	}
}

func TestBrowse_BadInput(t *testing.T) {
	f := newBrowseFixture(t)
	long := strings.Repeat("é", maxSearchChars)
	for _, tc := range []struct {
		name, query string
		want        int
	}{
		{"longest search", "q=" + url.QueryEscape(long), http.StatusOK},
		{"search too long", "q=" + url.QueryEscape(long+"é"), http.StatusBadRequest},
		{"tag too long", "tag=" + url.QueryEscape(long+"é"), http.StatusBadRequest},
		{"most words", "q=" + strings.Repeat("a+", maxSearchWords), http.StatusOK},
		{"too many words", "q=" + strings.Repeat("a+", maxSearchWords+1), http.StatusBadRequest},
		{"too many tags", "tag=1+2+3+4+5+6+7+8+9+10+11", http.StatusBadRequest},
		{"NUL in search", "q=a%00b", http.StatusBadRequest},
		{"NUL in tag", "tag=a%00b", http.StatusBadRequest},
		{"invalid UTF-8", "q=%ff", http.StatusBadRequest},
		{"malformed deck", "deck_id=nope", http.StatusBadRequest},
		{"malformed cursor", "before=nope", http.StatusBadRequest},
	} {
		inSavepoint(t, f.tx, func() {
			if w := doRequest(f.handler, "GET", "/notes?"+tc.query, "", f.owner, ""); w.Code != tc.want {
				t.Errorf("%s: status = %d, want %d", tc.name, w.Code, tc.want)
			}
		})
	}
}

// #351: both note lists show a field's text, not its HTML, and still escape what they show.
func TestNoteLists_PlainText(t *testing.T) {
	f := newBrowseFixture(t)
	f.add(f.deckID, "<b>AT&amp;T</b>", "x")
	f.add(f.deckID, `<img src="map.png">`, "x")
	f.add(f.deckID, "&lt;script&gt;alert(1)&lt;/script&gt;", "x")
	for _, path := range []string{"/notes", "/decks/" + f.deckID} {
		_, body := browse(t, f.handler, f.owner, path)
		for _, want := range []string{"<td>AT&amp;T</td>", "<td>map.png</td>", "<td>&lt;script&gt;alert(1)&lt;/script&gt;</td>"} {
			if !strings.Contains(body, want) {
				t.Errorf("GET %s has no cell %s", path, want)
			}
		}
	}
}
