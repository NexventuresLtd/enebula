// Package reporting holds the calendar of every report: days, weeks, months
// and years in Africa/Kigali.
package reporting

import "time"

// Kigali is the reporting time zone, Africa/Kigali: UTC+2 all year (Rwanda
// has no daylight saving time), fixed here so reporting periods never depend
// on the host's tz database.
var Kigali = time.FixedZone("Africa/Kigali", 2*60*60)

func midnight(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, Kigali).UTC()
}

// DayStart is the start (as UTC) of the Kigali day holding t.
func DayStart(t time.Time) time.Time {
	k := t.In(Kigali)
	return midnight(k.Year(), k.Month(), k.Day())
}

// WeekStart is the start (as UTC) of the Kigali week, from Monday, holding t.
func WeekStart(t time.Time) time.Time {
	k := t.In(Kigali)
	return midnight(k.Year(), k.Month(), k.Day()-(int(k.Weekday())+6)%7)
}

// MonthStart is the start (as UTC) of the Kigali month holding t.
func MonthStart(t time.Time) time.Time {
	k := t.In(Kigali)
	return midnight(k.Year(), k.Month(), 1)
}

// YearStart is the start (as UTC) of the Kigali year holding t.
func YearStart(t time.Time) time.Time {
	return midnight(t.In(Kigali).Year(), time.January, 1)
}
