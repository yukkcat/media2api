package controlplane

import (
	"testing"
	"time"
)

func TestStatisticsQueryCustomWindowAndBucketLayout(t *testing.T) {
	from := time.Date(2026, 10, 1, 0, 0, 0, 123456789, time.FixedZone("JST", 9*60*60))
	to := from.Add(3*time.Hour + 17*time.Minute)
	resolvedFrom, resolvedTo, err := (StatisticsQuery{From: &from, To: &to}).window(time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !resolvedFrom.Equal(from.UTC().Truncate(time.Microsecond)) || !resolvedTo.Equal(to.UTC().Truncate(time.Microsecond)) {
		t.Fatalf("resolved window = %s..%s", resolvedFrom, resolvedTo)
	}
	layout := StatisticsBucketLayout(resolvedFrom, resolvedTo)
	if layout.Width != time.Hour || layout.Count != 4 {
		t.Fatalf("bucket layout = %s x %d", layout.Width, layout.Count)
	}
	_, finalEnd := layout.Bounds(layout.Count - 1)
	if !finalEnd.Equal(resolvedTo) {
		t.Fatalf("final bucket ends at %s, want %s", finalEnd, resolvedTo)
	}
}

func TestStatisticsQueryRejectsInvalidCustomWindow(t *testing.T) {
	now := time.Now().UTC()
	tooLong := now.Add(31*24*time.Hour + time.Microsecond)
	for name, query := range map[string]StatisticsQuery{
		"missing end":   {From: &now},
		"missing start": {To: &tooLong},
		"reversed":      {From: &tooLong, To: &now},
		"too long":      {From: &now, To: &tooLong},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := query.window(now); err == nil {
				t.Fatal("accepted invalid statistics window")
			}
		})
	}
}

func TestStatisticsBucketsKeepCalendarBoundariesAndExactWindow(t *testing.T) {
	parse := func(value string) time.Time {
		valueTime, err := time.Parse(time.RFC3339, value)
		if err != nil {
			t.Fatal(err)
		}
		return valueTime
	}
	for _, tc := range []struct {
		name, from, to, origin string
		width                  time.Duration
		count                  int
	}{
		{"partial rolling day", "2026-10-01T16:27:00Z", "2026-10-02T16:27:00Z", "2026-10-01T16:00:00Z", time.Hour, 25},
		{"whole rolling day", "2026-10-01T16:00:00Z", "2026-10-02T16:00:00Z", "2026-10-01T16:00:00Z", time.Hour, 24},
		{"daily across year", "2026-12-30T19:15:00Z", "2027-01-06T19:15:00Z", "2026-12-30T16:00:00Z", 24 * time.Hour, 8},
		{"48 hour threshold", "2026-10-01T16:27:00Z", "2026-10-03T16:27:00Z", "2026-10-01T16:00:00Z", time.Hour, 49},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, to := parse(tc.from), parse(tc.to)
			layout := StatisticsBucketLayout(from, to)
			if !layout.Origin.Equal(parse(tc.origin)) || layout.Width != tc.width || layout.Count != tc.count {
				t.Fatalf("layout = %+v", layout)
			}
			previousEnd := from
			for i := 0; i < layout.Count; i++ {
				start, end := layout.Bounds(i)
				if !start.Equal(previousEnd) || !start.Before(end) || start.Before(from) || end.After(to) {
					t.Fatalf("bucket %d: %s..%s", i, start, end)
				}
				previousEnd = end
			}
			if !previousEnd.Equal(to) {
				t.Fatal("last bucket did not retain exact to")
			}
		})
	}
	from := parse("2026-10-01T16:27:00Z")
	first, next := StatisticsBucketLayout(from, from.Add(24*time.Hour)), StatisticsBucketLayout(from.Add(5*time.Minute), from.Add(24*time.Hour+5*time.Minute))
	for i := 1; i < first.Count-1; i++ {
		start, end := first.Bounds(i)
		nextStart, nextEnd := next.Bounds(i)
		if !start.Equal(nextStart) || !end.Equal(nextEnd) {
			t.Fatalf("completed bucket %d moved", i)
		}
	}
}
