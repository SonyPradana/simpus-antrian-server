package service

import "time"

// Age is the patient age at a visit, split the way SIMPUS stores it.
//
// SIMPUS does not store the date of birth parts in `visits`. It stores the
// *remaining* age: `umur` holds whole years, `bulanlahir` holds the leftover
// months (0-11) and `harilahir` holds the leftover days (0-30). The reference
// implementation is Simpus::hitung_usia() in
// app/controllers/components/simpus.php, which also feeds
// Simpus::kelompok_umur() for `groupage_id`.
//
// Writing the day and month of birth into these columns (as this server used
// to) makes SIMPUS render nonsense such as "0 Thn 1 Bln 9 Hr" for a 11 month
// old baby.
type Age struct {
	Years  int
	Months int
	Days   int
}

// ageParts mirrors Simpus::hitung_usia().
//
// The PHP version works on calendar fields, not on elapsed seconds:
//
//	$umur['tahun'] = datediff('y', $start, $end)              // whole years
//	$selisih_bulan = datediff('m', $start, $end)
//	$umur['bulan'] = $selisih_bulan % 12                      // leftover months
//	$new_start     = mktime(0, 0, 0, $start_m + $bulan, $start_d, $start_y + $tahun)
//	$umur['hari']  = datediff('d', $new_start, $end)          // leftover days
//
// mktime() normalises overflow, so a 31st in a short month rolls into the next
// month. civilDate reproduces that with time.Date, which does the same.
//
// Simpus::datediff() also swaps the operands when the second date is earlier
// and returns the difference as a positive number. That matters when the anchor
// rolls past the visit date: born 1965-07-30, visiting 2025-03-01 anchors at
// 2025-03-02, and PHP reports 1 day, not -1.
func ageParts(dob, on time.Time) Age {
	// Only the calendar date matters. Normalising both sides to the same
	// location keeps the day arithmetic honest: the repository parses the date
	// of birth in UTC while the visit date is built in the configured
	// timezone, and mixing the two silently loses a day.
	dob = civilDate(dob)
	on = civilDate(on)

	// PHP compares date strings; anything not after the birth date is zero.
	if !on.After(dob) {
		return Age{}
	}

	years := dateDiffYears(dob, on)
	months := dateDiffMonths(dob, on) % 12

	// Anchor at birth date plus the whole years and leftover months, keeping
	// the birth day of month and letting Go normalise an overflowing day.
	anchor := time.Date(
		dob.Year()+years,
		dob.Month()+time.Month(months),
		dob.Day(),
		0, 0, 0, 0, time.UTC,
	)
	days := int(on.Sub(anchor).Hours() / 24)
	if days < 0 {
		// Simpus::datediff('d') swaps the operands instead of returning a
		// negative number, so the leftover days are always positive.
		days = -days
	}

	return Age{Years: years, Months: months, Days: days}
}

// civilDate drops the clock and timezone so date arithmetic is timezone free.
func civilDate(value time.Time) time.Time {
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC)
}

// dateDiffYears mirrors datediff('y') in Simpus::datediff().
func dateDiffYears(from, to time.Time) int {
	diff := to.Year() - from.Year()
	if from.Month() > to.Month() {
		diff--
	} else if from.Month() == to.Month() && from.Day() > to.Day() {
		diff--
	}
	return diff
}

// dateDiffMonths mirrors datediff('m') in Simpus::datediff().
func dateDiffMonths(from, to time.Time) int {
	diff := (to.Year()*12 + int(to.Month())) - (from.Year()*12 + int(from.Month()))
	if from.Day() > to.Day() {
		diff--
	}
	return diff
}

// groupageFor mirrors Simpus::kelompok_umur().
//
// Note the infant bands are driven by the leftover fields, not by a day count:
// group 1 is "0-7 hari", group 2 is "8-30 hari" and group 3 is "<1 tahun".
// A baby with leftover months is therefore always group 3, and the day bands
// only apply during the first month of life.
func groupageFor(age Age) int {
	switch {
	case age.Months == 0 && age.Years == 0 && age.Days >= 0 && age.Days <= 7:
		return 1
	case age.Months == 0 && age.Years == 0 && age.Days >= 8 && age.Days <= 30:
		return 2
	case age.Months != 0 && age.Years == 0:
		return 3
	case age.Years >= 1 && age.Years <= 4:
		return 4
	case age.Years >= 5 && age.Years <= 9:
		return 5
	case age.Years >= 10 && age.Years <= 14:
		return 6
	case age.Years >= 15 && age.Years <= 19:
		return 7
	case age.Years >= 20 && age.Years <= 44:
		return 8
	case age.Years >= 45 && age.Years <= 54:
		return 9
	case age.Years >= 55 && age.Years <= 59:
		return 10
	case age.Years >= 60 && age.Years <= 69:
		return 11
	default:
		return 12
	}
}
