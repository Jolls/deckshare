package http

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Jolls/deckshare/internal/db"
	"github.com/Jolls/deckshare/internal/review"
)

// goals lists the user's study_day_goals rows as "date deck all extra", so an assertion covers
// both the points and which days have a row at all.
func (e *statsEnv) goals(uid string) string {
	e.t.Helper()
	rows, err := e.tx.Query(e.ctx, `SELECT study_day, deck_finished, all_decks_finished, extra_studied
		FROM study_day_goals WHERE user_id = $1 ORDER BY study_day`, uid)
	if err != nil {
		e.t.Fatalf("list study_day_goals: %v", err)
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (string, error) {
		var day time.Time
		var deck, all, extra bool
		err := r.Scan(&day, &deck, &all, &extra)
		return fmt.Sprintf("%s %t %t %t", day.Format("01-02"), deck, all, extra), err
	})
	if err != nil {
		e.t.Fatalf("scan study_day_goals: %v", err)
	}
	return strings.Join(got, "; ")
}

func (e *statsEnv) wantGoals(uid, when, want string) {
	e.t.Helper()
	if got := e.goals(uid); got != want {
		e.t.Errorf("%s: goals = %q, want %q", when, got, want)
	}
}

func (e *statsEnv) setPreset(deckID, preset string) {
	e.t.Helper()
	if _, err := e.tx.Exec(e.ctx, `UPDATE decks SET preset = $1 WHERE id = $2`, preset, deckID); err != nil {
		e.t.Fatalf("set preset: %v", err)
	}
}

func (e *statsEnv) decksPage(c *http.Cookie) string {
	e.t.Helper()
	w := doRequest(e.handler, "GET", "/decks", "", c, "")
	if w.Code != http.StatusOK {
		e.t.Fatalf("GET /decks status = %d: %s", w.Code, w.Body.String())
	}
	return html.UnescapeString(w.Body.String())
}

func wantContains(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
}

func TestStudyGoals_OneDeckThenAllDecks(t *testing.T) {
	e := newStatsEnv(t)
	deckA, cardsA := e.deck("GoalDeckA", 2)
	deckB, cardsB := e.deck("GoalDeckB", 1)
	cookie, uid := e.user()
	e.grant(deckA, uid, true)
	e.grant(deckB, uid, true)

	// Rated Again throughout: no point may depend on the rating.
	gradeCard(t, e.handler, cookie, cardsA[0], 1, e.now)
	e.wantGoals(uid, "one of two cards", "")
	gradeCard(t, e.handler, cookie, cardsA[1], 1, e.now)
	e.wantGoals(uid, "first deck finished", "06-15 true false false")
	gradeCard(t, e.handler, cookie, cardsB[0], 1, e.now)
	e.wantGoals(uid, "both decks finished", "06-15 true true false")
}

func TestStudyGoals_EarnedPointsStay(t *testing.T) {
	e := newStatsEnv(t)
	first, firstCards := e.deck("StayDeckA", 1)
	cookie, uid := e.user()
	e.grant(first, uid, true)
	gradeCard(t, e.handler, cookie, firstCards[0], 3, e.now)
	e.wantGoals(uid, "only deck finished", "06-15 true true false")

	second, secondCards := e.deck("StayDeckB", 2)
	e.grant(second, uid, true)
	gradeCard(t, e.handler, cookie, secondCards[0], 3, e.now)
	e.wantGoals(uid, "new deck part-way through", "06-15 true true false")
}

// §9: the goal checks go through deck_access, so a view-only deck neither earns nor blocks.
func TestStudyGoals_ViewOnlyDeckDoesNotCount(t *testing.T) {
	e := newStatsEnv(t)
	studied, studiedCards := e.deck("StudiedDeck", 1)
	viewOnly, viewOnlyCards := e.deck("ViewOnlyDeck", 1)
	cookie, uid := e.user()
	e.grant(studied, uid, true)
	e.grant(viewOnly, uid, false)

	gradeCard(t, e.handler, cookie, viewOnlyCards[0], 3, e.now)
	e.wantGoals(uid, "forbidden grade", "")
	gradeCard(t, e.handler, cookie, studiedCards[0], 3, e.now)
	e.wantGoals(uid, "only studyable deck finished", "06-15 true true false")
}

