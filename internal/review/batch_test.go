package review

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/fsrs"
)

// testStudyDay returns a fixed, deterministic study-day window, offsetDays after a fixed epoch --
// arithmetic-free so tests can compute the "next day" window without depending on wall-clock DST
// rules (that arithmetic is GetStudyDayWindow's own concern, tested elsewhere).
func testStudyDay(offsetDays int) StudyDay {
	start := time.Date(2026, 6, 1, 4, 0, 0, 0, time.UTC).AddDate(0, 0, offsetDays)
	return StudyDay{
		Start: start, End: start.Add(24 * time.Hour),
		// The window's own local calendar date, as GetStudyDayWindow returns it -- what the
		// class-day gate resolves against (#242).
		LocalDate: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, offsetDays),
	}
}

var batchTestEventSeq int64

func newBatchTestEventID() pgtype.UUID {
	batchTestEventSeq++
	var id pgtype.UUID
	_ = id.Scan(fmt.Sprintf("018f5b3e-0000-7000-8000-%012d", nextSeq()+batchTestEventSeq))
	return id
}

// gradeCards grades each card Good at reviewedAt, the way production's GradeBatch call does --
// real review_log and user_card_state rows, not hand-crafted fixture rows.
func gradeCards(t *testing.T, tx pgx.Tx, userID pgtype.UUID, reviewedAt time.Time, cardIDs []pgtype.UUID) {
	t.Helper()
	events := make([]Event, len(cardIDs))
	for i, id := range cardIDs {
		events[i] = Event{ID: newBatchTestEventID(), CardID: id, Rating: fsrs.Good, ReviewedAt: reviewedAt}
	}
	results, err := GradeBatch(context.Background(), tx, userID, reviewedAt, events)
	if err != nil {
		t.Fatalf("GradeBatch: %v", err)
	}
	for _, r := range results {
		if r.Status != StatusApplied {
			t.Fatalf("card %s: status %s, want applied", r.CardID.String(), r.Status)
		}
	}
}

// defaultSettings is a deck with no preset: every default, no calendar gate. A test overrides the
// one field it is about, by name (#248).
func defaultSettings() DeckSettings {
	return DeckSettings{
		NewPerDay: DefaultNewPerDay, RevPerDay: DefaultRevPerDay, Order: RevOrderDue, Priority: PriorityDue,
		LookAheadMinutes: DefaultDueLookAheadMinutes, ClassDay: ReleaseGateOff,
	}
}

// dueCardOffset is how far before every test's now (window.Start.Add(time.Hour)) insertDueCard
// et al. place a card's due -- eligibility is due <= now with no look-ahead, so due must land at
// or before now, not merely "inside the study day" the way it could when the query still allowed
// due < study_day_end. 30 minutes leaves headroom under insertDueCards' per-card staggering
// (up to a few dozen cards, one minute apart) without crossing now.
const dueCardOffset = 30 * time.Minute

// insertDueCard gives cardID a review-state user_card_state row already due (at or before this
// test file's now) and last reviewed the day before, so it is eligible today under every filter
// except the new-card cap (which does not apply to it -- it already has a user_card_state row).
// Stability/difficulty are non-zero: fsrs.PreviewAll rejects a non-New card below its minimum
// (schedule.go), which a zero-value review-state row would otherwise trip.
func insertDueCard(t *testing.T, tx pgx.Tx, userID, cardID pgtype.UUID, window StudyDay) {
	t.Helper()
	if _, err := tx.Exec(context.Background(),
		`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review)
		 VALUES ($1, $2, $3, 2, 1, 2.5, 5.0, $4)`,
		userID, cardID, window.Start.Add(dueCardOffset), window.Start.Add(-24*time.Hour),
	); err != nil {
		t.Fatalf("insert due card: %v", err)
	}
}

// insertDueCards is insertDueCard for several cards at once, staggered one minute apart so the
// (due, id) ranking the rev cap orders by is deterministic across the set.
func insertDueCards(t *testing.T, tx pgx.Tx, userID pgtype.UUID, cardIDs []pgtype.UUID, window StudyDay) {
	t.Helper()
	for i, cardID := range cardIDs {
		if _, err := tx.Exec(context.Background(),
			`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review)
			 VALUES ($1, $2, $3, 2, 1, 2.5, 5.0, $4)`,
			userID, cardID, window.Start.Add(dueCardOffset+time.Duration(i)*time.Minute), window.Start.Add(-24*time.Hour),
		); err != nil {
			t.Fatalf("insert due card %d: %v", i, err)
		}
	}
}

// insertDueCardWithSchedule is insertDueCard with an explicit scheduled_days, for rev.order
// intervalAsc/intervalDesc tests (#116) where the ordering has to be driven by something other
// than due date.
func insertDueCardWithSchedule(t *testing.T, tx pgx.Tx, userID, cardID pgtype.UUID, window StudyDay, scheduledDays int32) {
	t.Helper()
	if _, err := tx.Exec(context.Background(),
		`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review, scheduled_days)
		 VALUES ($1, $2, $3, 2, 1, 2.5, 5.0, $4, $5)`,
		userID, cardID, window.Start.Add(dueCardOffset), window.Start.Add(-24*time.Hour), scheduledDays,
	); err != nil {
		t.Fatalf("insert due card with schedule: %v", err)
	}
}

// insertReviewLogRow writes one review_log row directly with an explicit state_before, bypassing
// GradeBatch -- used to test CountStudiedToday's marker logic in isolation (#101 plan §0.2,
// §0.3). Mirrors insertReviewLogFixtureRow (replay_test.go) but state_before is a parameter.
func insertReviewLogRow(t *testing.T, tx pgx.Tx, userID, cardID pgtype.UUID, rating fsrs.Rating, reviewedAt time.Time, stateBefore int16) {
	t.Helper()
	_, err := tx.Exec(context.Background(), `
		INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before,
			learning_steps_before, stability_before, difficulty_before, elapsed_days_before,
			scheduled_days_after, fsrs_version, review_kind)
		VALUES ($1, $2, $3, $4, $5, 0, 0, 0, 0, 0, 6, 0)`,
		userID, cardID, int16(rating), reviewedAt, stateBefore,
	)
	if err != nil {
		t.Fatalf("insert review_log row: %v", err)
	}
}

func countStudiedToday(t *testing.T, tx pgx.Tx, userID, deckID pgtype.UUID, window StudyDay) db.CountStudiedTodayRow {
	t.Helper()
	got, err := db.New(tx).CountStudiedToday(context.Background(), db.CountStudiedTodayParams{
		UserID:        userID,
		DeckID:        deckID,
		StudyDayStart: pgtype.Timestamptz{Time: window.Start, Valid: true},
		StudyDayEnd:   pgtype.Timestamptz{Time: window.End, Valid: true},
	})
	if err != nil {
		t.Fatalf("CountStudiedToday: %v", err)
	}
	return got
}

// TestBuildBatch_DefaultCap: 30 unseen cards, no preset override (DefaultNewPerDay) -- across the
// initial fetch and refills, exactly 20 distinct new cards are ever served (#101 plan §7.1).
func TestBuildBatch_DefaultCap(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	seedCards(t, tx, f, 29) // + f.CardID = 30 unseen total
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	served := map[pgtype.UUID]bool{}
	cur := Cursor{AtStart: true}
	exhausted := false
	for i := 0; i < 10 && !exhausted; i++ {
		batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), cur, 7, now, 0)
		if err != nil {
			t.Fatalf("BuildBatch: %v", err)
		}
		for _, c := range batch.Cards {
			served[c.CardID] = true
		}
		exhausted = batch.Exhausted
		if !exhausted {
			cur, err = DecodeCursor(batch.Cursor)
			if err != nil {
				t.Fatalf("DecodeCursor: %v", err)
			}
		}
	}
	if !exhausted {
		t.Fatalf("did not reach Exhausted within 10 fetches")
	}
	if len(served) != 20 {
		t.Errorf("served %d distinct new cards, want 20", len(served))
	}
}

