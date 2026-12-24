package http

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/auth"
	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/fsrs"
	"github.com/Jolls/deckshare/internal/review"
)

// statsRow is one line of the learner stats page (#261): the overall summary or one deck. The
// *Display fields follow studentProgressRow's convention -- noDataDisplay, never 0%, when there is
// nothing to average.
type statsRow struct {
	Name            string
	DeckID          pgtype.UUID
	RecallDisplay   string
	PassRateDisplay string
	Reviews         int64
	Due             int64
}

// statsDay is one study day of the two history charts. Days with no reviews are kept (Reviews 0)
// so the reviews chart plots them as empty bars; the pass-rate chart skips them.
type statsDay struct {
	Date    time.Time
	Reviews int64
	Passes  int64
}

// statsCardsRow is one line of the Cards table (#228): the overall summary or one deck. Each card
// is in exactly one count.
type statsCardsRow struct {
	Name                                         string
	DeckID                                       pgtype.UUID
	New, Learning, Review, Relearning, Suspended int64
}

// forecastDay is one study day of the Upcoming reviews chart (#228).
type forecastDay struct {
	Date time.Time
	Due  int64
}

func registerStatsRoutes(mux *http.ServeMux, store db.Beginner, pages map[string]*template.Template, now func() time.Time) {
	mux.Handle("GET /stats", auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFromContext(r.Context())
		ctx := r.Context()
		q := db.New(store)
		n := now()

		decks, err := q.ListStudyableDecksForUser(ctx, user.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		window, err := studyDayWindow(ctx, q, user.ID, n)
		if err != nil {
			serverError(w, r, err)
			return
		}

		// Due is CountQueueForUser's DueCount, built exactly as GET /decks builds it, so the two
		// pages can never disagree about the same card.
		deckIDs := make([]pgtype.UUID, len(decks))
		lookAheadMinutes := make([]int32, len(decks))
		classDays := make([]int32, len(decks))
		for i, d := range decks {
			deckIDs[i] = d.ID
			lookAheadMinutes[i] = review.DueLookAheadMinutes(d.Preset)
			classDays[i] = review.ReleaseGateDay(d.Preset, window.LocalDate)
		}
		queueRows, err := q.CountQueueForUser(ctx, db.CountQueueForUserParams{
			UserID:           user.ID,
			StudyDayStart:    pgtype.Timestamptz{Time: window.Start, Valid: true},
			Now:              pgtype.Timestamptz{Time: n, Valid: true},
			DeckIds:          deckIDs,
			LookAheadMinutes: lookAheadMinutes,
			CurrentClassDays: classDays,
		})
		if err != nil {
			serverError(w, r, err)
			return
		}
		due := make(map[pgtype.UUID]int64, len(queueRows))
		for _, row := range queueRows {
			due[row.DeckID] = row.DueCount
		}

		// Recall now: mean retrievability over seen cards, the same fold as foldStudentProgress.
		// One overall accumulator, so a big deck weighs more than a small one.
		cardStates, err := q.ListStatsCardStateForUser(ctx, user.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		paramsByDeck := make(map[pgtype.UUID]fsrs.Params, len(decks))
		recallByDeck := make(map[pgtype.UUID]*recallAccumulator, len(decks))
		var overallRecall recallAccumulator
		for _, cs := range cardStates {
			params, ok := paramsByDeck[cs.DeckID]
			if !ok {
				params, err = review.EffectiveParams(ctx, q, user.ID, cs.DeckID)
				if err != nil {
					serverError(w, r, err)
					return
				}
				paramsByDeck[cs.DeckID] = params
			}
			rt, err := fsrs.Retrievability(params, fsrs.CardState{
				Stability: cs.Stability, Difficulty: cs.Difficulty,
				State: fsrs.State(cs.State), LastReview: cs.LastReview.Time,
			}, n)
			if err != nil {
				serverError(w, r, err)
				return
			}
			acc := recallByDeck[cs.DeckID]
			if acc == nil {
				acc = &recallAccumulator{}
				recallByDeck[cs.DeckID] = acc
			}
			acc.sum += rt
			acc.n++
			overallRecall.sum += rt
			overallRecall.n++
		}

		counts, err := q.ListStatsReviewCountsForUser(ctx, db.ListStatsReviewCountsForUserParams{
			UserID: user.ID, Now: pgtype.Timestamptz{Time: n, Valid: true}, WindowDays: progressWindowDays,
		})
		if err != nil {
			serverError(w, r, err)
			return
		}
		countsByDeck := make(map[pgtype.UUID]db.ListStatsReviewCountsForUserRow, len(counts))
		var overallReviews, overallPasses, overallDue int64
		for _, c := range counts {
			countsByDeck[c.DeckID] = c
			overallReviews += c.ReviewCount
			overallPasses += c.PassCount
		}

		rows := make([]statsRow, len(decks))
		for i, d := range decks {
			c := countsByDeck[d.ID]
			rows[i] = statsRow{
				Name: d.Name, DeckID: d.ID,
				RecallDisplay:   recallDisplay(recallByDeck[d.ID]),
				PassRateDisplay: passRateDisplay(c.PassCount, c.ReviewCount),
				Reviews:         c.ReviewCount, Due: due[d.ID],
			}
			overallDue += due[d.ID]
		}

		cardCounts, err := q.ListStatsCardCountsForUser(ctx, user.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		cardsByDeck := make(map[pgtype.UUID]db.ListStatsCardCountsForUserRow, len(cardCounts))
		var cardsOverall statsCardsRow
		for _, c := range cardCounts {
			cardsByDeck[c.DeckID] = c
			cardsOverall.New += c.NewCount
			cardsOverall.Learning += c.LearningCount
			cardsOverall.Review += c.ReviewCount
			cardsOverall.Relearning += c.RelearningCount
			cardsOverall.Suspended += c.SuspendedCount
		}
		cardRows := make([]statsCardsRow, len(decks))
		for i, d := range decks {
			c := cardsByDeck[d.ID]
			cardRows[i] = statsCardsRow{
				Name: d.Name, DeckID: d.ID,
				New: c.NewCount, Learning: c.LearningCount, Review: c.ReviewCount,
				Relearning: c.RelearningCount, Suspended: c.SuspendedCount,
			}
		}

		overdue, upcoming, err := statsForecast(ctx, q, user.ID, window)
		if err != nil {
			serverError(w, r, err)
			return
		}
		days, err := statsDays(ctx, q, user.ID, window.LocalDate)
		if err != nil {
			serverError(w, r, err)
			return
		}

		streak, err := loadStreak(ctx, q, user, window.LocalDate, progressWindowDays)
		if err != nil {
			serverError(w, r, err)
			return
		}

		render(w, pages["stats"], http.StatusOK, map[string]any{
			"User": user, "AsOf": n, "Streak": streak,
			"Overall": statsRow{
				RecallDisplay:   recallDisplay(&overallRecall),
				PassRateDisplay: passRateDisplay(overallPasses, overallReviews),
				Reviews:         overallReviews, Due: overallDue,
			},
			"Decks":         rows,
			"CardsOverall":  cardsOverall,
			"Cards":         cardRows,
			"ForecastChart": forecastChartSVG(overdue, upcoming),
			"ReviewsChart":  reviewsChartSVG(days),
			"PassRateChart": passRateChartSVG(days),
		})
	})))
}

