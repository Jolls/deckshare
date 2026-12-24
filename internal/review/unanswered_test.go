package review

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// A card buried, suspended or flagged before its first answer has a user_card_state row at state 0
// (UpsertUserCardStateSettings). It has still never been answered, so every new-card rule applies
// to it exactly as to a card with no row (#338).

// insertUnansweredRow writes that row. buriedUntil nil is a card that was only flagged, or one that
// has been unsuspended.
func insertUnansweredRow(t *testing.T, tx pgx.Tx, userID, cardID pgtype.UUID, window StudyDay, suspended bool, buriedUntil *time.Time) {
	t.Helper()
	if _, err := tx.Exec(context.Background(),
		`INSERT INTO user_card_state (user_id, card_id, due, suspended, buried_until) VALUES ($1, $2, $3, $4, $5)`,
		userID, cardID, window.Start.Add(-48*time.Hour), suspended, buriedUntil,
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

func TestBuildBatch_UnansweredRowStillHiddenWhileSetAside(t *testing.T) {
	for _, priority := range fetchPaths {
		t.Run(string(priority), func(t *testing.T) {
			tx := beginTx(t)
			f := seedFixture(t, tx)
			cards := seedCards(t, tx, f, 2)
			window := testStudyDay(0)
			later := window.Start.AddDate(0, 0, 7)
			insertUnansweredRow(t, tx, f.UserID, cards[0], window, true, nil)
			insertUnansweredRow(t, tx, f.UserID, cards[1], window, false, &later)

			s := defaultSettings()
			s.Priority = priority
			got := fetchCards(t, tx, f, window, s)
			if len(got) != 1 || got[0].CardID != f.CardID {
				t.Errorf("served %d cards, want only the one that is neither suspended nor buried", len(got))
			}
		})
	}
}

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
				past := window.Start.AddDate(0, 0, -7)
				insertUnansweredRow(t, tx, f.UserID, cards[0], window, false, nil)
				insertUnansweredRow(t, tx, f.UserID, cards[2], window, false, &past)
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

// Suspended and still-buried cards sit first in new-card order here: if they held a rank, they would
// use up the whole allowance and nothing would be served.
func TestBuildBatch_SetAsideCardDoesNotUseNewAllowance(t *testing.T) {
	for _, priority := range fetchPaths {
		t.Run(string(priority), func(t *testing.T) {
			tx := beginTx(t)
			f := seedFixture(t, tx)
			cards := append([]pgtype.UUID{f.CardID}, seedCards(t, tx, f, 3)...)
			for i, id := range cards {
				setImportDuePosition(t, tx, id, int32(i+1))
			}
			window := testStudyDay(0)
			later := window.Start.AddDate(0, 0, 7)
			insertUnansweredRow(t, tx, f.UserID, cards[0], window, true, nil)
			insertUnansweredRow(t, tx, f.UserID, cards[1], window, false, &later)

			s := defaultSettings()
			s.Priority = priority
			s.NewPerDay = 1
			got := fetchCards(t, tx, f, window, s)
			if len(got) != 1 || got[0].CardID != cards[2] {
				t.Errorf("served %d cards, want exactly the first available new card", len(got))
			}
		})
	}
}

// An unlock line that skipped these cards would leave a deck showing "New: 0" and no date (#243).
func TestNextLockedLesson_UnansweredRowStillWaits(t *testing.T) {
	tx := beginTx(t)
	f := seedFixture(t, tx)
	suspended := seedCards(t, tx, f, 1)[0]
	setReleaseDay(t, tx, suspended, 3)
	setReleaseDay(t, tx, f.CardID, 5)
	window := testStudyDay(0)
	insertUnansweredRow(t, tx, f.UserID, suspended, window, true, nil)
	insertUnansweredRow(t, tx, f.UserID, f.CardID, window, false, nil)

	if got := nextLockedLesson(t, tx, f, 2); got != 5 {
		t.Errorf("next locked lesson = %d, want 5 (the suspended card's lesson 3 is not waiting)", got)
	}
}