// TestBuildBatch_AtLimitDueCardsStillFlow: 20 introductions already logged today (via real
// GradeBatch calls) plus 3 further unseen cards plus 1 due card -- zero unseen cards are served,
// the due card is. This is the issue's core assertion (#101 plan §7.2).
func TestBuildBatch_AtLimitDueCardsStillFlow(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 23) // + f.CardID = 24 total
	all := append([]pgtype.UUID{f.CardID}, extra...)
	toIntroduce, dueCard := all[0:20], all[23] // all[20:23] stay genuinely unseen, untouched

	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	gradeCards(t, tx, f.UserID, now, toIntroduce)
	insertDueCard(t, tx, f.UserID, dueCard, window)

	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 1 {
		t.Fatalf("got %d cards, want 1 (the due card only)", len(batch.Cards))
	}
	if batch.Cards[0].CardID != dueCard || batch.Cards[0].Unseen {
		t.Errorf("got card %s unseen=%v, want the due card with unseen=false", batch.Cards[0].CardID.String(), batch.Cards[0].Unseen)
	}
}

// TestBuildBatch_FreshStudyDayResets: the same 25-card deck, capped out on day one, serves its
// remaining unseen cards once the study day rolls over (#101 plan §7.3).
func TestBuildBatch_FreshStudyDayResets(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	seedCards(t, tx, f, 24) // + f.CardID = 25 total

	day1 := testStudyDay(0)
	now1 := day1.Start.Add(time.Hour)

	batch1, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", day1, defaultSettings(), Cursor{AtStart: true}, 30, now1, 0)
	if err != nil {
		t.Fatalf("BuildBatch day1: %v", err)
	}
	if len(batch1.Cards) != 20 {
		t.Fatalf("day1: got %d cards, want 20", len(batch1.Cards))
	}
	introducedDay1 := make([]pgtype.UUID, len(batch1.Cards))
	served := map[pgtype.UUID]bool{}
	for i, c := range batch1.Cards {
		introducedDay1[i] = c.CardID
		served[c.CardID] = true
	}
	gradeCards(t, tx, f.UserID, now1, introducedDay1)

	batch1b, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", day1, defaultSettings(), Cursor{AtStart: true}, 30, now1, 0)
	if err != nil {
		t.Fatalf("BuildBatch day1 refetch: %v", err)
	}
	if len(batch1b.Cards) != 0 {
		t.Fatalf("day1 refetch: got %d cards, want 0 (allowance exhausted)", len(batch1b.Cards))
	}

	// day2's fetch may legitimately also return some of the 20 day1 cards as due reviews (FSRS
	// can schedule a first "Good" rating's next interval as soon as tomorrow) -- that's correct
	// scheduling, not a cap concern. What resetting the allowance means is specifically that the
	// 5 never-introduced cards are servable again as unseen.
	day2 := testStudyDay(1)
	now2 := day2.Start.Add(time.Hour)
	batch2, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", day2, defaultSettings(), Cursor{AtStart: true}, 30, now2, 0)
	if err != nil {
		t.Fatalf("BuildBatch day2: %v", err)
	}
	unseenDay2 := map[pgtype.UUID]bool{}
	for _, c := range batch2.Cards {
		if c.Unseen {
			unseenDay2[c.CardID] = true
			if served[c.CardID] {
				t.Errorf("day2: card %s was already introduced on day1 but reappeared as unseen", c.CardID.String())
			}
		}
	}
	if len(unseenDay2) != 5 {
		t.Errorf("day2: got %d unseen cards, want 5 (the remaining never-introduced cards)", len(unseenDay2))
	}
}

// TestBuildBatch_ZeroPerDay: perDay=0 blocks every unseen card while a due card still flows
// (#101 plan §7.4).
func TestBuildBatch_ZeroPerDay(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 5) // + f.CardID = 6 total
	dueCard := extra[len(extra)-1]

	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCard(t, tx, f.UserID, dueCard, window)

	s := defaultSettings()
	s.NewPerDay = 0
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 1 || batch.Cards[0].CardID != dueCard || batch.Cards[0].Unseen {
		t.Fatalf("got %d cards, want exactly the due card", len(batch.Cards))
	}
}

// TestBuildBatch_RefillDoesNotOvershoot: serve 20, grade 12, refill -- zero further new cards,
// even though 5 further never-served unseen cards exist (#101 plan §7.5, plan finding §0.4).
func TestBuildBatch_RefillDoesNotOvershoot(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	seedCards(t, tx, f, 24) // + f.CardID = 25 total unseen
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	batch1, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), Cursor{AtStart: true}, 20, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch initial: %v", err)
	}
	if len(batch1.Cards) != 20 {
		t.Fatalf("initial: got %d cards, want 20", len(batch1.Cards))
	}
	graded := make([]pgtype.UUID, 12)
	for i := 0; i < 12; i++ {
		graded[i] = batch1.Cards[i].CardID
	}
	gradeCards(t, tx, f.UserID, now, graded)

	cur, err := DecodeCursor(batch1.Cursor)
	if err != nil {
		t.Fatalf("DecodeCursor: %v", err)
	}
	batch2, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), cur, 20, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch refill: %v", err)
	}
	if len(batch2.Cards) != 0 {
		t.Errorf("refill: got %d cards, want 0", len(batch2.Cards))
	}
	if !batch2.Exhausted {
		t.Errorf("refill: Exhausted = false, want true")
	}
}

// TestBuildBatch_RevZeroPerDay: rev.perDay=0 blocks every due card while new cards still flow,
// independent of the new-card cap (#115).
// TestBuildBatch_TotalZeroPerDay (#118): rev.perDay=0 now blocks the deck's whole combined
// new+due total, not just due cards -- the pre-#118 independent-cap behavior (new cards still
// flowing) no longer holds, since new and due now share one budget.
func TestBuildBatch_TotalZeroPerDay(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 5) // + f.CardID = 6 unseen total
	dueCards := extra[:3]
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, dueCards, window)

	s := defaultSettings()
	s.RevPerDay = 0
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 0 {
		t.Fatalf("got %d cards, want 0 (total.perDay=0 blocks new cards too, #118)", len(batch.Cards))
	}
	if !batch.Exhausted {
		t.Error("Exhausted = false, want true (zero remaining budget)")
	}
}

// TestBuildBatch_TotalAtLimitBlocksNewToo (#118): rev.perDay=3 with 3 already reviewed today
// (introduced+reviewed both count against the shared total) plus 2 further due cards plus 1
// unseen card -- once the combined total is spent, the unseen card no longer flows either. This
// is the deliberate #118 behavior change from the old independent-cap model
// (TestBuildBatch_AtLimitDueCardsStillFlow's new-card counterpart used to serve the unseen card
// here; it now must not).
func TestBuildBatch_TotalAtLimitBlocksNewToo(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 5) // + f.CardID = 6 total
	allDue := append([]pgtype.UUID{f.CardID}, extra[:4]...)
	unseenCard := extra[4]

	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, allDue, window)
	toReview, blocked := allDue[0:3], allDue[3:5]
	gradeCards(t, tx, f.UserID, now, toReview)

	s := defaultSettings()
	s.RevPerDay = 3
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 0 {
		t.Fatalf("got %d cards, want 0 (total spent, unseen card %s must not flow, #118)", len(batch.Cards), unseenCard.String())
	}
	for _, id := range blocked {
		for _, c := range batch.Cards {
			if c.CardID == id {
				t.Errorf("blocked due card %s was served past the total cap", id.String())
			}
		}
	}
	if !batch.Exhausted {
		t.Error("Exhausted = false, want true (zero remaining budget)")
	}
}

