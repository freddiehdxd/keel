package ops

import (
	"fmt"
	"sort"
	"time"
)

// Retention says which backups are kept. A backup is kept when any one of
// the three rules keeps it; everything else is removed after the next good
// backup. Days and weeks are counted in UTC, and weeks run Monday to Sunday.
type Retention struct {
	// Daily is how many days keep a backup: the newest backup of each of
	// the newest Daily days that have one.
	Daily int
	// Weekly is how many weeks keep a backup: the newest backup of each of
	// the newest Weekly weeks that have one.
	Weekly int
	// Recent keeps every backup younger than this, so the backup a deploy
	// takes before it migrates is still there the next day.
	Recent time.Duration
}

// DefaultRetention is the rule used when a site sets none: the newest
// backup of each of the last 14 days, the newest of each of the last 8
// weeks, and every backup from the last 48 hours.
func DefaultRetention() Retention {
	return Retention{Daily: 14, Weekly: 8, Recent: 48 * time.Hour}
}

// Keep reports, for each backup time, whether that backup stays. The answer
// at index i is for times[i]; the order of times does not matter. The
// newest backup is always kept, whatever the limits are.
func (r Retention) Keep(times []time.Time, now time.Time) []bool {
	keep := make([]bool, len(times))
	if len(times) == 0 {
		return keep
	}
	// order holds the indexes of times, newest first.
	order := make([]int, len(times))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return times[order[a]].After(times[order[b]]) })

	keep[order[0]] = true
	days, weeks := map[string]bool{}, map[string]bool{}
	for _, i := range order {
		t := times[i].UTC()
		if now.Sub(t) < r.Recent {
			keep[i] = true
		}
		// Walking newest first, the first backup met on a day is that
		// day's newest, and the days are met newest first.
		day := t.Format("2006-01-02")
		if !days[day] && len(days) < r.Daily {
			days[day] = true
			keep[i] = true
		}
		year, week := t.ISOWeek()
		wk := fmt.Sprintf("%d-%02d", year, week)
		if !weeks[wk] && len(weeks) < r.Weekly {
			weeks[wk] = true
			keep[i] = true
		}
	}
	return keep
}
