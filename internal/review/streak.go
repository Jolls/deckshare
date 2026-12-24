package review

import "time"

// The streak rules (#336): every streakSaveEvery-th studied day of a streak earns a save, and at
// most maxStreakSaves are held -- one earned while already holding that many is lost.
const (
	streakSaveEvery = 7
	maxStreakSaves  = 2
)

// Streak is a user's daily streak as of one study day. Current and Longest count studied days
// only: a missed day bridged by a save, or by "Weekends off", keeps the streak without adding to it.
type Streak struct {
	Current int
	Longest int
	Saves   int
	Pending bool // nothing answered yet today; today is neither a studied nor a missed day
}

// FoldStreak walks a user's study days oldest to newest. days holds distinct local study dates in
// ascending order and today is the current one, all midnight UTC as pgtype.Date scans them. A day
// after today (an imported review with a wrong clock) is ignored.
func FoldStreak(days []time.Time, today time.Time, weekendsOff bool) Streak {
	s := Streak{Pending: true}
	next := today // the first day not yet accounted for
	for i, day := range days {
		if day.After(today) {
			break
		}
		if i > 0 {
			s.miss(next, day, weekendsOff)
		}
		s.Current++
		s.Longest = max(s.Longest, s.Current)
		if s.Current%streakSaveEvery == 0 {
			s.Saves = min(s.Saves+1, maxStreakSaves)
		}
		s.Pending = !day.Equal(today)
		next = day.AddDate(0, 0, 1)
	}
	s.miss(next, today, weekendsOff)
	return s
}

// miss spends one save per missed day in [from, to), and ends the streak at the first one with no
// save left.
func (s *Streak) miss(from, to time.Time, weekendsOff bool) {
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		if weekendsOff && (d.Weekday() == time.Saturday || d.Weekday() == time.Sunday) {
			continue
		}
		if s.Saves == 0 {
			s.Current = 0
			return
		}
		s.Saves--
	}
}