// TestBuildBatch_RevCapHoldsAcrossRefills: rev.perDay=3 with 5 due cards available -- exactly 3
// distinct due cards are ever served across the initial fetch and refills, mirroring
// TestBuildBatch_DefaultCap's new-card cap assertion for the review side.
func TestBuildBatch_RevCapHoldsAcrossRefills(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 4) // + f.CardID = 5 total, all due
	allDue := append([]pgtype.UUID{f.CardID}, extra...)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, allDue, window)

	served := map[pgtype.UUID]bool{}
	cur := Cursor{AtStart: true}
	exhausted := false
	for i := 0; i < 10 && !exhausted; i++ {
		s := defaultSettings()
		s.RevPerDay = 3
		batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, cur, 2, now, 0)
		if err != nil {
			t.Fatalf("BuildBatch: %v", err)
		}
		for _, c := range batch.Cards {
			served[c.CardID] = true
		}
		exhausted = batch.Exhausted
		if !exhausted {
			cur, err = DecodeCursor(batch.Cursor)
			if err != nil {
				t.Fatalf("DecodeCursor: %v", err)
			}
		}
	}
	if !exhausted {
		t.Fatalf("did not reach Exhausted within 10 fetches")
	}
	if len(served) != 3 {
		t.Errorf("served %d distinct due cards, want 3", len(served))
	}
}

// TestBuildBatch_LearningCardSurvivesSpentTotal (#118 regression): a learning-state card left
// over from a prior day (last_review before today, so it isn't excluded as "already touched
// today") must still be served once the day's combined total is fully spent by a due card --
// learning/relearning cards are never subject to the daily-limit system (#101/#115/#118 doc
// comments on ListDueCardsForStudy). BuildBatch once skipped the query entirely when the total hit
// zero, silently dropping cards exactly like this one.
func TestBuildBatch_LearningCardSurvivesSpentTotal(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 1) // + f.CardID = 2 total
	consumedCard := f.CardID
	learningCard := extra[0]
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	insertDueCard(t, tx, f.UserID, consumedCard, window)
	gradeCards(t, tx, f.UserID, now, []pgtype.UUID{consumedCard}) // spends the day's rev.perDay=1 total

	if _, err := tx.Exec(ctx,
		`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review)
		 VALUES ($1, $2, $3, 1, 1, 2.5, 5.0, $4)`,
		f.UserID, learningCard, window.Start.Add(dueCardOffset), window.Start.Add(-24*time.Hour),
	); err != nil {
		t.Fatalf("insert learning card: %v", err)
	}

	s := defaultSettings()
	s.RevPerDay = 1
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 1 || batch.Cards[0].CardID != learningCard {
		t.Fatalf("got %d cards, want exactly the learning card %s: %+v", len(batch.Cards), learningCard.String(), batch.Cards)
	}
	if !batch.Exhausted {
		t.Error("Exhausted = false, want true (nothing else left today)")
	}
}

// TestBuildBatch_TotalExhaustionEdgeCase (#118): the day's combined total lands exactly on a page
// boundary (5 due cards, rev.perDay=5, page limit 5), so the first fetch comes back full and cannot
// report Exhausted. Grading all 5 must not leave a phantom refill: the next fetch serves nothing and
// reports Exhausted.
func TestBuildBatch_TotalExhaustionEdgeCase(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 4) // + f.CardID = 5 total, all due
	allDue := append([]pgtype.UUID{f.CardID}, extra...)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, allDue, window)

	s := defaultSettings()
	s.RevPerDay = 5
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 5, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 5 {
		t.Fatalf("got %d cards, want 5", len(batch.Cards))
	}
	gradeCards(t, tx, f.UserID, now, allDue)

	s = defaultSettings()
	s.RevPerDay = 5
	refill, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 5, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch (refill): %v", err)
	}
	if len(refill.Cards) != 0 {
		t.Fatalf("refill got %d cards, want 0 (total spent)", len(refill.Cards))
	}
	if !refill.Exhausted {
		t.Error("refill Exhausted = false, want true (zero remaining budget)")
	}
}

// TestCountStudiedToday_SplitsByState: state_before 0 counts as introduced and 2 as reviewed, each
// card once; learning answers (1, 3) and answers outside the study day count as neither.
func TestCountStudiedToday_SplitsByState(t *testing.T) {
	tx := beginTx(t)
	f := seedFixture(t, tx)
	cards := append([]pgtype.UUID{f.CardID}, seedCards(t, tx, f, 3)...)
	window := testStudyDay(0)
	for _, r := range []struct {
		card        int
		at          time.Time
		stateBefore int16
	}{
		{0, window.Start, 0}, // the window's first instant is inside it
		{0, window.Start.Add(time.Minute), 1},
		{1, window.Start.Add(time.Hour), 2},
		{1, window.Start.Add(2 * time.Hour), 2},
		{1, window.Start.Add(3 * time.Hour), 3},
		{2, window.Start.Add(time.Hour), 2},
		{3, window.End, 0}, // and its last is not
		{3, window.Start.Add(-time.Second), 2},
	} {
		insertReviewLogRow(t, tx, f.UserID, cards[r.card], fsrs.Good, r.at, r.stateBefore)
	}

	got := countStudiedToday(t, tx, f.UserID, f.DeckID, window)
	if got.IntroducedCount != 1 || got.ReviewedCount != 2 {
		t.Errorf("CountStudiedToday = %+v, want 1 introduced and 2 reviewed", got)
	}
}

// TestCountStudiedToday_LapseNotIntroduced: a review_log row carrying state_before = 2 (a
// lapse) leaves the day's introduction count untouched (#101 plan §7.6, plan finding §0.2).
func TestCountStudiedToday_LapseNotIntroduced(t *testing.T) {
	tx := beginTx(t)
	f := seedFixture(t, tx)
	window := testStudyDay(0)
	insertReviewLogRow(t, tx, f.UserID, f.CardID, fsrs.Again, window.Start.Add(time.Hour), 2)

	if got := countStudiedToday(t, tx, f.UserID, f.DeckID, window).IntroducedCount; got != 0 {
		t.Errorf("IntroducedCount = %d, want 0", got)
	}
}

// TestCountStudiedToday_DuplicateRowsCountOnce: two state_before = 0 rows for the same card
// (the out-of-order-replay shape, plan finding §0.3) consume exactly one of the allowance (#101
// plan §7.7).
func TestCountStudiedToday_DuplicateRowsCountOnce(t *testing.T) {
	tx := beginTx(t)
	f := seedFixture(t, tx)
	window := testStudyDay(0)
	insertReviewLogRow(t, tx, f.UserID, f.CardID, fsrs.Good, window.Start.Add(time.Hour), 0)
	insertReviewLogRow(t, tx, f.UserID, f.CardID, fsrs.Again, window.Start.Add(2*time.Hour), 0)

	if got := countStudiedToday(t, tx, f.UserID, f.DeckID, window).IntroducedCount; got != 1 {
		t.Errorf("IntroducedCount = %d, want 1", got)
	}
}

