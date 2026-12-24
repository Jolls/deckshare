package review

import (
	"testing"
	"time"
)

// june returns June 2026 dates; 1 June is a Monday, so 6-7 and 13-14 are weekends.
func june(days ...int) []time.Time {
	out := make([]time.Time, len(days))
	for i, d := range days {
		out[i] = time.Date(2026, 6, d, 0, 0, 0, 0, time.UTC)
	}
	return out
}

// juneSpan is every June date from first to last, plus any extra days after it.
func juneSpan(first, last int, extra ...int) []time.Time {
	var days []int
	for d := first; d <= last; d++ {
		days = append(days, d)
	}
	return june(append(days, extra...)...)
}

func TestFoldStreak(t *testing.T) {
	tests := []struct {
		name        string
		days        []time.Time
		today       int
		weekendsOff bool
		want        Streak
	}{
		{"no history", nil, 1, false, Streak{Pending: true}},
		{"first day", june(1), 1, false, Streak{Current: 1, Longest: 1}},
		{"today pending", juneSpan(1, 3), 4, false, Streak{Current: 3, Longest: 3, Pending: true}},
		{"yesterday missed, no save", juneSpan(1, 3), 5, false, Streak{Longest: 3, Pending: true}},
		{"six days", juneSpan(1, 6), 6, false, Streak{Current: 6, Longest: 6}},
		{"seventh day earns", juneSpan(1, 7), 7, false, Streak{Current: 7, Longest: 7, Saves: 1}},
		{"a save bridges without adding a day", juneSpan(1, 7, 9), 9, false, Streak{Current: 8, Longest: 8}},
		{"miss already spent while today is pending", juneSpan(1, 7), 9, false, Streak{Current: 7, Longest: 7, Pending: true}},
		{"two saves, two-day gap", juneSpan(1, 14, 17), 17, false, Streak{Current: 15, Longest: 15}},
		{"gap longer than the saves", juneSpan(1, 14, 18), 18, false, Streak{Current: 1, Longest: 14}},
		{"third save lost", juneSpan(1, 21), 21, false, Streak{Current: 21, Longest: 21, Saves: 2}},
		{"count restarts after a break", juneSpan(1, 3, 5, 6, 7, 8, 9, 10, 11), 11, false, Streak{Current: 7, Longest: 7, Saves: 1}},
		{"longest outlives current", juneSpan(1, 5, 7, 8), 8, false, Streak{Current: 2, Longest: 5}},
		{"weekend bridged free", juneSpan(1, 5, 8), 8, true, Streak{Current: 6, Longest: 6}},
		{"same days, setting off", juneSpan(1, 5, 8), 8, false, Streak{Current: 1, Longest: 5}},
		{"studied Saturday counts", juneSpan(1, 6, 8), 8, true, Streak{Current: 7, Longest: 7, Saves: 1}},
		{"weekend uses no save", juneSpan(1, 12, 15), 15, true, Streak{Current: 13, Longest: 13, Saves: 1}},
		{"missed Monday still counts", juneSpan(1, 5, 9), 9, true, Streak{Current: 1, Longest: 5}},
		{"pending on a weekend off", juneSpan(1, 5), 7, true, Streak{Current: 5, Longest: 5, Pending: true}},
		{"day after today ignored", juneSpan(1, 9), 3, false, Streak{Current: 3, Longest: 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FoldStreak(tt.days, june(tt.today)[0], tt.weekendsOff); got != tt.want {
				t.Errorf("FoldStreak = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestPastDailyLimit(t *testing.T) {
	s := DeckSettings{NewPerDay: 2, RevPerDay: 5}
	for _, tt := range []struct {
		introduced, reviewed int64
		want                 bool
	}{{0, 0, false}, {2, 0, false}, {3, 0, true}, {2, 3, false}, {1, 5, true}} {
		if got := PastDailyLimit(s, tt.introduced, tt.reviewed); got != tt.want {
			t.Errorf("PastDailyLimit(introduced %d, reviewed %d) = %v, want %v", tt.introduced, tt.reviewed, got, tt.want)
		}
	}
}
