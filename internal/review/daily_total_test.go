package review

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// drain fetches the way the reviewer does, page after page until the server reports the queue
// exhausted, and returns the distinct cards served. grade is called with each page's cards before
// the next fetch; nil leaves every grade undelivered.
func drain(t *testing.T, fetch func(Cursor) Batch, grade func([]pgtype.UUID)) []Card {
	t.Helper()
	var served []Card
	seen := map[pgtype.UUID]bool{}
	cur := Cursor{AtStart: true}
	for range 20 {
		batch := fetch(cur)
		var ids []pgtype.UUID
		for _, c := range batch.Cards {
			if !seen[c.CardID] {
				seen[c.CardID] = true
				served = append(served, c)
				ids = append(ids, c.CardID)
			}
		}
		if grade != nil && len(ids) > 0 {
			grade(ids)
		}
		if batch.Exhausted {
			return served
		}
		var err error
		if cur, err = DecodeCursor(batch.Cursor); err != nil {
			t.Fatalf("DecodeCursor: %v", err)
		}
	}
	t.Fatal("did not reach Exhausted within 20 fetches")
	return nil
}

// #337: rev.perDay is the day's total however many fetches it takes, and whether or not the grades
// for the cards already sent have arrived when the next fetch runs.
func TestBuildBatch_CombinedTotalHoldsAcrossRefills(t *testing.T) {
	const total = 5
	for _, tt := range []struct {
		priority         Priority
		wantNew, wantDue int
	}{
		{PriorityDue, 0, 5},
		{PriorityNew, 5, 0},
		{PriorityMixed, 2, 3}, // both sides can fill the total, so it is shared evenly, due first
	} {
		for _, page := range []int32{2, 20} {
			for _, graded := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/page %d/graded %t", tt.priority, page, graded), func(t *testing.T) {
					tx := beginTx(t)
					p := mustDefaultParams(t)
					f := seedFixture(t, tx)
					cards := seedCards(t, tx, f, 29) // + f.CardID = 20 new, 10 due
					window := testStudyDay(0)
					now := window.Start.Add(time.Hour)
					insertDueCards(t, tx, f.UserID, cards[:10], window)

					s := defaultSettings()
					s.RevPerDay = total
					s.Priority = tt.priority
					fetch := func(cur Cursor) Batch {
						batch, err := BuildBatch(context.Background(), tx, p, f.UserID, f.DeckID, "D", window, s, cur, page, now, 0)
						if err != nil {
							t.Fatalf("BuildBatch: %v", err)
						}
						return batch
					}
					var grade func([]pgtype.UUID)
					if graded {
						grade = func(ids []pgtype.UUID) { gradeCards(t, tx, f.UserID, now, ids) }
					}

					var gotNew, gotDue int
					for _, c := range drain(t, fetch, grade) {
						if c.Unseen {
							gotNew++
						} else {
							gotDue++
						}
					}
					if gotNew != tt.wantNew || gotDue != tt.wantDue {
						t.Errorf("served %d new and %d due, want %d and %d", gotNew, gotDue, tt.wantNew, tt.wantDue)
					}
				})
			}
		}
	}
}

// Learning cards are outside the total, so one fetch with room for everything serves them on top of
// it. Study All fetches each deck once and never refills, so a card left out here is lost to it.
func TestBuildBatch_LearningCardsDoNotUseTheTotal(t *testing.T) {
	for _, priority := range []Priority{PriorityDue, PriorityNew, PriorityMixed} {
		t.Run(string(priority), func(t *testing.T) {
			tx := beginTx(t)
			f := seedFixture(t, tx)
			cards := seedCards(t, tx, f, 9)
			window := testStudyDay(0)
			insertDueCards(t, tx, f.UserID, cards[:6], window)
			if _, err := tx.Exec(context.Background(),
				`UPDATE user_card_state SET state = 1 WHERE user_id = $1 AND card_id = ANY($2)`, f.UserID, cards[:3]); err != nil {
				t.Fatalf("mark learning: %v", err)
			}

			s := defaultSettings()
			s.RevPerDay = 2
			s.Priority = priority
			if got := len(fetchCards(t, tx, f, window, s)); got != 3+2 {
				t.Errorf("served %d cards, want 3 learning plus the total of 2", got)
			}
		})
	}
}

