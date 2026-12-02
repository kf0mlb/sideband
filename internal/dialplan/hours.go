package dialplan

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DayWindow defines open/close HH:MM in 24-hour local time for a weekday.
type DayWindow struct {
	Weekday time.Weekday `json:"weekday"`
	Enabled bool         `json:"enabled"`
	Open    string       `json:"open"`  // e.g. "08:00"
	Close   string       `json:"close"` // e.g. "17:00"
}

// Holiday defines a closed date (YYYY-MM-DD).
type Holiday struct {
	Date string `json:"date"` // "2026-12-25"
	Name string `json:"name"`
}

// IsOpen checks if the given instant falls within an enabled DayWindow and is not a Holiday
// in the specified IANA timezone (e.g. "America/Chicago").
func IsOpen(now time.Time, timezone string, windows []DayWindow, holidays []Holiday) (bool, error) {
	loc := time.UTC
	if timezone != "" {
		l, err := time.LoadLocation(timezone)
		if err != nil {
			return false, fmt.Errorf("load timezone %q: %w", timezone, err)
		}
		loc = l
	}
	local := now.In(loc)
	today := local.Format("2006-01-02")
	for _, h := range holidays {
		if h.Date == today {
			return false, nil
		}
	}

	curMin := local.Hour()*60 + local.Minute()
	for _, w := range windows {
		if !w.Enabled || w.Weekday != local.Weekday() {
			continue
		}
		openMin, err1 := parseHHMM(w.Open)
		closeMin, err2 := parseHHMM(w.Close)
		if err1 != nil || err2 != nil {
			continue
		}
		if curMin >= openMin && curMin < closeMin {
			return true, nil
		}
	}
	return false, nil
}

func parseHHMM(s string) (int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("invalid HH:MM %q", s)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("invalid hour in %q", s)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid minute in %q", s)
	}
	return h*60 + m, nil
}