func TestStudyGoals_ExtraNeedsAnAnswerPastTheLimit(t *testing.T) {
	e := newStatsEnv(t)
	deckID, cards := e.deck("ExtraDeck", 5)
	cookie, uid := e.user()
	e.grant(deckID, uid, true)
	at := func(minutesAgo int) time.Time { return e.now.Add(-time.Duration(minutesAgo) * time.Minute) }

	e.setPreset(deckID, `{"new":{"perDay":2},"rev":{"perDay":5}}`)
	gradeCard(t, e.handler, cookie, cards[0], 1, at(50))
	gradeCard(t, e.handler, cookie, cards[1], 3, at(40))
	e.wantGoals(uid, "at the limit", "06-15 true true false")
	gradeCard(t, e.handler, cookie, cards[0], 1, at(30))
	e.wantGoals(uid, "requeued card at the limit", "06-15 true true false")

	// Past the limit only because it was lowered: a requeued card still used no allowance.
	e.setPreset(deckID, `{"new":{"perDay":1},"rev":{"perDay":5}}`)
	gradeCard(t, e.handler, cookie, cards[0], 1, at(20))
	e.wantGoals(uid, "requeued card past a lowered limit", "06-15 true true false")

	e.setPreset(deckID, `{"new":{"perDay":2},"rev":{"perDay":5}}`)
	gradeCard(t, e.handler, cookie, cards[2], 3, at(10))
	e.wantGoals(uid, "third new card", "06-15 true true true")
}

func TestStudyGoals_LateGradeEarnsNoStoredPoints(t *testing.T) {
	e := newStatsEnv(t)
	deckID, cards := e.deck("LateDeck", 1)
	cookie, uid := e.user()
	e.grant(deckID, uid, true)

	// Easy, so the card is not due again today and the deck really is at 0 left.
	gradeCard(t, e.handler, cookie, cards[0], 4, e.now.Add(-24*time.Hour))
	e.wantGoals(uid, "yesterday's grade arriving today", "")
	wantContains(t, e.stats(cookie), "2026-06-14: 2 of 5 points (any card, new card)", "2026-06-15: 0 of 5 points")
}

func TestStudyGoals_RetryAndRefusedBatchesCreditNothing(t *testing.T) {
	e := newStatsEnv(t)
	deckID, cards := e.deck("RetryDeck", 1)
	cookie, uid := e.user()
	e.grant(deckID, uid, true)
	send := func(at time.Time, status string) func() {
		body := fmt.Sprintf(`{"events":[{"id":%q,"cardId":%q,"rating":3,"reviewedAt":%q}]}`,
			newTestEventID(), cards[0], at.Format(time.RFC3339Nano))
		post := func(want string) {
			t.Helper()
			w := doJSON(e.handler, "POST", "/api/reviews/batch", body, cookie, "http://example.com")
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
				t.Fatalf("batch = %d %s, want status %q", w.Code, w.Body.String(), want)
			}
		}
		post(status)
		return func() { t.Helper(); post("duplicate") }
	}

	send(e.now.AddDate(0, 0, -31), "rejected")
	e.wantGoals(uid, "rejected event", "")

	resend := send(e.now, "applied")
	e.wantGoals(uid, "finishing grade", "06-15 true true false")
	if _, err := e.tx.Exec(e.ctx, `DELETE FROM study_day_goals WHERE user_id = $1`, uid); err != nil {
		t.Fatalf("clear goals: %v", err)
	}
	resend()
	e.wantGoals(uid, "pure retry", "")
}

// brokenOutsideTx fails every single-row query made on the store itself. The grade runs on the
// transaction it opens, so only the goal check after it is affected.
type brokenOutsideTx struct{ db.Beginner }