func TestFetchAllowances(t *testing.T) {
	for _, tt := range []struct {
		name                       string
		priority                   Priority
		newPerDay, revPerDay       int32
		introduced, reviewed       int64
		newAvailable, dueAvailable int64
		wantNew, wantDue           int32
	}{
		{"due first", PriorityDue, 20, 10, 0, 0, 20, 4, 6, 4},
		{"new first", PriorityNew, 5, 10, 0, 0, 20, 20, 5, 5},
		{"mixed, total binds", PriorityMixed, 20, 10, 0, 0, 20, 20, 5, 5},
		{"mixed, total does not bind", PriorityMixed, 20, 200, 0, 0, 6, 7, 6, 7},
		{"mixed, new ceiling binds", PriorityMixed, 2, 100, 0, 0, 20, 30, 2, 30},
		{"mixed, total spent", PriorityMixed, 20, 10, 4, 6, 20, 20, 0, 0},
		{"mixed, more new than its share", PriorityMixed, 20, 10, 8, 0, 20, 20, 0, 2},
		{"mixed, more due than its share", PriorityMixed, 20, 10, 0, 8, 20, 20, 2, 0},
		{"mixed, past the total", PriorityMixed, 20, 10, 9, 9, 20, 20, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := DeckSettings{NewPerDay: tt.newPerDay, RevPerDay: tt.revPerDay, Priority: tt.priority}
			gotNew, gotDue, _ := FetchAllowances(s, DayShares{}, tt.introduced, tt.reviewed, tt.newAvailable, tt.dueAvailable)
			if gotNew != tt.wantNew || gotDue != tt.wantDue {
				t.Errorf("got %d new, %d due; want %d, %d", gotNew, gotDue, tt.wantNew, tt.wantDue)
			}
		})
	}
}

// Grading a card moves one from available to answered. That must not move the split, or a refill
// would serve past what the first fetch already planned.
func TestFetchAllowances_MixedSplitSurvivesGrading(t *testing.T) {
	s := DeckSettings{NewPerDay: 20, RevPerDay: 11, Priority: PriorityMixed}
	const newCards, dueCards = 17, 9
	startNew, startDue, _ := FetchAllowances(s, DayShares{}, 0, 0, newCards, dueCards)
	if startNew+startDue != s.RevPerDay {
		t.Fatalf("allowances sum to %d, want %d", startNew+startDue, s.RevPerDay)
	}
	for i := range startNew + 1 {
		for r := range startDue + 1 {
			gotNew, gotDue, _ := FetchAllowances(s, DayShares{}, int64(i), int64(r), newCards-int64(i), dueCards-int64(r))
			if gotNew != startNew-i || gotDue != startDue-r {
				t.Errorf("after %d new and %d due graded: got %d, %d; want %d, %d", i, r, gotNew, gotDue, startNew-i, startDue-r)
			}
		}
	}
}

// Review cards keep falling due while a session runs. Under mixed priority a new arrival must not
// win the due side a bigger share once the first page has gone out with the new side's (#337).
func TestBuildBatch_MixedTotalHoldsWhenCardsFallDueMidSession(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	cards := seedCards(t, tx, f, 39)
	due, arriving := cards[:5], cards[5:10] // + f.CardID and the rest = 30 new
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, append(due, arriving...), window)
	if _, err := tx.Exec(ctx, `UPDATE user_card_state SET due = $3 WHERE user_id = $1 AND card_id = ANY($2)`,
		f.UserID, arriving, now.Add(time.Minute)); err != nil {
		t.Fatalf("postpone arriving cards: %v", err)
	}

	s := defaultSettings()
	s.RevPerDay = 20
	s.Priority = PriorityMixed
	clock := now
	served := drain(t, func(cur Cursor) Batch {
		batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, cur, 19, clock, 0) // one short of the total, so there is a refill
		if err != nil {
			t.Fatalf("BuildBatch: %v", err)
		}
		clock = now.Add(5 * time.Minute) // the arriving cards are due from the second fetch on
		return batch
	}, nil)
	if len(served) != 20 {
		t.Errorf("served %d cards, want the daily total of 20", len(served))
	}
}

// The planned split comes back through the client, so a forged one must not buy extra cards.
func TestFetchAllowances_PlannedSharesNeverRaiseTheLimits(t *testing.T) {
	s := DeckSettings{NewPerDay: 6, RevPerDay: 10, Priority: PriorityMixed}
	for _, planned := range []DayShares{{New: 9999, Due: 9999}, {New: -5, Due: 9999}, {New: 9999, Due: -5}} {
		gotNew, gotDue, _ := FetchAllowances(s, planned, 2, 1, 50, 50)
		if gotNew < 0 || gotDue < 0 || gotNew > 4 || gotNew+gotDue > 7 {
			t.Errorf("planned %+v: got %d new, %d due; want at most 4 new and 7 in all", planned, gotNew, gotDue)
		}
	}
}
