package prometheus

import (
	"testing"
	"time"
)

func TestTSDBStatusTimeRange(t *testing.T) {
	fixedNow := time.Date(2026, 12, 1, 23, 30, 0, 0, time.UTC)
	tests := []struct {
		name      string
		date      string
		timezone  string
		wantStart string
		wantEnd   string
	}{
		{
			name:      "UTC explicit day",
			date:      "2026-12-01",
			wantStart: "2026-12-01T00:00:00Z",
			wantEnd:   "2026-12-01T23:59:59.999Z",
		},
		{
			name:      "Tokyo day boundaries",
			date:      "2026-12-01",
			timezone:  "Asia/Tokyo",
			wantStart: "2026-11-30T15:00:00Z",
			wantEnd:   "2026-12-01T14:59:59.999Z",
		},
		{
			name:      "New York DST transition uses local calendar day",
			date:      "2026-03-08",
			timezone:  "America/New_York",
			wantStart: "2026-03-08T05:00:00Z",
			wantEnd:   "2026-03-09T03:59:59.999Z",
		},
		{
			name:      "empty date uses current day in selected timezone",
			timezone:  "Asia/Tokyo",
			wantStart: "2026-12-01T15:00:00Z",
			wantEnd:   "2026-12-02T14:59:59.999Z",
		},
		{
			name:      "date zero compatibility",
			date:      "0",
			timezone:  "Asia/Tokyo",
			wantStart: "1970-01-01T00:00:00Z",
			wantEnd:   "1970-01-01T23:59:59.999Z",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			start, end, err := tsdbStatusTimeRange(tc.date, tc.timezone, fixedNow)
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			gotStart := time.UnixMilli(start).UTC().Format(time.RFC3339Nano)
			gotEnd := time.UnixMilli(end).UTC().Format(time.RFC3339Nano)
			if gotStart != tc.wantStart {
				t.Fatalf("unexpected start; got %s; want %s", gotStart, tc.wantStart)
			}
			if gotEnd != tc.wantEnd {
				t.Fatalf("unexpected end; got %s; want %s", gotEnd, tc.wantEnd)
			}
		})
	}
}

func TestTSDBStatusTimeRangeInvalidArgs(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, _, err := tsdbStatusTimeRange("2026-02-30", "", now); err == nil {
		t.Fatal("expected invalid date error")
	}
	if _, _, err := tsdbStatusTimeRange("2026-12-01", "Not/A_Timezone", now); err == nil {
		t.Fatal("expected invalid timezone error")
	}
}