func recallDisplay(acc *recallAccumulator) string {
	if acc == nil || acc.n == 0 {
		return noDataDisplay
	}
	return formatPercent(acc.sum / float64(acc.n))
}

func passRateDisplay(passes, reviews int64) string {
	if reviews == 0 {
		return noDataDisplay
	}
	return formatPercent(float64(passes) / float64(reviews))
}

// statsDays returns exactly progressWindowDays study days ending at today (today's local study
// date), oldest first, zero-filled where the user did not review.
func statsDays(ctx context.Context, q *db.Queries, userID pgtype.UUID, today time.Time) ([]statsDay, error) {
	first := today.AddDate(0, 0, -(progressWindowDays - 1))
	rows, err := q.ListStatsDailyReviewsForUser(ctx, db.ListStatsDailyReviewsForUserParams{
		UserID: userID, FirstDay: pgtype.Date{Time: first, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	byDay := make(map[string]db.ListStatsDailyReviewsForUserRow, len(rows))
	for _, row := range rows {
		byDay[row.Day.Time.Format("2006-01-02")] = row
	}
	days := make([]statsDay, progressWindowDays)
	for i := range days {
		d := first.AddDate(0, 0, i)
		row := byDay[d.Format("2006-01-02")]
		days[i] = statsDay{Date: d, Reviews: row.ReviewCount, Passes: row.PassCount}
	}
	return days, nil
}

// statsForecast returns how many cards were due before today, and exactly progressWindowDays study
// days starting at today, zero-filled where nothing is due.
func statsForecast(ctx context.Context, q *db.Queries, userID pgtype.UUID, window review.StudyDay) (int64, []forecastDay, error) {
	rows, err := q.ListStatsDueForecastForUser(ctx, db.ListStatsDueForecastForUserParams{
		UserID:        userID,
		LocalDate:     pgtype.Date{Time: window.LocalDate, Valid: true},
		StudyDayStart: pgtype.Timestamptz{Time: window.Start, Valid: true},
		WindowDays:    progressWindowDays,
	})
	if err != nil {
		return 0, nil, err
	}
	days := make([]forecastDay, progressWindowDays)
	for i := range days {
		days[i].Date = window.LocalDate.AddDate(0, 0, i)
	}
	var overdue int64
	for _, row := range rows {
		if row.DayOffset < 0 {
			overdue = row.DueCount
			continue
		}
		days[row.DayOffset].Due = row.DueCount
	}
	return overdue, days, nil
}

// Chart geometry, shared by the two history charts so their day columns line up.
const (
	chartW      = 600
	chartH      = 160
	chartTop    = 20
	chartBottom = 140 // baseline y
	chartSlot   = chartW / progressWindowDays
)

// reviewsChartSVG draws reviews per day as bars, one per day including empty ones. Only numbers
// and dates are interpolated, so the result is safe as template.HTML.
func reviewsChartSVG(days []statsDay) template.HTML {
	var peak int64
	for _, d := range days {
		peak = max(peak, d.Reviews)
	}
	var b strings.Builder
	chartOpen(&b, "Reviews per day, last 30 days")
	fmt.Fprintf(&b, `<text x="0" y="12" font-size="11" fill="currentColor">%d</text>`, peak)
	for i, d := range days {
		h := 0
		if peak > 0 {
			h = int(float64(chartBottom-chartTop) * float64(d.Reviews) / float64(peak))
		}
		fmt.Fprintf(&b, `<rect class="bar" x="%d" y="%d" width="%d" height="%d" fill="currentColor"><title>%s: %d reviews</title></rect>`,
			i*chartSlot+2, chartBottom-h, chartSlot-4, h, d.Date.Format("2006-01-02"), d.Reviews)
	}
	chartClose(&b, days)
	return template.HTML(b.String()) //nolint:gosec // G203: built only from integers and formatted dates, nothing user-controlled
}

// passRateChartSVG draws pass rate per day as points joined by lines. A day with no reviews has
// no point and breaks the line -- there is no rate to plot, which is not the same as 0%.
func passRateChartSVG(days []statsDay) template.HTML {
	var b strings.Builder
	chartOpen(&b, "Pass rate per day, last 30 days")
	b.WriteString(`<text x="0" y="12" font-size="11" fill="currentColor">100%</text>`)
	var run []string
	flush := func() {
		if len(run) > 1 {
			fmt.Fprintf(&b, `<polyline class="line" fill="none" stroke="currentColor" stroke-width="2" points="%s"/>`, strings.Join(run, " "))
		}
		run = run[:0]
	}
	var points strings.Builder
	for i, d := range days {
		if d.Reviews == 0 {
			flush()
			continue
		}
		rate := float64(d.Passes) / float64(d.Reviews)
		x := i*chartSlot + chartSlot/2
		y := chartBottom - int(float64(chartBottom-chartTop)*rate)
		run = append(run, fmt.Sprintf("%d,%d", x, y))
		fmt.Fprintf(&points, `<circle class="pt" cx="%d" cy="%d" r="3" fill="currentColor"><title>%s: %s (%d reviews)</title></circle>`,
			x, y, d.Date.Format("2006-01-02"), formatPercent(rate), d.Reviews)
	}
	flush()
	b.WriteString(points.String())
	chartClose(&b, days)
	return template.HTML(b.String()) //nolint:gosec // G203: built only from integers and formatted dates, nothing user-controlled
}

// forecastChartSVG draws cards due per day as bars, after one fainter bar for everything overdue.
// The Overdue bar is set apart by a gap, which also makes room for its label.
func forecastChartSVG(overdue int64, days []forecastDay) template.HTML {
	const firstDay = 3 // slot of today's bar; slot 0 is Overdue
	slot := chartW / (firstDay + len(days))
	peak := overdue
	for _, d := range days {
		peak = max(peak, d.Due)
	}
	var b strings.Builder
	bar := func(i int, class, opacity, label string, due int64) {
		h := 0
		if peak > 0 {
			h = int(float64(chartBottom-chartTop) * float64(due) / float64(peak))
		}
		if due > 0 {
			h = max(h, 2) // a big backlog must not make a day with cards due look empty
		}
		fmt.Fprintf(&b, `<rect class="%s" x="%d" y="%d" width="%d" height="%d" fill="currentColor" fill-opacity="%s"><title>%s: %d due</title></rect>`,
			class, i*slot+2, chartBottom-h, slot-4, h, opacity, label, due)
	}
	chartOpen(&b, fmt.Sprintf("Cards due per day, next %d days", len(days)))
	fmt.Fprintf(&b, `<text x="0" y="12" font-size="11" fill="currentColor">%d</text>`, peak)
	bar(0, "bar overdue", "0.5", "Overdue", overdue)
	for i, d := range days {
		bar(firstDay+i, "bar", "1", d.Date.Format("2006-01-02"), d.Due)
	}
	fmt.Fprintf(&b, `<text x="0" y="%d" font-size="11" fill="currentColor">Overdue</text>`, chartH-4)
	chartDates(&b, firstDay*slot, days[0].Date, days[len(days)-1].Date)
	return template.HTML(b.String()) //nolint:gosec // G203: built only from integers and formatted dates, nothing user-controlled
}

func chartOpen(b *strings.Builder, label string) {
	fmt.Fprintf(b, `<svg class="chart" viewBox="0 0 %d %d" role="img" aria-label="%s" xmlns="http://www.w3.org/2000/svg">`, chartW, chartH, label)
	fmt.Fprintf(b, `<line x1="0" y1="%d" x2="%d" y2="%d" stroke="currentColor" stroke-opacity="0.4"/>`, chartBottom, chartW, chartBottom)
}

func chartClose(b *strings.Builder, days []statsDay) {
	chartDates(b, 0, days[0].Date, days[len(days)-1].Date)
}

// chartDates labels the first day (from x) and the last, and ends the SVG.
func chartDates(b *strings.Builder, x int, first, last time.Time) {
	fmt.Fprintf(b, `<text x="%d" y="%d" font-size="11" fill="currentColor">%s</text>`, x, chartH-4, first.Format("2006-01-02"))
	fmt.Fprintf(b, `<text x="%d" y="%d" font-size="11" fill="currentColor" text-anchor="end">%s</text>`, chartW, chartH-4, last.Format("2006-01-02"))
	b.WriteString(`</svg>`)
}