// TestBuildBatch_RevOrderIntervalAsc: three due cards with distinct scheduled_days, seeded out of
// id order -- rev.order=intervalAsc serves them shortest interval first regardless of id or due
// date (#116).
func TestBuildBatch_RevOrderIntervalAsc(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 2)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	// f.CardID=30d, extra[0]=10d, extra[1]=20d -- ascending order is extra[0], extra[1], f.CardID.
	insertDueCardWithSchedule(t, tx, f.UserID, f.CardID, window, 30)
	insertDueCardWithSchedule(t, tx, f.UserID, extra[0], window, 10)
	insertDueCardWithSchedule(t, tx, f.UserID, extra[1], window, 20)

	s := defaultSettings()
	s.Order = RevOrderIntervalAsc
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	want := []pgtype.UUID{extra[0], extra[1], f.CardID}
	if len(batch.Cards) != len(want) {
		t.Fatalf("got %d cards, want %d", len(batch.Cards), len(want))
	}
	for i, c := range batch.Cards {
		if c.CardID != want[i] {
			t.Errorf("position %d: got card %s, want %s", i, c.CardID.String(), want[i].String())
		}
	}
}

// TestBuildBatch_RevOrderIntervalDesc: the same three cards, longest interval first.
func TestBuildBatch_RevOrderIntervalDesc(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 2)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	insertDueCardWithSchedule(t, tx, f.UserID, f.CardID, window, 30)
	insertDueCardWithSchedule(t, tx, f.UserID, extra[0], window, 10)
	insertDueCardWithSchedule(t, tx, f.UserID, extra[1], window, 20)

	s := defaultSettings()
	s.Order = RevOrderIntervalDesc
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	want := []pgtype.UUID{f.CardID, extra[1], extra[0]}
	if len(batch.Cards) != len(want) {
		t.Fatalf("got %d cards, want %d", len(batch.Cards), len(want))
	}
	for i, c := range batch.Cards {
		if c.CardID != want[i] {
			t.Errorf("position %d: got card %s, want %s", i, c.CardID.String(), want[i].String())
		}
	}
}

// TestBuildBatch_NewCardOrder_ImportDuePosition (#82): new cards sort by their persisted Anki
// import_due_position, not creation/card-id order -- seedCards returns ids in insertion order, so
// scrambling position relative to that order is what would catch a regression to id-only sorting.
// f.CardID keeps its default NULL position and must sort after every real-position card, the same
// behavior non-imported cards had before #82.
func TestBuildBatch_NewCardOrder_ImportDuePosition(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	cards := seedCards(t, tx, f, 3)
	setImportDuePosition(t, tx, cards[0], 30)
	setImportDuePosition(t, tx, cards[1], 10)
	setImportDuePosition(t, tx, cards[2], 20)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	want := []pgtype.UUID{cards[1], cards[2], cards[0], f.CardID}
	if len(batch.Cards) != len(want) {
		t.Fatalf("got %d cards, want %d", len(batch.Cards), len(want))
	}
	for i, c := range batch.Cards {
		if c.CardID != want[i] {
			t.Errorf("position %d: got card %s, want %s", i, c.CardID.String(), want[i].String())
		}
	}
}

// TestBuildBatch_NewCardCap_ImportDuePosition (#82, #101): the new-card daily-cap boundary ranks
// by (import_due_position, id), the same order raw_key sorts new rows by, not by id alone --
// otherwise the cap and the display order could disagree about which cards count as "first".
func TestBuildBatch_NewCardCap_ImportDuePosition(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	cards := seedCards(t, tx, f, 3)
	// Ascending position order is cards[1](10), cards[2](20), cards[0](30), f.CardID(40) -- a cap
	// of 2 must admit cards[1] and cards[2], not the two lowest card_ids.
	setImportDuePosition(t, tx, f.CardID, 40)
	setImportDuePosition(t, tx, cards[0], 30)
	setImportDuePosition(t, tx, cards[1], 10)
	setImportDuePosition(t, tx, cards[2], 20)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	s := defaultSettings()
	s.NewPerDay = 2
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	want := []pgtype.UUID{cards[1], cards[2]}
	if len(batch.Cards) != len(want) {
		t.Fatalf("got %d cards, want %d: %v", len(batch.Cards), len(want), batch.Cards)
	}
	for i, c := range batch.Cards {
		if c.CardID != want[i] {
			t.Errorf("position %d: got card %s, want %s", i, c.CardID.String(), want[i].String())
		}
	}
}

// TestBuildBatch_PriorityMixed_NewCardOrder_ImportDuePosition (#82): under priority=mixed,
// ListNewCardsForStudy's own (position, id) ordering, cursor, and cap govern the new-card side of
// the interleave -- the query most likely to regress silently back to id-only ordering, since it
// has no shared "scored" CTE with ListDueCardsForStudy.
func TestBuildBatch_PriorityMixed_NewCardOrder_ImportDuePosition(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	cards := seedCards(t, tx, f, 2)
	setImportDuePosition(t, tx, f.CardID, 20)
	setImportDuePosition(t, tx, cards[0], 5)
	setImportDuePosition(t, tx, cards[1], 10)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	s := defaultSettings()
	s.Priority = PriorityMixed
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	want := []pgtype.UUID{cards[0], cards[1], f.CardID}
	if len(batch.Cards) != len(want) {
		t.Fatalf("got %d cards, want %d: %v", len(batch.Cards), len(want), batch.Cards)
	}
	for i, c := range batch.Cards {
		if c.CardID != want[i] {
			t.Errorf("position %d: got card %s, want %s", i, c.CardID.String(), want[i].String())
		}
	}
}

// TestBuildBatch_RevOrderRandom_StableWithinDay: rev.order=random reshuffles per study day but
// two fetches within the same study day (the same hash_seed, #116) return the identical order --
// the property pagination across refills depends on.
func TestBuildBatch_RevOrderRandom_StableWithinDay(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 7)
	allDue := append([]pgtype.UUID{f.CardID}, extra...)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, allDue, window)

	fetch := func() []pgtype.UUID {
		s := defaultSettings()
		s.Order = RevOrderRandom
		batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
		if err != nil {
			t.Fatalf("BuildBatch: %v", err)
		}
		ids := make([]pgtype.UUID, len(batch.Cards))
		for i, c := range batch.Cards {
			ids[i] = c.CardID
		}
		return ids
	}

	order1 := fetch()
	order2 := fetch()
	if len(order1) != len(allDue) {
		t.Fatalf("got %d cards, want %d", len(order1), len(allDue))
	}
	for i := range order1 {
		if order1[i] != order2[i] {
			t.Errorf("position %d: order1=%s order2=%s, want the same order within one study day", i, order1[i].String(), order2[i].String())
		}
	}
}

// TestBuildBatch_RevOrderRandom_ReshufflesNextDay: the same deck, fetched on two different study
// days, gets two different orderings (overwhelmingly likely with 8 cards and an md5-derived key --
// a false failure here would need every one of 8 cards to land in the same relative position by
// chance across an independent hash_seed).
func TestBuildBatch_RevOrderRandom_ReshufflesNextDay(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 7)
	allDue := append([]pgtype.UUID{f.CardID}, extra...)
	day1 := testStudyDay(0)
	insertDueCards(t, tx, f.UserID, allDue, day1)

	fetch := func(window StudyDay) []pgtype.UUID {
		s := defaultSettings()
		s.Order = RevOrderRandom
		batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, window.Start.Add(time.Hour), 0)
		if err != nil {
			t.Fatalf("BuildBatch: %v", err)
		}
		ids := make([]pgtype.UUID, len(batch.Cards))
		for i, c := range batch.Cards {
			ids[i] = c.CardID
		}
		return ids
	}

	order1 := fetch(day1)
	order2 := fetch(testStudyDay(1))
	if len(order1) != len(order2) {
		t.Fatalf("got %d and %d cards, want equal counts", len(order1), len(order2))
	}
	same := true
	for i := range order1 {
		if order1[i] != order2[i] {
			same = false
			break
		}
	}
	if same {
		t.Errorf("day1 and day2 orders are identical, want a reshuffle across study days: %v", order1)
	}
}

