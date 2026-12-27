package review

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// A new card imported with a flag has a user_card_state row at state 0. It has still never been answered, so every new-card rule applies
// to it exactly as to a card with no row (#338).

// insertUnansweredRow writes that row.
func insertUnansweredRow(t *testing.T, tx pgx.Tx, userID, cardID pgtype.UUID, window StudyDay) {
	t.Helper()
	if _, err := tx.Exec(context.Background(),
		`INSERT INTO user_card_state (user_id, card_id, due, flag) VALUES ($1, $2, $3, 1)`,
		userID, cardID, window.Start.Add(-48*time.Hour),
	); err != nil {
		t.Fatalf("insert unanswered row: %v", err)
	}
}

func fetchCards(t *testing.T, tx pgx.Tx, f fixture, window StudyDay, s DeckSettings) []Card {
	t.Helper()
	batch, err := BuildBatch(context.Background(), tx, mustDefaultParams(t), f.UserID, f.DeckID, "D", window, s,
		Cursor{AtStart: true}, 100, window.Start.Add(time.Hour), 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	return batch.Cards
}

// Both fetch paths: "mixed" reads new cards through its own query (ListNewCardsForStudy).
var fetchPaths = []Priority{PriorityDue, PriorityMixed}

func TestBuildBatch_UnansweredRowFollowsNewCardRules(t *testing.T) {
	for _, priority := range fetchPaths {
		for _, tt := range []struct {
			name string
			edit func(*DeckSettings)
			want int // of the fixture's three never-answered cards, two of them with a row
		}{
			{"no limit in the way", func(*DeckSettings) {}, 3},
			{"new.perDay 0", func(s *DeckSettings) { s.NewPerDay = 0 }, 0},
			{"new.perDay 2", func(s *DeckSettings) { s.NewPerDay = 2 }, 2},
			{"rev.perDay 0", func(s *DeckSettings) { s.RevPerDay = 0 }, 0},
			{"lesson not released", func(s *DeckSettings) { s.ClassDay = 1 }, 0},
		} {
			t.Run(string(priority)+"/"+tt.name, func(t *testing.T) {
				tx := beginTx(t)
				f := seedFixture(t, tx)
				cards := append([]pgtype.UUID{f.CardID}, seedCards(t, tx, f, 2)...)
				window := testStudyDay(0)
				insertUnansweredRow(t, tx, f.UserID, cards[0], window)
				insertUnansweredRow(t, tx, f.UserID, cards[2], window)
				for i, id := range cards {
					setReleaseDay(t, tx, id, 2)
					setImportDuePosition(t, tx, id, int32(30-10*i)) // reverse of insertion order
				}

				s := defaultSettings()
				s.Priority = priority
				tt.edit(&s)
				got := fetchCards(t, tx, f, window, s)
				if len(got) != tt.want {
					t.Fatalf("served %d cards, want %d", len(got), tt.want)
				}
				for i, c := range got {
					if want := cards[len(cards)-1-i]; c.CardID != want {
						t.Errorf("position %d: got %s, want %s (new-card order)", i, c.CardID.String(), want.String())
					}
					if !c.Unseen {
						t.Errorf("position %d: Unseen = false, want true", i)
					}
				}
			})
		}
	}
}

// An unlock line that skipped these cards would leave a deck showing "New: 0" and no date (#243).
func TestNextLockedLesson_UnansweredRowStillWaits(t *testing.T) {
	tx := beginTx(t)
	f := seedFixture(t, tx)
	setReleaseDay(t, tx, f.CardID, 5)
	insertUnansweredRow(t, tx, f.UserID, f.CardID, testStudyDay(0))

	if got := nextLockedLesson(t, tx, f, 2); got != 5 {
		t.Errorf("next locked lesson = %d, want 5", got)
	}
}
