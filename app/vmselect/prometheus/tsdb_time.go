package prometheus

import (
	"fmt"
	"time"
)

const secsPerDay = 3600 * 24

// tsdbStatusTimeRange returns the inclusive millisecond range for the selected day.
// An empty date selects the current day in timezone. The date=0 compatibility mode
// keeps the original Unix-day range.
func tsdbStatusTimeRange(dateStr, timezone string, now time.Time) (int64, int64, error) {
	if dateStr == "0" {
		return 0, int64(secsPerDay)*1000 - 1, nil
	}

	loc := time.UTC
	if timezone != "" {
		var err error
		loc, err = time.LoadLocation(timezone)
		if err != nil {
			return 0, 0, fmt.Errorf("cannot parse `timezone` arg %q: %w", timezone, err)
		}
	}
	if dateStr == "" {
		dateStr = now.In(loc).Format("2006-01-02")
	}
	day, err := time.ParseInLocation("2006-01-02", dateStr, loc)
	if err != nil {
		return 0, 0, fmt.Errorf("cannot parse `date` arg %q: %w", dateStr, err)
	}
	start := day.UnixMilli()
	end := day.AddDate(0, 0, 1).UnixMilli() - 1
	return start, end, nil
}