// TestBuildBatch_PriorityNew: priority=new serves the unseen card ahead of the
// due card, the reverse of the due default (#116, #118).
func TestBuildBatch_PriorityNew(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 1)
	unseenCard := extra[0]
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCard(t, tx, f.UserID, f.CardID, window)

	s := defaultSettings()
	s.Priority = PriorityNew
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 2 {
		t.Fatalf("got %d cards, want 2", len(batch.Cards))
	}
	if batch.Cards[0].CardID != unseenCard || !batch.Cards[0].Unseen {
		t.Errorf("position 0: got card %s unseen=%v, want the unseen card first", batch.Cards[0].CardID.String(), batch.Cards[0].Unseen)
	}
	if batch.Cards[1].CardID != f.CardID || batch.Cards[1].Unseen {
		t.Errorf("position 1: got card %s unseen=%v, want the due card second", batch.Cards[1].CardID.String(), batch.Cards[1].Unseen)
	}
}

// TestBuildBatch_PriorityNewBackfillsDue (#118): new.perDay=1 ceilings the new side even though 2
// are available; rev.perDay=10 (the combined total) with 15 due cards available means due backfills
// whatever's left of the total once the 1 new card is taken -- exactly #118's own worked example
// (new priority: fill new first, spill the remainder into due).
func TestBuildBatch_PriorityNewBackfillsDue(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 16) // + f.CardID = 17 unseen total
	dueCards := extra[:15]
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, dueCards, window)

	s := defaultSettings()
	s.NewPerDay = 1
	s.RevPerDay = 10
	s.Priority = PriorityNew
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 10 {
		t.Fatalf("got %d cards, want 10 (the combined total)", len(batch.Cards))
	}
	unseenCount, dueCount := 0, 0
	for _, c := range batch.Cards {
		if c.Unseen {
			unseenCount++
		} else {
			dueCount++
		}
	}
	if unseenCount != 1 {
		t.Errorf("got %d unseen cards, want 1 (new.perDay ceiling)", unseenCount)
	}
	if dueCount != 9 {
		t.Errorf("got %d due cards, want 9 (backfilling the remaining total)", dueCount)
	}

	// Cross-check against PriorityAllocate: the cards the SQL cutoffs actually serve must match
	// the Go-side formula behind "Left today". wantNew/wantDue use the same inputs BuildBatch was
	// called with -- nothing has been graded, so newRemaining/totalRemaining still equal
	// newPerDay/revPerDay, and newAvailable/dueAvailable are exactly what was seeded.
	wantNew, wantDue := PriorityAllocate(PriorityNew, 1, 10, int64(len(extra)-len(dueCards))+1, int64(len(dueCards)))
	if int32(unseenCount) != wantNew || int32(dueCount) != wantDue {
		t.Errorf("BuildBatch served (%d new, %d due), PriorityAllocate predicts (%d, %d) -- the two allocation paths disagree", unseenCount, dueCount, wantNew, wantDue)
	}
}

// TestBuildBatch_PriorityDueBackfillsNew (#118): only 3 due cards are available against
// rev.perDay=10 (the combined total); new.perDay=DefaultNewPerDay doesn't bind, so new backfills
// the remaining 7 of the total once due is exhausted -- #118's due-priority worked example.
func TestBuildBatch_PriorityDueBackfillsNew(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 17) // + f.CardID = 18 unseen total
	dueCards := append([]pgtype.UUID{f.CardID}, extra[:2]...)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, dueCards, window)

	s := defaultSettings()
	s.RevPerDay = 10
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 10 {
		t.Fatalf("got %d cards, want 10 (the combined total)", len(batch.Cards))
	}
	unseenCount, dueCount := 0, 0
	for _, c := range batch.Cards {
		if c.Unseen {
			unseenCount++
		} else {
			dueCount++
		}
	}
	if dueCount != 3 {
		t.Errorf("got %d due cards, want 3 (all that's available)", dueCount)
	}
	if unseenCount != 7 {
		t.Errorf("got %d unseen cards, want 7 (backfilling the remaining total)", unseenCount)
	}

	// Cross-check against PriorityAllocate -- see the sibling PriorityNewBackfillsDue test's
	// comment for why this matters. newAvailable is extra minus the 2 of it marked due (f.CardID
	// makes the 3rd due card, and isn't part of extra).
	wantNew, wantDue := PriorityAllocate(PriorityDue, DefaultNewPerDay, 10, int64(len(extra)-2), int64(len(dueCards)))
	if int32(unseenCount) != wantNew || int32(dueCount) != wantDue {
		t.Errorf("BuildBatch served (%d new, %d due), PriorityAllocate predicts (%d, %d) -- the two allocation paths disagree", unseenCount, dueCount, wantNew, wantDue)
	}
}

// TestBuildBatch_PriorityMixed_ServesBoth: priority=mixed serves both due and unseen cards in one
// batch (the two-query interleave path, #116) without losing or duplicating either.
func TestBuildBatch_PriorityMixed_ServesBoth(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 5) // + f.CardID = 6 total
	dueCards := append([]pgtype.UUID{f.CardID}, extra[:2]...)
	unseenCards := extra[2:]
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, dueCards, window)

	s := defaultSettings()
	s.Priority = PriorityMixed
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if !batch.Exhausted {
		t.Errorf("Exhausted = false, want true (both sub-fetches undersized)")
	}
	seenDue, seenUnseen := map[pgtype.UUID]bool{}, map[pgtype.UUID]bool{}
	for _, c := range batch.Cards {
		if c.Unseen {
			seenUnseen[c.CardID] = true
		} else {
			seenDue[c.CardID] = true
		}
	}
	if len(seenDue) != len(dueCards) {
		t.Errorf("got %d distinct due cards, want %d", len(seenDue), len(dueCards))
	}
	if len(seenUnseen) != len(unseenCards) {
		t.Errorf("got %d distinct unseen cards, want %d", len(seenUnseen), len(unseenCards))
	}
	if len(batch.Cards) != len(dueCards)+len(unseenCards) {
		t.Errorf("got %d total cards, want %d (no loss or duplication)", len(batch.Cards), len(dueCards)+len(unseenCards))
	}
}

// TestBuildBatch_PriorityMixed_TotalZeroBlocksBothSides (#118): rev.perDay=0 under mixed mode
// blocks the whole combined total -- BuildBatch short-circuits before either sub-query runs, so
// neither due nor new cards flow. Mixed-mode counterpart of TestBuildBatch_TotalZeroPerDay.
func TestBuildBatch_PriorityMixed_TotalZeroBlocksBothSides(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	seedCards(t, tx, f, 2) // + f.CardID = 3 total, 2 unseen
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCard(t, tx, f.UserID, f.CardID, window)

	s := defaultSettings()
	s.RevPerDay = 0
	s.Priority = PriorityMixed
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 0 {
		t.Fatalf("got %d cards, want 0 (total.perDay=0 blocks new cards too, #118)", len(batch.Cards))
	}
	if !batch.Exhausted {
		t.Error("Exhausted = false, want true (zero remaining budget)")
	}
}

// TestBuildBatch_PriorityMixed_NewCapBlocksNewSide: new.perDay=0 under mixed mode blocks the new
// sub-query entirely while the review sub-query keeps flowing -- the mixed-mode counterpart of
// TestBuildBatch_ZeroPerDay, exercising ListNewCardsForStudy's own new_remaining check.
func TestBuildBatch_PriorityMixed_NewCapBlocksNewSide(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 2) // + f.CardID = 3 total
	dueCards := append([]pgtype.UUID{f.CardID}, extra[0])
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, dueCards, window)

	s := defaultSettings()
	s.NewPerDay = 0
	s.Priority = PriorityMixed
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != len(dueCards) {
		t.Fatalf("got %d cards, want %d (the due cards only)", len(batch.Cards), len(dueCards))
	}
	for _, c := range batch.Cards {
		if c.Unseen {
			t.Errorf("card %s: unseen=true, want false (new cards must be fully blocked)", c.CardID.String())
		}
	}
}

