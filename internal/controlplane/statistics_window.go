package controlplane

import (
	"fmt"
	"time"
)

// StatisticsQuery selects a shared half-open terminal-time window. Omission
// preserves the rolling 24-hour view used by channel and model monitoring.
type StatisticsQuery struct {
	From *time.Time
	To   *time.Time
}

// ResolveStatisticsWindow resolves a query against one clock instant. An
// overview uses this helper once and passes the resulting bounds to every
// underlying statistic reader, so all panels share the exact same window.
func ResolveStatisticsWindow(query StatisticsQuery, now time.Time) (time.Time, time.Time, error) {
	return query.window(now)
}

func (q StatisticsQuery) window(now time.Time) (time.Time, time.Time, error) {
	to := now.UTC().Truncate(time.Microsecond)
	from := to.Add(-24 * time.Hour)
	if q.From == nil && q.To == nil {
		return from, to, nil
	}
	if q.From == nil || q.To == nil {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: from and to must be supplied together", ErrInvalidArgument)
	}
	from, to = q.From.UTC().Truncate(time.Microsecond), q.To.UTC().Truncate(time.Microsecond)
	if from.IsZero() || to.IsZero() || !from.Before(to) || to.Sub(from) > 31*24*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: statistics window must be positive and at most 31 days", ErrInvalidArgument)
	}
	return from, to, nil
}

// StatisticsBuckets keeps exact query bounds separate from stable calendar
// boundaries. Only the first and last buckets may be clipped to the window.
type StatisticsBuckets struct {
	Origin time.Time
	Width  time.Duration
	Count  int
	from   time.Time
	to     time.Time
}

// StatisticsBucketLayout is shared by persistence and response validation. Hour
// buckets start on the hour; daily buckets start at midnight in UTC+8, the
// dashboard's Asia/Shanghai calendar. The query itself is never rounded.
func StatisticsBucketLayout(from, to time.Time) StatisticsBuckets {
	width := time.Hour
	offset := time.Duration(0)
	if to.Sub(from) > 48*time.Hour {
		width = 24 * time.Hour
		offset = 8 * time.Hour
	}
	origin := from.UTC().Add(offset).Truncate(width).Add(-offset)
	return StatisticsBuckets{Origin: origin, Width: width, Count: int((to.Sub(origin) + width - 1) / width), from: from, to: to}
}

func (b StatisticsBuckets) Bounds(index int) (time.Time, time.Time) {
	from := b.Origin.Add(time.Duration(index) * b.Width)
	to := from.Add(b.Width)
	if from.Before(b.from) {
		from = b.from
	}
	if to.After(b.to) {
		to = b.to
	}
	return from, to
}