type errRow struct{}

func (errRow) Scan(...any) error { return errors.New("query refused") }

func (brokenOutsideTx) QueryRow(context.Context, string, ...any) pgx.Row { return errRow{} }

// A goal-check failure must never cost a grade (§2.5).
func TestStudyGoals_FailureKeepsTheGrade(t *testing.T) {
	e := newStatsEnv(t)
	deckID, cards := e.deck("FailureDeck", 1)
	cookie, uid := e.user()
	e.grant(deckID, uid, true)
	pages, err := parseTemplates()
	if err != nil {
		t.Fatalf("parseTemplates: %v", err)
	}
	fragments, err := parseFragments()
	if err != nil {
		t.Fatalf("parseFragments: %v", err)
	}
	mux := http.NewServeMux()
	registerReviewRoutes(mux, brokenOutsideTx{e.tx}, pages, fragments, func() time.Time { return e.now })
	logs := captureLogs(t)

	gradeCard(t, e.a.Middleware(mux), cookie, cards[0], 3, e.now)
	if n := countRows(t, e.tx, `SELECT count(*) FROM review_log WHERE user_id = $1`, uid); n != 1 {
		t.Errorf("review_log rows = %d, want 1", n)
	}
	e.wantGoals(uid, "failed check", "")
	wantContains(t, logs.String(), "record study goals failed", "query refused")
}

func TestDecksPage_ShowsStreakAndTodaysStar(t *testing.T) {
	e := newStatsEnv(t)
	deckID, cards := e.deck("PageDeck", 2)
	cookie, uid := e.user()
	e.grant(deckID, uid, true)
	wantContains(t, e.decksPage(cookie), "No current streak", "Answer a card today to start one.")

	seedReviewLogRow(t, e.ctx, e.tx, uid, cards[1], 3, e.now.Add(-24*time.Hour))
	wantContains(t, e.decksPage(cookie), "1-day streak", "Answer a card today to keep it going.")

	gradeCard(t, e.handler, cookie, cards[0], 3, e.now)
	wantContains(t, e.decksPage(cookie), "2-day streak", "Studied today.", "2026-06-15: 2 of 5 points (any card, new card)")
}

func TestStatsPage_ShowsStreakAndHistory(t *testing.T) {
	e := newStatsEnv(t)
	deckID, cards := e.deck("HistoryDeck", 1)
	cookie, uid := e.user()
	e.grant(deckID, uid, true)
	for ago := 1; ago <= 9; ago++ {
		seedReviewLogRow(t, e.ctx, e.tx, uid, cards[0], 3, e.now.AddDate(0, 0, -ago))
	}
	if err := db.New(e.tx).UpsertStudyDayGoals(e.ctx, db.UpsertStudyDayGoalsParams{
		UserID: pgUUID(t, uid), StudyDay: pgtype.Date{Time: time.Date(2026, 6, 14, 0, 0, 0, 0, time.UTC), Valid: true},
		DeckFinished: true, ExtraStudied: true,
	}); err != nil {
		t.Fatalf("seed goals: %v", err)
	}

	body := e.stats(cookie)
	wantContains(t, body, "2026-06-14: 3 of 5 points (any card, one deck, extra)")
	if n := strings.Count(body, `<svg class="star"`); n != progressWindowDays {
		t.Errorf("stars = %d, want %d", n, progressWindowDays)
	}
	wantCells(t, statsCells(t, body, "streak-row"), "9", "9", "1")
}

