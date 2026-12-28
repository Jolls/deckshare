package http

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/review"
)

// studyGoalsTimeout bounds how long the goal check may hold up a grade response.
const studyGoalsTimeout = 5 * time.Second

// starPoints names the daily star's five points (#336), clockwise from the top. The order is
// starDay.Points' index.
var starPoints = [5]string{"any card", "new card", "one deck", "all decks", "extra"}

// starHints says how to earn each of starPoints, for the /decks tooltip.
var starHints = [5]string{
	"Answer any card",
	"Answer a card you've never seen",
	"Finish a deck: 0 left today",
	"Finish all your decks: 0 left today",
	"Keep studying a deck past its daily limit",
}

// starDay is one study day's star.
type starDay struct {
	Date   time.Time
	Points [5]bool
}

// Earned is how many of the day's five points are filled.
func (d starDay) Earned() int {
	n := 0
	for _, p := range d.Points {
		if p {
			n++
		}
	}
	return n
}

// Hints is the starHints of the day's points that are earned, or of those that are not.
func (d starDay) Hints(earned bool) []string {
	var hints []string
	for i, hint := range starHints {
		if d.Points[i] == earned {
			hints = append(hints, hint)
		}
	}
	return hints
}

// starArms is each point's polygon: centre, inner corner, tip, inner corner. The five tile the star.
var starArms = func() [5]string {
	const outer, inner = 46.0, 20.0
	at := func(radius, degrees float64) string {
		rad := (degrees - 90) * math.Pi / 180
		return fmt.Sprintf("%.1f,%.1f", radius*math.Cos(rad), radius*math.Sin(rad))
	}
	var arms [5]string
	for i := range arms {
		tip := float64(i) * 72
		arms[i] = strings.Join([]string{"0,0", at(inner, tip-36), at(outer, tip), at(inner, tip+36)}, " ")
	}
	return arms
}()