// TestBuildBatch_PriorityMixed_ExhaustedRequiresNoTruncation: 15 due cards + 15 unseen cards against
// a limit of 20 -- each sub-fetch individually comes back undersized (15 < 20), but their combined
// count (30) exceeds limit, so interleave truncates the display to 20 and 10 fetched-but-unpicked
// rows remain for the next refill. Exhausted must be false (a bug caught in review: marking it
// true here silently drops those 10 cards for the rest of the session, since the client never
// refills once Exhausted is true).
func TestBuildBatch_PriorityMixed_ExhaustedRequiresNoTruncation(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 29) // + f.CardID = 30 total unseen
	dueCards := append([]pgtype.UUID{f.CardID}, extra[:14]...)
	unseenCards := extra[14:]
	if len(dueCards) != 15 || len(unseenCards) != 15 {
		t.Fatalf("test setup: got %d due, %d unseen, want 15 and 15", len(dueCards), len(unseenCards))
	}
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, dueCards, window)

	s := defaultSettings()
	s.Priority = PriorityMixed
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 20, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if batch.Exhausted {
		t.Error("Exhausted = true, want false (combined 30 rows truncated to the 20-card limit, 10 remain unserved)")
	}
	if len(batch.Cards) != 20 {
		t.Fatalf("got %d cards, want 20 (the limit)", len(batch.Cards))
	}
	if batch.Cursor == "" {
		t.Error("Cursor is empty, want a non-empty cursor so the remaining 10 cards can be fetched on refill")
	}
}

// TestBuildBatch_DueLookAhead: a review-state card due 20 minutes after now is excluded at the
// default zero look-ahead (#154, due<=now) and served once lookAheadMinutes widens past it.
// newPerDay is passed 0 so the fixture's own card can't also qualify as unseen once given a
// user_card_state row -- the only candidate is the future-due one.
func TestBuildBatch_DueLookAhead(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	if _, err := tx.Exec(ctx,
		`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review)
		 VALUES ($1, $2, $3, 2, 1, 2.5, 5.0, $4)`,
		f.UserID, f.CardID, now.Add(20*time.Minute), window.Start.Add(-24*time.Hour),
	); err != nil {
		t.Fatalf("insert future-due card: %v", err)
	}

	s := defaultSettings()
	s.NewPerDay = 0
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch (zero look-ahead): %v", err)
	}
	if len(batch.Cards) != 0 {
		t.Fatalf("zero look-ahead: got %d cards, want 0 (card is due 20m from now)", len(batch.Cards))
	}

	s = defaultSettings()
	s.NewPerDay = 0
	s.LookAheadMinutes = 30
	batch, err = BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch (30m look-ahead): %v", err)
	}
	if len(batch.Cards) != 1 || batch.Cards[0].CardID != f.CardID {
		t.Fatalf("30m look-ahead: got %d cards, want 1 (the future-due card)", len(batch.Cards))
	}
}