// review_log has no card FK, and the streak reads it without deck_access, so neither losing a deck
// nor its deletion may erase a study day.
func TestStreak_SurvivesAccessLossAndDeckDelete(t *testing.T) {
	e := newStatsEnv(t)
	revoked, revokedCards := e.deck("RevokedDeck", 1)
	deleted, deletedCards := e.deck("DeletedDeck", 1)
	cookie, uid := e.user()
	e.grant(revoked, uid, true)
	e.grant(deleted, uid, true)
	gradeCard(t, e.handler, cookie, revokedCards[0], 3, e.now.Add(-24*time.Hour))
	gradeCard(t, e.handler, cookie, deletedCards[0], 3, e.now)

	if _, err := e.tx.Exec(e.ctx, `DELETE FROM deck_access WHERE deck_id = $1 AND user_id = $2`, revoked, uid); err != nil {
		t.Fatalf("revoke access: %v", err)
	}
	if w := doRequest(e.handler, "POST", "/decks/"+deleted+"/delete", "", e.owner, "http://example.com"); w.Code != http.StatusSeeOther {
		t.Fatalf("delete deck status = %d: %s", w.Code, w.Body.String())
	}
	wantCells(t, statsCells(t, e.stats(cookie), "streak-row"), "2", "2", "0")
}

func TestSettingsStreak(t *testing.T) {
	e := newStatsEnv(t)
	cookie, uid := e.user()
	_, other := e.user()
	weekendsOff := func(id string) (on bool) {
		t.Helper()
		if err := e.tx.QueryRow(e.ctx, `SELECT weekends_off FROM users WHERE id = $1`, id).Scan(&on); err != nil {
			t.Fatalf("read weekends_off: %v", err)
		}
		return on
	}
	post := func(path, body string, c *http.Cookie, origin string, want int) {
		t.Helper()
		if w := doRequest(e.handler, "POST", path, body, c, origin); w.Code != want {
			t.Errorf("POST %s %q status = %d, want %d", path, body, w.Code, want)
		}
	}
	const origin = "http://example.com"

	post("/settings/streak", "weekends_off=1", nil, origin, http.StatusSeeOther)
	post("/settings/streak", "weekends_off=1", cookie, "", http.StatusForbidden)
	if weekendsOff(uid) {
		t.Error("a refused request changed weekends_off")
	}
	post("/settings/streak", "weekends_off=1&id="+other+"&user_id="+other, cookie, origin, http.StatusOK)
	if !weekendsOff(uid) || weekendsOff(other) {
		t.Errorf("weekends_off caller = %t, other = %t; want only the caller's on", weekendsOff(uid), weekendsOff(other))
	}
	wantContains(t, doRequest(e.handler, "GET", "/settings", "", cookie, "").Body.String(), `name="weekends_off" value="1" checked`)
	post("/settings", "display_name=New Name&timezone=UTC&day_start_hour=4", cookie, origin, http.StatusOK)
	if !weekendsOff(uid) {
		t.Error("saving the profile turned weekends_off off")
	}
	post("/settings/streak", "", cookie, origin, http.StatusOK)
	if weekendsOff(uid) {
		t.Error("an unchecked box should turn weekends_off off")
	}
}

func TestStreak_WeekendsOffRecalculates(t *testing.T) {
	e := newStatsEnv(t)
	deckID, cards := e.deck("WeekendDeck", 1)
	cookie, uid := e.user()
	e.grant(deckID, uid, true)
	for _, ago := range []int{4, 3, 0} { // Thursday, Friday, and today, a Monday
		seedReviewLogRow(t, e.ctx, e.tx, uid, cards[0], 3, e.now.AddDate(0, 0, -ago))
	}
	row := func(want ...string) {
		t.Helper()
		wantCells(t, statsCells(t, e.stats(cookie), "streak-row"), want...)
	}
	row("1", "2", "0")
	doRequest(e.handler, "POST", "/settings/streak", "weekends_off=1", cookie, "http://example.com")
	row("3", "3", "0")
}

