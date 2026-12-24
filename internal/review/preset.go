package review

import (
	"encoding/json"
	"time"
)

// The per-deck daily new-card limit (#101) and review-card limit (#115), stored under
// decks.preset as Anki's own dconf shape: {"new":{"perDay":20},"rev":{"perDay":200}}. Parsed here
// rather than in SQL so a malformed preset degrades to the default instead of failing every study
// fetch (Postgres has no safe cast).
const (
	DefaultNewPerDay int32 = 20   // Anki's classic default
	MaxNewPerDay     int32 = 9999 // Anki's own upper bound

	DefaultRevPerDay int32 = 200  // Anki's classic default
	MaxRevPerDay     int32 = 9999 // Anki's own upper bound

	// DefaultDueLookAheadMinutes 0 matches the due<=now tightening (#154, split off #155): a card
	// is only ever offered at or after its own due instant, never early. MaxDueLookAheadMinutes
	// caps it at 24h -- the same span the old study_day_end-based window implicitly allowed before
	// #155 removed it -- so this setting can restore that old behaviour at most, not exceed it.
	DefaultDueLookAheadMinutes int32 = 0
	MaxDueLookAheadMinutes     int32 = 1440
)

// deckPreset is the whole of decks.preset (#101, #115, #116, #118, #154, #242): per-deck daily
// caps plus review order, review prioritization, the due-date look-ahead window, and the class
// calendar. One struct so every reader (NewPerDay, RevPerDay, ParseRevOrder, ParsePriority,
// DueLookAheadMinutes, ParseCalendar) and Settings share one JSON-unmarshal/degrade-on-error path. Priority is
// top-level, not nested under New, since it governs the whole day's new/due split (#118) rather
// than describing new-card mixing the way its predecessor (new.mix) did. new.Mix itself stays here, read-only, purely so ParsePriority can
// translate an existing deck's pre-#118 choice instead of silently discarding it -- see
// ParsePriority's doc comment.
type deckPreset struct {
	New *struct {
		PerDay *int32  `json:"perDay"`
		Mix    *string `json:"mix"` // legacy; superseded by top-level Priority, #118
	} `json:"new"`
	Rev *struct {
		PerDay *int32  `json:"perDay"`
		Order  *string `json:"order"`
	} `json:"rev"`
	Priority *string `json:"priority"`
	Due      *struct {
		LookAheadMinutes *int32 `json:"lookAheadMinutes"`
	} `json:"due"`
	Calendar *calendarWire `json:"calendar"` // the deck's class calendar (#242), see calendar.go
}

// DeckSettings is every per-deck study setting BuildBatch needs, parsed from decks.preset once
// (#248) instead of once per field. extraRounds is deliberately not here: it is per-request, not a
// deck setting (#172).
type DeckSettings struct {
	NewPerDay, RevPerDay int32
	Order                RevOrder
	Priority             Priority
	LookAheadMinutes     int32
	ClassDay             int32 // the release gate value for localDate: ReleaseGateOff when the deck has no calendar (#242)
}

// Settings reads decks.preset once. Each field degrades to its default exactly as its individual
// reader (NewPerDay, RevPerDay, ParseRevOrder, ParsePriority, DueLookAheadMinutes, ReleaseGateDay)
// does -- they share these method bodies. localDate is the caller's study day, which the class day
// is resolved against.
func Settings(preset []byte, localDate time.Time) DeckSettings {
	p, _ := parseDeckPreset(preset)
	return DeckSettings{
		NewPerDay:        p.newPerDay(),
		RevPerDay:        p.revPerDay(),
		Order:            p.revOrder(),
		Priority:         p.priority(),
		LookAheadMinutes: p.dueLookAheadMinutes(),
		ClassDay:         p.calendar().GateDay(localDate),
	}
}

// parseDeckPreset unmarshals preset, ok=false on malformed JSON (all fields degrade to their
// defaults in that case, same as a nil/empty preset).
func parseDeckPreset(preset []byte) (deckPreset, bool) {
	var p deckPreset
	if err := json.Unmarshal(preset, &p); err != nil {
		return deckPreset{}, false
	}
	return p, true
}

// NewPerDay reads decks.preset. Absent, malformed, or out of range -> DefaultNewPerDay; a value
// inside 0..MaxNewPerDay is returned as written, 0 included (no new cards from this deck).
func NewPerDay(preset []byte) int32 {
	p, _ := parseDeckPreset(preset)
	return p.newPerDay()
}

func (p deckPreset) newPerDay() int32 {
	if p.New == nil || p.New.PerDay == nil {
		return DefaultNewPerDay
	}
	v := *p.New.PerDay
	if v < 0 || v > MaxNewPerDay {
		return DefaultNewPerDay
	}
	return v
}