// TestCountQueueForUser_PerDeckLookAhead: two decks owned by the same user, each with one card
// due 20 minutes from now -- deckA configured with 0 look-ahead, deckB with 30 (#154). The
// unnest/ordinality array join in CountQueueForUser must apply each deck's own value, not the
// same scalar to every row: deckA's card stays excluded, deckB's is counted as due.
func TestCountQueueForUser_PerDeckLookAhead(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	fA := seedFixture(t, tx)

	var deckB, cardB pgtype.UUID
	if err := tx.QueryRow(ctx,
		`INSERT INTO decks (owner_id, name, preset) VALUES ($1, 'D2', '{"due":{"lookAheadMinutes":30}}'::jsonb) RETURNING id`,
		fA.UserID,
	).Scan(&deckB); err != nil {
		t.Fatalf("insert second deck: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO deck_access (deck_id, user_id, can_view, can_study, can_edit_content, can_edit_settings, can_manage_access, can_delete)
		 VALUES ($1, $2, true, true, true, true, true, true)`,
		deckB, fA.UserID,
	); err != nil {
		t.Fatalf("insert deck_access for second deck: %v", err)
	}
	var noteB pgtype.UUID
	if err := tx.QueryRow(ctx,
		`INSERT INTO notes (guid, owner_id, note_type_id, deck_id, fields, checksum) VALUES ($1, $2, $3, $4, '["Q","A"]'::jsonb, 1) RETURNING id`,
		fmt.Sprintf("guid-%d", nextSeq()), fA.UserID, fA.NoteTypeID, deckB,
	).Scan(&noteB); err != nil {
		t.Fatalf("insert note for second deck: %v", err)
	}
	if err := tx.QueryRow(ctx,
		`INSERT INTO cards (note_id, template_id, ordinal, deck_id) VALUES ($1, $2, 0, $3) RETURNING id`,
		noteB, fA.TemplateID, deckB,
	).Scan(&cardB); err != nil {
		t.Fatalf("insert card for second deck: %v", err)
	}

	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	for _, c := range []pgtype.UUID{fA.CardID, cardB} {
		if _, err := tx.Exec(ctx,
			`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review)
			 VALUES ($1, $2, $3, 2, 1, 2.5, 5.0, $4)`,
			fA.UserID, c, now.Add(20*time.Minute), window.Start.Add(-24*time.Hour),
		); err != nil {
			t.Fatalf("insert future-due card: %v", err)
		}
	}

	rows, err := db.New(tx).CountQueueForUser(ctx, db.CountQueueForUserParams{
		UserID:           fA.UserID,
		StudyDayStart:    pgtype.Timestamptz{Time: window.Start, Valid: true},
		Now:              pgtype.Timestamptz{Time: now, Valid: true},
		DeckIds:          []pgtype.UUID{fA.DeckID, deckB},
		LookAheadMinutes: []int32{0, 30},
		CurrentClassDays: []int32{ReleaseGateOff, ReleaseGateOff},
	})
	if err != nil {
		t.Fatalf("CountQueueForUser: %v", err)
	}
	got := make(map[pgtype.UUID]int64, len(rows))
	for _, r := range rows {
		got[r.DeckID] = r.DueCount
	}
	if got[fA.DeckID] != 0 {
		t.Errorf("deckA (0 look-ahead) due_count = %d, want 0", got[fA.DeckID])
	}
	if got[deckB] != 1 {
		t.Errorf("deckB (30 look-ahead) due_count = %d, want 1", got[deckB])
	}
}

// -- #172: extraRounds re-grants one more full preset per round, for this fetch only ----------

// TestBuildBatch_ExtraRoundServesOnePresetMore: 20 introductions already logged today (the
// deck's DefaultNewPerDay), plus 46 further never-seen cards -- extraRounds=1 serves exactly one
// more preset's worth (20, not all 46), and extraRounds=2 (a fresh, independent read against the
// same unconsumed state) serves exactly two presets' worth (40, still not all 46). Proves the
// mechanism is a bounded re-grant sized to (1+extraRounds)*preset, not the unlimited/infinite
// bypass the plan's Q1 explicitly rejected.
func TestBuildBatch_ExtraRoundServesOnePresetMore(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 65) // + f.CardID = 66 unseen total
	all := append([]pgtype.UUID{f.CardID}, extra...)
	toIntroduce, rest := all[0:20], all[20:] // 46 further unseen cards beyond the preset

	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	gradeCards(t, tx, f.UserID, now, toIntroduce)

	batch1, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), Cursor{AtStart: true}, 100, now, 1)
	if err != nil {
		t.Fatalf("BuildBatch extraRounds=1: %v", err)
	}
	if len(batch1.Cards) != 20 {
		t.Fatalf("extraRounds=1: got %d cards, want 20 (one preset's worth of the %d further cards, not all of them)", len(batch1.Cards), len(rest))
	}

	batch2, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), Cursor{AtStart: true}, 100, now, 2)
	if err != nil {
		t.Fatalf("BuildBatch extraRounds=2: %v", err)
	}
	if len(batch2.Cards) != 40 {
		t.Fatalf("extraRounds=2: got %d cards, want 40 (two presets' worth, proving the multiplier is (1+extraRounds))", len(batch2.Cards))
	}
}

// TestBuildBatch_ExtraRoundServesPastCombinedTotal mirrors TestBuildBatch_TotalAtLimitBlocksNewToo
// (#118): rev.perDay=3 with 3 already reviewed today spends the combined total, leaving 2 further
// due cards and 3 unseen cards unable to flow (5 available, more than the inflated cap). With
// extraRounds=1, the inflated total (3*(1+1)=6, 3 remaining) admits both the 2 blocked due cards
// and 1 of the unseen cards -- exactly 3, proving both new and review-state cards can now flow
// past the original rev.perDay, bounded by the inflated rev.perDay*(1+extraRounds), not "all
// available".
func TestBuildBatch_ExtraRoundServesPastCombinedTotal(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 7) // + f.CardID = 8 total
	dueCards := append([]pgtype.UUID{f.CardID}, extra[:4]...)
	unseenCards := extra[4:]

	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, dueCards, window)
	toReview, blocked := dueCards[0:3], dueCards[3:5]
	gradeCards(t, tx, f.UserID, now, toReview)

	s := defaultSettings()
	s.RevPerDay = 3
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 1)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 3 {
		t.Fatalf("got %d cards, want 3 (inflated total rev.perDay*(1+1)=6, minus 3 already reviewed)", len(batch.Cards))
	}
	seen := map[pgtype.UUID]bool{}
	for _, c := range batch.Cards {
		seen[c.CardID] = true
	}
	for _, id := range blocked {
		if !seen[id] {
			t.Errorf("blocked due card %s did not flow under extraRounds=1", id.String())
		}
	}
	unseenSet := map[pgtype.UUID]bool{}
	for _, id := range unseenCards {
		unseenSet[id] = true
	}
	var unseenServed int
	for _, c := range batch.Cards {
		if c.Unseen {
			unseenServed++
			if !unseenSet[c.CardID] {
				t.Errorf("served unseen card %s is not one of the seeded unseen cards", c.CardID.String())
			}
		}
	}
	if unseenServed != 1 {
		t.Errorf("got %d unseen cards served, want 1 (backfilling the remaining inflated total)", unseenServed)
	}
}

// TestBuildBatch_ExtraRoundsZeroIsIdentical: the same fixture and assertions as
// TestBuildBatch_AtLimitDueCardsStillFlow, but calling BuildBatch with extraRounds explicitly 0 --
// confirms effectiveNewPerDay/effectiveRevPerDay collapse to newPerDay/revPerDay exactly, so every
// existing (unflagged) call path is unaffected by #172.
func TestBuildBatch_ExtraRoundsZeroIsIdentical(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 23) // + f.CardID = 24 total
	all := append([]pgtype.UUID{f.CardID}, extra...)
	toIntroduce, dueCard := all[0:20], all[23]

	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	gradeCards(t, tx, f.UserID, now, toIntroduce)
	insertDueCard(t, tx, f.UserID, dueCard, window)

	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), Cursor{AtStart: true}, 30, now, 0)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 1 || batch.Cards[0].CardID != dueCard || batch.Cards[0].Unseen {
		t.Fatalf("extraRounds=0: got %d cards, want exactly the due card (identical to the pre-#172 cap behavior)", len(batch.Cards))
	}
}

// TestBuildBatch_ExtraRoundStillExcludesReviewedToday: a card due now but already reviewed
// earlier the same study day stays excluded even under a large extraRounds -- the study-day
// last_review predicate is a correctness filter, not a limit, and extraRounds only touches the
// limit (Q3, resolved decisions).
func TestBuildBatch_ExtraRoundStillExcludesReviewedToday(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	if _, err := tx.Exec(ctx,
		`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review)
		 VALUES ($1, $2, $3, 2, 1, 2.5, 5.0, $4)`,
		f.UserID, f.CardID, now, window.Start.Add(30*time.Minute),
	); err != nil {
		t.Fatalf("insert reviewed-today card: %v", err)
	}

	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), Cursor{AtStart: true}, 30, now, 20)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 0 {
		t.Fatalf("got %d cards, want 0 (card already reviewed today must stay excluded even under extraRounds=20)", len(batch.Cards))
	}
}

// TestBuildBatch_ExtraRoundStillExcludesSuspendedAndBuried: the suspended/buried predicates hold
// the same way under a large extraRounds -- extraRounds only inflates the two quantity ceilings,
// never the correctness filters.
func TestBuildBatch_ExtraRoundStillExcludesSuspendedAndBuried(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 1)
	suspendedCard := f.CardID
	buriedCard := extra[0]
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)

	if _, err := tx.Exec(ctx,
		`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review, suspended)
		 VALUES ($1, $2, $3, 2, 1, 2.5, 5.0, $4, true)`,
		f.UserID, suspendedCard, window.Start.Add(dueCardOffset), window.Start.Add(-24*time.Hour),
	); err != nil {
		t.Fatalf("insert suspended card: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review, buried_until)
		 VALUES ($1, $2, $3, 2, 1, 2.5, 5.0, $4, $5)`,
		f.UserID, buriedCard, window.Start.Add(dueCardOffset), window.Start.Add(-24*time.Hour), window.Start.AddDate(0, 0, 1),
	); err != nil {
		t.Fatalf("insert buried card: %v", err)
	}

	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, defaultSettings(), Cursor{AtStart: true}, 30, now, 20)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 0 {
		t.Fatalf("got %d cards, want 0 (suspended and buried cards stay excluded even under extraRounds=20): %+v", len(batch.Cards), batch.Cards)
	}
}

// TestBuildBatch_PriorityMixed_ExtraRound: the mixed path (buildMixedBatch) inflates both sides
// and still interleaves -- guards against the newRemaining/totalRemaining values only reaching one
// of the two sub-queries. new.perDay=rev.perDay=2 with extraRounds=1 inflates both to 4; 6 due
// cards and 4 unseen cards are available, so the combined total is capped at 4 (not all 10) and
// both sides are represented in the result.
func TestBuildBatch_PriorityMixed_ExtraRound(t *testing.T) {
	tx := beginTx(t)
	ctx := context.Background()
	p := mustDefaultParams(t)
	f := seedFixture(t, tx)
	extra := seedCards(t, tx, f, 9) // + f.CardID = 10 total
	dueCards := append([]pgtype.UUID{f.CardID}, extra[:5]...)
	window := testStudyDay(0)
	now := window.Start.Add(time.Hour)
	insertDueCards(t, tx, f.UserID, dueCards, window)

	s := defaultSettings()
	s.NewPerDay = 2
	s.RevPerDay = 2
	s.Priority = PriorityMixed
	batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 100, now, 1)
	if err != nil {
		t.Fatalf("BuildBatch: %v", err)
	}
	if len(batch.Cards) != 4 {
		t.Fatalf("got %d cards, want 4 (inflated combined total, both new.perDay and rev.perDay = 2*(1+1))", len(batch.Cards))
	}
	var unseenCount, dueCount int
	for _, c := range batch.Cards {
		if c.Unseen {
			unseenCount++
		} else {
			dueCount++
		}
	}
	if unseenCount == 0 || dueCount == 0 {
		t.Errorf("got %d unseen, %d due -- want both sides represented under the mixed interleave", unseenCount, dueCount)
	}
}