func TestStarSVG(t *testing.T) {
	svg := string(starDay{Date: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC), Points: [5]bool{0: true, 2: true}}.SVG())
	wantContains(t, svg, `role="img"`, `aria-label="2026-06-15: 2 of 5 points (any card, one deck)"`,
		"<title>any card: earned</title>", "<title>new card: not yet</title>", "<title>one deck: earned</title>",
		"<title>all decks: not yet</title>", "<title>extra: not yet</title>")
	if on, off := strings.Count(svg, `fill="currentColor"`), strings.Count(svg, `fill="none"`); on != 2 || off != 3 {
		t.Errorf("points on = %d, off = %d; want 2 and 3", on, off)
	}
	if strings.Contains(svg, "<script") || strings.Contains(svg, "style=") {
		t.Errorf("star must be CSP-safe markup: %s", svg)
	}
	for _, m := range regexp.MustCompile(`(?:fill|stroke)="([^"]*)"`).FindAllStringSubmatch(svg, -1) {
		if m[1] != "currentColor" && m[1] != "none" {
			t.Errorf("star has fixed colour %s", m[0])
		}
	}
}

// Template-only guard (no DB): a field-path typo only surfaces at Execute time.
func TestDecksTemplateRenders_Streak(t *testing.T) {
	pages, err := parseTemplates()
	if err != nil {
		t.Fatalf("parseTemplates: %v", err)
	}
	stars := []starDay{{Date: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)}}
	for want, streak := range map[string]review.Streak{
		"No current streak": {Pending: true},
		"3-day streak":      {Current: 3, Longest: 3},
	} {
		var buf bytes.Buffer
		if err := pages["decks"].ExecuteTemplate(&buf, "layout", map[string]any{
			"User": db.User{}, "Streak": streakView{Streak: streak, Stars: stars},
		}); err != nil {
			t.Fatalf("execute decks template: %v", err)
		}
		wantContains(t, buf.String(), want)
	}
}

// setAside takes a card out of today's queue through one of the routes that can: "bury" and
// "suspend" are the reviewer's, "suspend note" is the deck page's.
func (e *statsEnv) setAside(c *http.Cookie, deckID, cardID, how string) {
	e.t.Helper()
	path, body, want := "/decks/"+deckID+"/cards/state", "cardId="+cardID+"&"+how+"=1", http.StatusOK
	if how == "suspend note" {
		var noteID string
		if err := e.tx.QueryRow(e.ctx, `SELECT note_id FROM cards WHERE id = $1`, cardID).Scan(&noteID); err != nil {
			e.t.Fatalf("lookup note: %v", err)
		}
		path, body, want = "/decks/"+deckID+"/notes/"+noteID+"/suspend-cards", "", http.StatusSeeOther
	}
	if w := doRequest(e.handler, "POST", path, body, c, "http://example.com"); w.Code != want {
		e.t.Fatalf("%s status = %d: %s", how, w.Code, w.Body.String())
	}
}

// Setting the last card aside leaves the deck at 0 left, which finishes it like an answer would --
// but only once a card in it was answered today, and never earning "extra".
func TestStudyGoals_SettingTheLastCardAsideFinishesTheDeck(t *testing.T) {
	for _, how := range []string{"bury", "suspend", "suspend note"} {
		t.Run(how, func(t *testing.T) {
			e := newStatsEnv(t)
			deckID, cards := e.deck("AsideDeck", 3)
			untouched, untouchedCards := e.deck("UntouchedDeck", 1)
			cookie, uid := e.user()
			e.grant(deckID, uid, true)
			e.grant(untouched, uid, true)

			e.setAside(cookie, untouched, untouchedCards[0], how)
			e.wantGoals(uid, "deck with no answers today", "")
			gradeCard(t, e.handler, cookie, cards[0], 3, e.now)
			e.setAside(cookie, deckID, cards[1], how)
			e.wantGoals(uid, "one card still left", "")
			e.setPreset(deckID, `{"new":{"perDay":0}}`) // today's answer is now past the limit
			e.setAside(cookie, deckID, cards[2], how)
			e.wantGoals(uid, "last card set aside", "06-15 true true false")
		})
	}
}

func TestSettingsPage_WarnsThatTimezoneChangesTheStreak(t *testing.T) {
	e := newStatsEnv(t)
	cookie, _ := e.user()
	wantContains(t, doRequest(e.handler, "GET", "/settings", "", cookie, "").Body.String(), "can change your streak")
}
