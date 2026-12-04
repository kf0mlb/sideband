package sip

import (
	"testing"
	"time"

	"sideband/internal/store"
)

func TestHolidayMatchesDate(t *testing.T) {
	once := store.LocationHoliday{Type: "once", Date: "2026-07-03", Name: "Special Day"}
	if !holidayMatchesDate(once, time.Date(2026, 7, 3, 10, 0, 0, 0, time.UTC)) {
		t.Fatal("expected once holiday to match 2026-07-03")
	}
	if holidayMatchesDate(once, time.Date(2027, 7, 3, 10, 0, 0, 0, time.UTC)) {
		t.Fatal("did not expect once holiday to match next year")
	}

	christmas := store.LocationHoliday{Type: "yearly_date", Month: 12, Day: 25, Name: "Christmas"}
	if !holidayMatchesDate(christmas, time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)) ||
		!holidayMatchesDate(christmas, time.Date(2030, 12, 25, 9, 0, 0, 0, time.UTC)) {
		t.Fatal("expected yearly_date Christmas to match Dec 25 across years")
	}

	thanksgiving := store.LocationHoliday{Type: "yearly_nth", Month: 11, Nth: 4, Weekday: int(time.Thursday), Name: "Thanksgiving"}
	if !holidayMatchesDate(thanksgiving, time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("expected Thanksgiving 2026-11-26 (4th Thursday) to match")
	}
	if holidayMatchesDate(thanksgiving, time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("did not expect 3rd Thursday to match Thanksgiving")
	}

	memorial := store.LocationHoliday{Type: "yearly_nth", Month: 5, Nth: -1, Weekday: int(time.Monday), Name: "Memorial Day"}
	if !holidayMatchesDate(memorial, time.Date(2026, 5, 25, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("expected Memorial Day 2026-05-25 (last Monday of May) to match")
	}
}