// SVG draws the star inline. Earned points are solid and the rest are outlines, so the state never
// depends on colour; every colour is currentColor, like the /stats charts. Only fixed strings,
// integers and a formatted date are interpolated, so the result is safe as template.HTML.
func (d starDay) SVG() template.HTML {
	var earned []string
	for i, name := range starPoints {
		if d.Points[i] {
			earned = append(earned, name)
		}
	}
	label := fmt.Sprintf("%s: %d of 5 points", d.Date.Format("2006-01-02"), len(earned))
	if len(earned) > 0 {
		label += " (" + strings.Join(earned, ", ") + ")"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="star" viewBox="-50 -50 100 100" role="img" aria-label="%s" xmlns="http://www.w3.org/2000/svg">`, label)
	for i, name := range starPoints {
		fill, state := "none", "not yet"
		if d.Points[i] {
			fill, state = "currentColor", "earned"
		}
		fmt.Fprintf(&b, `<polygon points="%s" fill="%s" stroke="currentColor" stroke-width="3" stroke-linejoin="round"><title>%s: %s</title></polygon>`,
			starArms[i], fill, name, state)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String()) //nolint:gosec // G203: built only from fixed strings, integers and a formatted date, nothing user-controlled
}

// streakView is the streak plus one star per study day, oldest first and ending today.
type streakView struct {
	review.Streak
	Stars []starDay
}

// Today is the current study day's star.
func (v streakView) Today() starDay { return v.Stars[len(v.Stars)-1] }

// loadStreak reads the user's streak and their last nDays stars as of today, their current local
// study date.
func loadStreak(ctx context.Context, q *db.Queries, user db.User, today time.Time, nDays int) (streakView, error) {
	studied, err := q.ListStudyDaysForUser(ctx, user.ID)
	if err != nil {
		return streakView{}, err
	}
	first := today.AddDate(0, 0, -(nDays - 1))
	firstDay := pgtype.Date{Time: first, Valid: true}
	newDays, err := q.ListNewCardDaysForUser(ctx, db.ListNewCardDaysForUserParams{UserID: user.ID, FirstDay: firstDay})
	if err != nil {
		return streakView{}, err
	}
	goals, err := q.ListStudyDayGoalsForUser(ctx, db.ListStudyDayGoalsForUserParams{UserID: user.ID, FirstDay: firstDay})
	if err != nil {
		return streakView{}, err
	}

	stars := make([]starDay, nDays)
	for i := range stars {
		stars[i].Date = first.AddDate(0, 0, i)
	}
	fill := func(day time.Time, point int, earned bool) {
		if i := int(day.Sub(first) / (24 * time.Hour)); earned && !day.Before(first) && i < nDays {
			stars[i].Points[point] = true
		}
	}
	days := make([]time.Time, len(studied))
	for i, d := range studied {
		days[i] = d.Time
		fill(d.Time, 0, true)
	}
	for _, d := range newDays {
		fill(d.Time, 1, true)
	}
	for _, g := range goals {
		fill(g.StudyDay.Time, 2, g.DeckFinished)
		fill(g.StudyDay.Time, 3, g.AllDecksFinished)
		fill(g.StudyDay.Time, 4, g.ExtraStudied)
	}
	return streakView{Streak: review.FoldStreak(days, today, user.WeekendsOff), Stars: stars}, nil
}

// appliedIDs is the review_log ids a batch newly wrote: retries and refused events earn nothing.
func appliedIDs(results []review.Result) []pgtype.UUID {
	var ids []pgtype.UUID
	for _, r := range results {
		if r.Status == review.StatusApplied {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// recordStudyGoals records the star points earned by a just-committed grade batch, given its applied
// events (#336). It runs after the grade transaction, never
// inside it, for two reasons: a failure here must not roll a grade back (CLAUDE.md §2.5), and of two
// concurrent batches the later one to commit has to see the other's grades or neither would find the
// deck finished. A failure is logged and dropped. The request's cancellation is ignored: leaving the
// page right after the last card aborts the request that finished the deck.
func recordStudyGoals(ctx context.Context, store db.DBTX, userID pgtype.UUID, now time.Time, eventIDs []pgtype.UUID) {
	if len(eventIDs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), studyGoalsTimeout)
	defer cancel()
	if err := checkStudyGoals(ctx, store, userID, now, eventIDs); err != nil {
		slog.Error("record study goals failed", "user_id", userID.String(), "error", err)
	}
}

// checkStudyGoals evaluates points 3-5 for the current study day and stores any newly earned.
// eventIDs are what triggered the check; see ListDecksGradedToday.
func checkStudyGoals(ctx context.Context, store db.DBTX, userID pgtype.UUID, now time.Time, eventIDs []pgtype.UUID) error {
	q := db.New(store)
	window, err := studyDayWindow(ctx, q, userID, now)
	if err != nil {
		return fmt.Errorf("study day window: %w", err)
	}
	today := pgtype.Date{Time: window.LocalDate, Valid: true}
	have, err := q.GetStudyDayGoals(ctx, db.GetStudyDayGoalsParams{UserID: userID, StudyDay: today})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("get study day goals: %w", err)
	}
	if have.DeckFinished && have.AllDecksFinished && have.ExtraStudied {
		return nil
	}
	graded, err := q.ListDecksGradedToday(ctx, db.ListDecksGradedTodayParams{
		UserID: userID, EventIds: eventIDs,
		StudyDayStart: pgtype.Timestamptz{Time: window.Start, Valid: true},
		StudyDayEnd:   pgtype.Timestamptz{Time: window.End, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("list decks graded today: %w", err)
	}

	earned := have
	deckDone := false
	for _, d := range graded {
		counts, err := deckQueueCounts(ctx, q, userID, d.DeckID, review.Settings(d.Preset, window.LocalDate), window, now)
		if err != nil {
			return fmt.Errorf("count deck queue: %w", err)
		}
		deckDone = deckDone || counts.Left == 0
		earned.ExtraStudied = earned.ExtraStudied || (d.UsedAllowance && counts.PastLimit)
	}
	earned.DeckFinished = earned.DeckFinished || deckDone
	// Every deck being finished implies the graded one is, so the all-decks count, the expensive
	// one, only runs once a graded deck has reached 0.
	if deckDone && !earned.AllDecksFinished {
		decks, err := q.ListStudyableDecksForUser(ctx, userID)
		if err != nil {
			return fmt.Errorf("list studyable decks: %w", err)
		}
		presets := make(map[pgtype.UUID][]byte, len(decks))
		for _, d := range decks {
			presets[d.ID] = d.Preset
		}
		_, totalLeft, err := userQueueCounts(ctx, q, userID, presets, window, now)
		if err != nil {
			return fmt.Errorf("count user queue: %w", err)
		}
		earned.AllDecksFinished = totalLeft == 0
	}
	if earned == have {
		return nil
	}
	if err := q.UpsertStudyDayGoals(ctx, db.UpsertStudyDayGoalsParams{
		UserID: userID, StudyDay: today,
		DeckFinished: earned.DeckFinished, AllDecksFinished: earned.AllDecksFinished, ExtraStudied: earned.ExtraStudied,
	}); err != nil {
		return fmt.Errorf("upsert study day goals: %w", err)
	}
	return nil
}
