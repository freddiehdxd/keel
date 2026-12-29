package ops

import (
	"fmt"
	"testing"
	"time"
)

// at parses a time written as "2026-03-14 02:00" in UTC.
func at(s string) time.Time {
	v, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return v
}

// daily returns one time per day, at 02:00, for n days ending on last.
func daily(last string, n int) []time.Time {
	end := at(last + " 02:00")
	out := make([]time.Time, 0, n)
	for i := n - 1; i >= 0; i-- {
		out = append(out, end.AddDate(0, 0, -i))
	}
	return out
}

func TestRetentionRule(t *testing.T) {
	def := Retention{Daily: 14, Weekly: 8, Recent: 48 * time.Hour}
	tests := []struct {
		name  string
		rule  Retention
		now   string
		times []time.Time
		// keep lists what must stay, as "2006-01-02 15:04".
		keep []string
	}{
		{
			name:  "nothing to do with no backups",
			rule:  def,
			now:   "2026-03-14 03:00",
			times: nil,
			keep:  nil,
		},
		{
			name:  "fewer backups than the daily limit are all kept",
			rule:  def,
			now:   "2026-03-14 03:00",
			times: daily("2026-03-14", 5),
			keep:  []string{"2026-03-10 02:00", "2026-03-11 02:00", "2026-03-12 02:00", "2026-03-13 02:00", "2026-03-14 02:00"},
		},
		{
			// 2026-03-14 is a Saturday. The 14 newest days are Mar 1 to
			// Mar 14. Before that, the newest backup of each week stays:
			// the weeks holding Mar 14, Mar 8, Mar 1 are already covered by
			// daily ones, then Sundays Feb 22, 15, 8, 1 and Jan 25 make
			// eight weeks in all.
			name:  "a hundred days of nightly backups",
			rule:  def,
			now:   "2026-03-14 03:00",
			times: daily("2026-03-14", 100),
			keep: []string{
				"2026-01-25 02:00", "2026-02-01 02:00", "2026-02-08 02:00", "2026-02-15 02:00", "2026-02-22 02:00",
				"2026-03-01 02:00", "2026-03-02 02:00", "2026-03-03 02:00", "2026-03-04 02:00", "2026-03-05 02:00",
				"2026-03-06 02:00", "2026-03-07 02:00", "2026-03-08 02:00", "2026-03-09 02:00", "2026-03-10 02:00",
				"2026-03-11 02:00", "2026-03-12 02:00", "2026-03-13 02:00", "2026-03-14 02:00",
			},
		},
		{
			name: "only the newest backup of an older day is kept",
			rule: Retention{Daily: 2, Weekly: 0, Recent: time.Hour},
			now:  "2026-03-14 12:00",
			times: []time.Time{
				at("2026-03-12 02:00"), at("2026-03-12 09:00"), at("2026-03-12 17:00"),
				at("2026-03-13 02:00"), at("2026-03-13 16:00"),
				at("2026-03-14 02:00"),
			},
			keep: []string{"2026-03-13 16:00", "2026-03-14 02:00"},
		},
		{
			name: "every recent backup is kept, such as the one a deploy takes",
			rule: Retention{Daily: 1, Weekly: 0, Recent: 48 * time.Hour},
			now:  "2026-03-14 12:00",
			times: []time.Time{
				at("2026-03-11 02:00"),
				at("2026-03-12 11:59"),
				at("2026-03-12 12:01"), at("2026-03-13 02:00"), at("2026-03-13 15:30"), at("2026-03-14 02:00"),
			},
			keep: []string{"2026-03-12 12:01", "2026-03-13 02:00", "2026-03-13 15:30", "2026-03-14 02:00"},
		},
		{
			name:  "days without a backup do not use up the limit",
			rule:  Retention{Daily: 3, Weekly: 0, Recent: time.Hour},
			now:   "2026-03-14 12:00",
			times: []time.Time{at("2026-01-05 02:00"), at("2026-02-10 02:00"), at("2026-03-01 02:00"), at("2026-03-14 02:00")},
			keep:  []string{"2026-02-10 02:00", "2026-03-01 02:00", "2026-03-14 02:00"},
		},
		{
			// Weeks run Monday to Sunday. Sunday Mar 8 and Monday Mar 9 are
			// in different weeks; Jan 1 2027 is in the last week of 2026.
			name: "weeks are counted Monday to Sunday, across a new year",
			rule: Retention{Daily: 0, Weekly: 2, Recent: time.Hour},
			now:  "2027-01-03 12:00",
			times: []time.Time{
				at("2026-12-20 02:00"), at("2026-12-21 02:00"), at("2026-12-27 02:00"),
				at("2026-12-28 02:00"), at("2026-12-31 02:00"), at("2027-01-01 02:00"),
			},
			keep: []string{"2026-12-27 02:00", "2027-01-01 02:00"},
		},
		{
			name:  "the newest backup is never removed, even with every limit at zero",
			rule:  Retention{Daily: 0, Weekly: 0, Recent: 0},
			now:   "2026-06-01 12:00",
			times: []time.Time{at("2026-03-12 02:00"), at("2026-03-13 02:00")},
			keep:  []string{"2026-03-13 02:00"},
		},
		{
			name:  "the order backups are given in does not matter",
			rule:  Retention{Daily: 2, Weekly: 0, Recent: time.Hour},
			now:   "2026-03-14 12:00",
			times: []time.Time{at("2026-03-14 02:00"), at("2026-03-11 02:00"), at("2026-03-13 02:00"), at("2026-03-12 02:00")},
			keep:  []string{"2026-03-13 02:00", "2026-03-14 02:00"},
		},
		{
			// Days are UTC days whatever zone the times are written in.
			name: "days are counted in UTC",
			rule: Retention{Daily: 2, Weekly: 0, Recent: time.Hour},
			now:  "2026-03-14 12:00",
			times: []time.Time{
				at("2026-03-13 23:30").In(time.FixedZone("east", 5*3600)),
				at("2026-03-13 22:00"),
			},
			keep: []string{"2026-03-13 23:30"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			keep := tc.rule.Keep(tc.times, at(tc.now))
			if len(keep) != len(tc.times) {
				t.Fatalf("Keep returned %d answers for %d backups", len(keep), len(tc.times))
			}
			got := map[string]bool{}
			for i, k := range keep {
				if k {
					got[tc.times[i].UTC().Format("2006-01-02 15:04")] = true
				}
			}
			want := map[string]bool{}
			for _, s := range tc.keep {
				want[s] = true
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("kept\n  %v\nwant\n  %v", got, want)
			}
		})
	}
}

func TestDefaultRetention(t *testing.T) {
	r := DefaultRetention()
	if r.Daily != 14 || r.Weekly != 8 || r.Recent != 48*time.Hour {
		t.Fatalf("default retention = %+v", r)
	}
}
