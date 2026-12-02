package dialplan

import (
	"testing"
	"time"
)

func TestIsOpen(t *testing.T) {
	windows := []DayWindow{
		{Weekday: time.Monday, Enabled: true, Open: "08:00", Close: "17:00"},
	}
	holidays := []Holiday{
		{Date: "2026-12-25", Name: "Christmas"},
	}

	// Monday 2026-12-07 10:00 America/Chicago (CST = UTC-6 -> 16:00 UTC)
	monOpen := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)
	open, err := IsOpen(monOpen, "America/Chicago", windows, holidays)
	if err != nil || !open {
		t.Fatalf("expected open on Monday 10:00 CST, got open=%v err=%v", open, err)
	}

	// Monday 2026-12-07 18:00 CST -> closed
	monClosed := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	open, err = IsOpen(monClosed, "America/Chicago", windows, holidays)
	if err != nil || open {
		t.Fatalf("expected closed after 17:00 CST, got open=%v err=%v", open, err)
	}

	// Holiday check (Friday 2026-12-25 even if Friday were enabled)
	windows = append(windows, DayWindow{Weekday: time.Friday, Enabled: true, Open: "08:00", Close: "17:00"})
	xmas := time.Date(2026, 12, 25, 16, 0, 0, 0, time.UTC)
	open, err = IsOpen(xmas, "America/Chicago", windows, holidays)
	if err != nil || open {
		t.Fatalf("expected closed on holiday, got open=%v err=%v", open, err)
	}
}