// TestBuildBatch_RevCapAgreesWithRevOrder (#219): the daily rev cap's boundary must pick exactly
// the first RevPerDay cards of the display order, for every rev.order under both priorities. The
// order and its cutoff are computed by separate copies of the same key in reviews.sql, so drift
// between the copies serves a set the order would not have ranked first. Six cards, all review
// state, scheduled_days scrambled relative to due so each order ranks them differently.
func TestBuildBatch_RevCapAgreesWithRevOrder(t *testing.T) {
	orders := []RevOrder{RevOrderDue, RevOrderRandom, RevOrderIntervalAsc, RevOrderIntervalDesc}
	priorities := []Priority{PriorityDue, PriorityMixed}
	for _, order := range orders {
		for _, priority := range priorities {
			t.Run(string(order)+"/"+string(priority), func(t *testing.T) {
				tx := beginTx(t)
				ctx := context.Background()
				p := mustDefaultParams(t)
				f := seedFixture(t, tx)
				cards := append([]pgtype.UUID{f.CardID}, seedCards(t, tx, f, 5)...)
				window := testStudyDay(0)
				now := window.Start.Add(time.Hour)
				for i, days := range []int32{40, 10, 60, 20, 50, 30} {
					if _, err := tx.Exec(ctx,
						`INSERT INTO user_card_state (user_id, card_id, due, state, reps, stability, difficulty, last_review, scheduled_days)
						 VALUES ($1, $2, $3, 2, 1, 2.5, 5.0, $4, $5)`,
						f.UserID, cards[i], window.Start.Add(dueCardOffset+time.Duration(i)*time.Minute), window.Start.Add(-24*time.Hour), days,
					); err != nil {
						t.Fatalf("insert review card %d: %v", i, err)
					}
				}

				s := defaultSettings()
				s.Order = order
				s.Priority = priority
				full, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
				if err != nil {
					t.Fatalf("BuildBatch (uncapped): %v", err)
				}
				if len(full.Cards) != len(cards) {
					t.Fatalf("uncapped batch has %d cards, want %d", len(full.Cards), len(cards))
				}

				s.RevPerDay = 3
				var served []pgtype.UUID
				cur := Cursor{AtStart: true}
				exhausted := false
				for i := 0; i < 10 && !exhausted; i++ {
					batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, cur, 1, now, 0)
					if err != nil {
						t.Fatalf("BuildBatch (capped): %v", err)
					}
					for _, c := range batch.Cards {
						served = append(served, c.CardID)
					}
					exhausted = batch.Exhausted
					if !exhausted {
						if cur, err = DecodeCursor(batch.Cursor); err != nil {
							t.Fatalf("DecodeCursor: %v", err)
						}
					}
				}
				if !exhausted {
					t.Fatalf("did not reach Exhausted within 10 fetches")
				}
				if len(served) != 3 {
					t.Fatalf("capped sequence has %d cards, want 3", len(served))
				}
				for i := range served {
					if served[i] != full.Cards[i].CardID {
						t.Errorf("capped position %d: got %s, want %s (the uncapped order's first 3)",
							i, served[i].String(), full.Cards[i].CardID.String())
					}
				}
			})
		}
	}
}

// TestBuildBatch_NewCardCapCrossesSentinel (#219): the new-card cap boundary and the display sort
// must agree on where a position-less (NULL) card ranks relative to real positions, under both
// priorities -- the sentinel is spelled separately in the sort key and in the cap's boundary.
// Real positions first (10, 20), then position-less cards by id: a cap of 3 admits the two real
// ones and the earliest position-less card.
func TestBuildBatch_NewCardCapCrossesSentinel(t *testing.T) {
	for _, priority := range []Priority{PriorityDue, PriorityMixed} {
		t.Run(string(priority), func(t *testing.T) {
			tx := beginTx(t)
			ctx := context.Background()
			p := mustDefaultParams(t)
			f := seedFixture(t, tx)
			cards := seedCards(t, tx, f, 3)
			setImportDuePosition(t, tx, f.CardID, 20)
			setImportDuePosition(t, tx, cards[0], 10)
			window := testStudyDay(0)
			now := window.Start.Add(time.Hour)

			s := defaultSettings()
			s.Priority = priority
			s.NewPerDay = 3
			batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
			if err != nil {
				t.Fatalf("BuildBatch: %v", err)
			}
			want := []pgtype.UUID{cards[0], f.CardID, cards[1]}
			if len(batch.Cards) != len(want) {
				t.Fatalf("got %d cards, want %d: %v", len(batch.Cards), len(want), batch.Cards)
			}
			for i, c := range batch.Cards {
				if c.CardID != want[i] {
					t.Errorf("position %d: got card %s, want %s", i, c.CardID.String(), want[i].String())
				}
			}
		})
	}
}

// TestBuildBatch_HandAddedCardKeepsPlaceBeforeLaterImports (#240): a card authored in DeckShare
// joins the end of the deck's queue as it stands when it is added, so cards imported afterwards
// (higher positions) come after it, instead of the hand-added card being stuck behind every
// imported card forever. The three seeded cards stand in for imported ones.
func TestBuildBatch_HandAddedCardKeepsPlaceBeforeLaterImports(t *testing.T) {
	for _, priority := range []Priority{PriorityDue, PriorityMixed} {
		t.Run(string(priority), func(t *testing.T) {
			tx := beginTx(t)
			ctx := context.Background()
			p := mustDefaultParams(t)
			f := seedFixture(t, tx)
			setImportDuePosition(t, tx, f.CardID, 10)
			early := seedCards(t, tx, f, 1)[0]
			setImportDuePosition(t, tx, early, 20)

			note, err := db.CreateNoteWithCards(ctx, tx, db.CreateNoteParams{
				Guid: "hand-added-guid", Fields: []byte(`["Q","A"]`), Tags: []string{}, Checksum: 1,
				UserID: f.UserID, NoteTypeID: f.NoteTypeID, DeckID: f.DeckID,
			}, []db.DesiredCard{{Ordinal: 0, TemplateID: f.TemplateID}})
			if err != nil {
				t.Fatalf("CreateNoteWithCards: %v", err)
			}
			var handAdded pgtype.UUID
			if err := tx.QueryRow(ctx, `SELECT id FROM cards WHERE note_id = $1`, note.ID).Scan(&handAdded); err != nil {
				t.Fatalf("read hand-added card: %v", err)
			}

			later := seedCards(t, tx, f, 1)[0]
			setImportDuePosition(t, tx, later, 30)

			window := testStudyDay(0)
			now := window.Start.Add(time.Hour)
			s := defaultSettings()
			s.Priority = priority
			batch, err := BuildBatch(ctx, tx, p, f.UserID, f.DeckID, "D", window, s, Cursor{AtStart: true}, 30, now, 0)
			if err != nil {
				t.Fatalf("BuildBatch: %v", err)
			}
			want := []pgtype.UUID{f.CardID, early, handAdded, later}
			if len(batch.Cards) != len(want) {
				t.Fatalf("got %d cards, want %d", len(batch.Cards), len(want))
			}
			for i, c := range batch.Cards {
				if c.CardID != want[i] {
					t.Errorf("position %d: got card %s, want %s", i, c.CardID.String(), want[i].String())
				}
			}
		})
	}
}
