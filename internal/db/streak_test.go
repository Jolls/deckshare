package db

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func dayStrings(days []pgtype.Date) []string {
	out := make([]string, len(days))
	for i, d := range days {
		out[i] = d.Time.Format("2006-01-02")
	}
	return out
}

func juneDate(day int) pgtype.Date {
	return pgtype.Date{Time: time.Date(2026, 6, day, 0, 0, 0, 0, time.UTC), Valid: true}
}

// The skip scan must return exactly the days a plain scan over every row does, including around
// daylight-saving changes, which is where its per-day index bound could go wrong.
func TestListStudyDaysForUser_MatchesPlainBucketing(t *testing.T) {
	for _, tz := range []string{"UTC", "America/New_York", "Pacific/Kiritimati", "Australia/Lord_Howe", "America/Havana"} {
		for _, hour := range []int{0, 1, 2, 4, 23} {
			t.Run(fmt.Sprintf("%s rollover %d", tz, hour), func(t *testing.T) {
				ctx := context.Background()
				tx := beginTx(t)
				user := mustUser(t, tx)
				if _, err := tx.Exec(ctx, `UPDATE users SET timezone = $2, day_start_hour = $3 WHERE id = $1`, user, tz, hour); err != nil {
					t.Fatalf("set timezone: %v", err)
				}
				// Eight days around each daylight-saving change, with a gap from day 5 to day 6.5.
				if _, err := tx.Exec(ctx, `
					INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before, learning_steps_before,
					                        elapsed_days_before, scheduled_days_after, review_kind)
					SELECT $1, uuidv7(), 3, at, 2, 0, 0, 0, 1
					FROM unnest(ARRAY['2026-03-05Z', '2026-04-02Z', '2026-10-01Z', '2026-10-29Z']::timestamptz[]) AS start,
					     generate_series(start, start + interval '8 days', interval '31 minutes') AS at
					WHERE at < start + interval '5 days' OR at > start + interval '6 days 12 hours'`, user); err != nil {
					t.Fatalf("seed review_log: %v", err)
				}

				rows, err := tx.Query(ctx, `
					SELECT DISTINCT ((rl.reviewed_at AT TIME ZONE u.timezone) - make_interval(hours => u.day_start_hour::int))::date AS day
					FROM review_log rl JOIN users u ON u.id = rl.user_id
					WHERE u.id = $1 ORDER BY day`, user)
				if err != nil {
					t.Fatalf("plain bucketing: %v", err)
				}
				want, err := pgx.CollectRows(rows, pgx.RowTo[pgtype.Date])
				if err != nil {
					t.Fatalf("collect plain bucketing: %v", err)
				}
				got, err := New(tx).ListStudyDaysForUser(ctx, user)
				if err != nil {
					t.Fatalf("ListStudyDaysForUser: %v", err)
				}
				if len(want) == 0 || !slices.Equal(dayStrings(got), dayStrings(want)) {
					t.Errorf("study days = %v\nwant %v", dayStrings(got), dayStrings(want))
				}
			})
		}
	}
}

func TestListNewCardDaysForUser_ExcludesImportedAndLearning(t *testing.T) {
	ctx := context.Background()
	tx := beginTx(t)
	user, other := mustUser(t, tx), mustUser(t, tx)
	for _, r := range []struct {
		user   pgtype.UUID
		day    int
		state  int
		ankiID *int64
	}{
		{user, 9, 0, nil}, // before first_day
		{user, 10, 0, nil},
		{user, 11, 0, new(int64(1))}, // imported
		{user, 12, 1, nil},
		{user, 13, 2, nil},
		{other, 14, 0, nil},
	} {
		if _, err := tx.Exec(ctx, `
			INSERT INTO review_log (user_id, card_id, rating, reviewed_at, state_before, learning_steps_before,
			                        elapsed_days_before, scheduled_days_after, review_kind, anki_id)
			VALUES ($1, uuidv7(), 3, $2, $3, 0, 0, 0, 0, $4)`,
			r.user, time.Date(2026, 6, r.day, 12, 0, 0, 0, time.UTC), r.state, r.ankiID); err != nil {
			t.Fatalf("seed review_log: %v", err)
		}
	}
	got, err := New(tx).ListNewCardDaysForUser(ctx, ListNewCardDaysForUserParams{UserID: user, FirstDay: juneDate(10)})
	if err != nil {
		t.Fatalf("ListNewCardDaysForUser: %v", err)
	}
	if want := []string{"2026-06-10"}; !slices.Equal(dayStrings(got), want) {
		t.Errorf("new-card days = %v, want %v", dayStrings(got), want)
	}
}

func TestUpsertStudyDayGoals_KeepsEarnedPoints(t *testing.T) {
	ctx := context.Background()
	tx := beginTx(t)
	q := New(tx)
	user := mustUser(t, tx)
	for _, p := range []UpsertStudyDayGoalsParams{{DeckFinished: true}, {ExtraStudied: true}, {}} {
		p.UserID, p.StudyDay = user, juneDate(15)
		if err := q.UpsertStudyDayGoals(ctx, p); err != nil {
			t.Fatalf("UpsertStudyDayGoals: %v", err)
		}
	}
	got, err := q.GetStudyDayGoals(ctx, GetStudyDayGoalsParams{UserID: user, StudyDay: juneDate(15)})
	if err != nil {
		t.Fatalf("GetStudyDayGoals: %v", err)
	}
	if !got.DeckFinished || got.AllDecksFinished || !got.ExtraStudied {
		t.Errorf("goals = %+v, want deck and extra earned, all decks not", got)
	}
}
