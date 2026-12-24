package http

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
)

func TestDeckTree(t *testing.T) {
	alice, bob := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	type deck struct {
		owner pgtype.UUID
		name  string
	}
	// Each want row is "depth label", with a trailing "(heading)" when no deck is behind it. Input is
	// in ListDecksForUser's order.
	for _, tt := range []struct {
		name  string
		decks []deck
		want  []string
	}{
		{"no decks", nil, nil},
		{"flat names", []deck{{alice, "Chemistry"}, {alice, "Spanish"}}, []string{"0 Chemistry", "0 Spanish"}},
		{"nested", []deck{{alice, "Spanish"}, {alice, "Spanish::Verbs"}, {alice, "Spanish::Verbs::Irregular"}, {alice, "Spanish::Vocabulary"}, {alice, "Spanish Basics"}},
			[]string{"0 Spanish", "1 Verbs", "2 Irregular", "1 Vocabulary", "0 Spanish Basics"}},
		{"missing ancestors get one heading each", []deck{{alice, "A::B::C"}, {alice, "A::B::D"}, {alice, "A::E"}},
			[]string{"0 A (heading)", "1 B (heading)", "2 C", "2 D", "1 E"}},
		{"another owner's parent is not a parent", []deck{{alice, "Spanish"}, {bob, "Spanish::Verbs"}},
			[]string{"0 Spanish", "0 Spanish (heading)", "1 Verbs"}},
		{"a blank part lists the deck flat and leaves its siblings alone",
			[]deck{{alice, "A"}, {alice, "A::"}, {alice, "A::::B"}, {alice, "A::C"}},
			[]string{"0 A", "0 A::", "0 A::::B", "1 C"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var rows []db.ListDecksForUserRow
			for _, d := range tt.decks {
				rows = append(rows, db.ListDecksForUserRow{OwnerID: d.owner, Name: d.name})
			}
			var got []string
			for _, r := range deckTree(rows) {
				s := fmt.Sprintf("%d %s", r.Depth, r.Label)
				if r.Deck == nil {
					s += " (heading)"
				}
				got = append(got, s)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestDecksPage_NestsChildDecks(t *testing.T) {
	tx := beginTx(t)
	handler, a := newTestHandler(t, tx, auth.Config{})
	cookie := loginCookie(t, tx, a, testEmail(), "correct-horse-battery")
	paths := map[string]string{}
	for _, name := range []string{"Spanish Basics", "Spanish::Verbs", "French::Food", "Spanish"} {
		w := doRequest(handler, "POST", "/decks", "name="+url.QueryEscape(name), cookie, "http://example.com")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("create %q status = %d", name, w.Code)
		}
		paths[name] = w.Header().Get("Location")
	}

	body := doRequest(handler, "GET", "/decks", "", cookie, "").Body.String()
	var got []string
	for _, m := range regexp.MustCompile(`(?s)class="deck-name" style="--depth: (\d)">(.*?)</div>`).FindAllStringSubmatch(body, -1) {
		text := regexp.MustCompile(`(?s)<svg.*?</svg>|<[^>]*>`).ReplaceAllString(m[2], "")
		got = append(got, m[1]+" "+strings.TrimSpace(text))
	}
	if want := []string{"0 French", "1 Food", "0 Spanish", "1 Verbs", "0 Spanish Basics"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %q, want %q\n%s", got, want, body)
	}
	wantContains(t, body,
		`<a href="`+paths["Spanish::Verbs"]+`" title="Spanish::Verbs" aria-label="Spanish::Verbs">Verbs</a>`,
		`<a href="`+paths["Spanish"]+`">Spanish</a>`)
	if n := strings.Count(body, "/review"); n != 4 {
		t.Errorf("%d Study buttons, want 4: a heading has none", n)
	}
}