// NewRemaining is the deck's new-card allowance left in the current study day, never negative.
func NewRemaining(perDay int32, introducedToday int64) int32 {
	remaining := perDay - int32(introducedToday)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// RevPerDay reads decks.preset. Absent, malformed, or out of range -> DefaultRevPerDay; a value
// inside 0..MaxRevPerDay is returned as written, 0 included (no cards from this deck at all).
// Originally an independent due-only cap (#115); redefined by #118 as the deck's combined
// new+due daily total -- new.perDay still separately ceilings how many of that total can be new,
// via PriorityAllocate.
func RevPerDay(preset []byte) int32 {
	p, _ := parseDeckPreset(preset)
	return p.revPerDay()
}

func (p deckPreset) revPerDay() int32 {
	if p.Rev == nil || p.Rev.PerDay == nil {
		return DefaultRevPerDay
	}
	v := *p.Rev.PerDay
	if v < 0 || v > MaxRevPerDay {
		return DefaultRevPerDay
	}
	return v
}

// RevRemaining is the deck's combined new+due allowance left in the current study day (#118),
// never negative. studiedToday is introducedToday+reviewedToday summed by the caller -- both
// new and due consumption count against this one shared budget.
func RevRemaining(perDay int32, studiedToday int64) int32 {
	remaining := perDay - int32(studiedToday)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// PriorityAllocate splits totalRemaining (RevRemaining's return value) between new and due cards
// for the two modes that fill one side first (#118); FetchAllowances shares mixed out itself. newCeiling is NewRemaining's return
// value -- new cards are never allowed past it regardless of priority. newAvailable/dueAvailable
// are the actual eligible counts (e.g. CountQueueForDeck), so a scarce side never over-reports its
// allowance.
//
// The priority side is filled first up to totalRemaining (bounded by its own ceiling/availability),
// and the other side backfills whatever's left of it -- so the two allowances never sum past
// totalRemaining.
func PriorityAllocate(priority Priority, newCeiling, totalRemaining int32, newAvailable, dueAvailable int64) (newAllowance, dueAllowance int32) {
	ceiling, total := int64(newCeiling), int64(totalRemaining)
	if priority == PriorityNew {
		newAllowance = int32(min(ceiling, newAvailable, total))
		dueAllowance = int32(min(total-int64(newAllowance), dueAvailable))
	} else {
		dueAllowance = int32(min(total, dueAvailable))
		newAllowance = int32(min(ceiling, total-int64(dueAllowance), newAvailable))
	}
	return newAllowance, dueAllowance
}

// DueLookAheadMinutes reads decks.preset (#154). Absent, malformed, or out of range ->
// DefaultDueLookAheadMinutes (0, i.e. due<=now only); a value inside 0..MaxDueLookAheadMinutes is
// returned as written, 0 included.
func DueLookAheadMinutes(preset []byte) int32 {
	p, _ := parseDeckPreset(preset)
	return p.dueLookAheadMinutes()
}

func (p deckPreset) dueLookAheadMinutes() int32 {
	if p.Due == nil || p.Due.LookAheadMinutes == nil {
		return DefaultDueLookAheadMinutes
	}
	v := *p.Due.LookAheadMinutes
	if v < 0 || v > MaxDueLookAheadMinutes {
		return DefaultDueLookAheadMinutes
	}
	return v
}

// PastDailyLimit reports whether today's answers have gone past the deck's own daily limits: more
// introductions than new.perDay, or more new and review-state cards together than rev.perDay
// (#336). Same two counts as NewRemaining and RevRemaining, so learning/relearning answers never
// contribute.
func PastDailyLimit(s DeckSettings, introducedToday, reviewedToday int64) bool {
	return introducedToday > int64(s.NewPerDay) || introducedToday+reviewedToday > int64(s.RevPerDay)
}

// DayShares is how a whole study day's combined total is split between the two sides under mixed
// priority. It is settled by a session's first fetch and carried in the cursor.
type DayShares struct {
	New, Due int32
}

// mixedShares splits rev.perDay for mixed priority, which has no side to fill first: each side is
// capped at the total, then the total is split in proportion to the two. Today's answers are counted
// back in, so that grading a card doesn't move the split.
func mixedShares(s DeckSettings, introducedToday, reviewedToday, newAvailable, dueAvailable int64) DayShares {
	newToday := min(int64(s.NewPerDay), int64(s.RevPerDay), newAvailable+introducedToday)
	dueToday := min(int64(s.RevPerDay), dueAvailable+reviewedToday)
	both := newToday + dueToday
	if both == 0 {
		return DayShares{}
	}
	total := min(int64(s.RevPerDay), both)
	due := (total*dueToday + both - 1) / both // rounded up: an odd card goes to the due side
	return DayShares{New: int32(total - due), Due: int32(due)}
}

// FetchAllowances is how many never-seen and how many review-state cards BuildBatch may still offer
// today. Added to the learning cards, which are never capped, it is also "Left today". The two never sum past what is left of rev.perDay (#118), and grading a card the last
// fetch offered lowers its own side by one and leaves the other alone. BuildBatch applies them as
// position cutoffs, so every fetch of a session draws on the same set of cards, whether or not the
// grades for the ones already sent have arrived (#337).
//
// planned is the split an earlier fetch of this session returned, or the zero value for a fresh
// one. Only mixed priority uses it: cards falling due mid-session would otherwise shift the split
// after one side's cards had already gone out. It comes back from the client, so it only ever
// divides the allowance and never raises it.
func FetchAllowances(s DeckSettings, planned DayShares, introducedToday, reviewedToday, newAvailable, dueAvailable int64) (newAllowance, dueAllowance int32, shares DayShares) {
	newRemaining := NewRemaining(s.NewPerDay, introducedToday)
	totalRemaining := RevRemaining(s.RevPerDay, introducedToday+reviewedToday)
	if s.Priority != PriorityMixed {
		newAllowance, dueAllowance = PriorityAllocate(s.Priority, newRemaining, totalRemaining, newAvailable, dueAvailable)
		return newAllowance, dueAllowance, DayShares{}
	}

	shares = planned
	if shares == (DayShares{}) {
		shares = mixedShares(s, introducedToday, reviewedToday, newAvailable, dueAvailable)
	}
	// One side can be past its share (the priority was changed mid-day), hence the min with what is
	// left overall.
	newAllowance = min(int32(max(int64(shares.New)-introducedToday, 0)), newRemaining, totalRemaining)
	dueAllowance = min(int32(max(int64(shares.Due)-reviewedToday, 0)), totalRemaining-newAllowance)
	return newAllowance, dueAllowance, shares
}
