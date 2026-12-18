package service

import (
	"testing"
	"time"
)

// dob is the shape the repository hands over: a UTC midnight parsed from
// patients.tgl_lahir. visit builds the visit date the way registration does,
// in the configured timezone.
func dob(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

var wib = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		panic(err)
	}
	return loc
}()

func visit(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, wib)
}

// TestAgePartsMatchesSimpus locks the field semantics of `visits`.
//
// The expected values were produced by the real Simpus::hitung_usia() against
// the production database, so they are the contract, not an approximation.
func TestAgePartsMatchesSimpus(t *testing.T) {
	tests := []struct {
		name       string
		dob, visit time.Time
		want       Age
	}{
		{
			// Patient 026136. This is the regression that started the fix: the
			// old code wrote the birth day and month (9 and 1), so SIMPUS
			// rendered "0 Thn 1 Bln 9 Hr" instead of "0 Thn 11 Bln 5 Hr".
			name:  "026136 at 2026-12-14",
			dob:   dob(2026, time.January, 9),
			visit: visit(2026, time.December, 14),
			want:  Age{Years: 0, Months: 11, Days: 5},
		},
		{
			name:  "026136 at 2026-11-30",
			dob:   dob(2026, time.January, 9),
			visit: visit(2026, time.November, 30),
			want:  Age{Years: 0, Months: 10, Days: 21},
		},
		{
			name:  "026136 at 2026-10-16",
			dob:   dob(2026, time.January, 9),
			visit: visit(2026, time.October, 16),
			want:  Age{Years: 0, Months: 9, Days: 7},
		},
		{
			name:  "newborn on the day of birth is all zero",
			dob:   dob(2026, time.January, 9),
			visit: visit(2026, time.January, 9),
			want:  Age{},
		},
		{
			name:  "one day old",
			dob:   dob(2026, time.January, 9),
			visit: visit(2026, time.January, 10),
			want:  Age{Years: 0, Months: 0, Days: 1},
		},
		{
			// 31 days: the leftover month rolls over, which is what moves the
			// groupage from 2 to 3. The old day-count arithmetic reported 30
			// here and kept the baby in band 2.
			name:  "31 days old rolls into the first month",
			dob:   dob(2026, time.January, 9),
			visit: visit(2026, time.February, 9),
			want:  Age{Years: 0, Months: 1, Days: 0},
		},
		{
			name:  "exactly one year",
			dob:   dob(2025, time.January, 9),
			visit: visit(2026, time.January, 9),
			want:  Age{Years: 1, Months: 0, Days: 0},
		},
		{
			name:  "one day before the first birthday",
			dob:   dob(2025, time.January, 9),
			visit: visit(2026, time.January, 8),
			want:  Age{Years: 0, Months: 11, Days: 30},
		},
		{
			// Born on the 31st, visiting in a 31 day month. PHP anchors the
			// leftover days at mktime(0,0,0, 2, 31, 2026), and mktime rolls
			// Feb 31 forward to Mar 3, so 12 days remain.
			name:  "day of month overflows a short month",
			dob:   dob(2026, time.January, 31),
			visit: visit(2026, time.March, 15),
			want:  Age{Years: 0, Months: 1, Days: 12},
		},
		{
			// Production row for patient 003291. The anchor rolls one day past
			// the visit date; Simpus::datediff('d') swaps the operands and
			// reports a positive day, so the answer is 1 and not -1.
			name:  "anchor past the visit date still reports positive days",
			dob:   dob(1965, time.July, 30),
			visit: visit(2025, time.March, 1),
			want:  Age{Years: 59, Months: 7, Days: 1},
		},
		{
			// Production row for patient 020678, same March rollover.
			name:  "new year birth rolls into March",
			dob:   dob(2023, time.December, 31),
			visit: visit(2026, time.March, 2),
			want:  Age{Years: 2, Months: 2, Days: 1},
		},
		{
			// Production row for patient 907445, born on the 31st.
			name:  "adult born on the 31st rolls into March",
			dob:   dob(2002, time.August, 31),
			visit: visit(2026, time.March, 2),
			want:  Age{Years: 23, Months: 6, Days: 1},
		},
		{
			name:  "adult",
			dob:   dob(1980, time.December, 8),
			visit: visit(2023, time.April, 11),
			want:  Age{Years: 42, Months: 4, Days: 3},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := ageParts(test.dob, test.visit); got != test.want {
				t.Fatalf("ageParts(%s, %s) = %+v, want %+v",
					test.dob.Format("2006-01-02"), test.visit.Format("2006-01-02"), got, test.want)
			}
		})
	}
}

// TestAgePartsIgnoresTimezone pins the bug that made groupageID lose a day:
// the date of birth arrives in UTC while the visit date is built in WIB.
func TestAgePartsIgnoresTimezone(t *testing.T) {
	birth := dob(2026, time.January, 9)
	want := Age{Years: 0, Months: 1, Days: 0}

	// 31 days later, expressed in several locations, must all agree.
	for _, loc := range []*time.Location{time.UTC, wib, time.FixedZone("WITA", 8*60*60)} {
		on := time.Date(2026, time.February, 9, 0, 0, 0, 0, loc)
		if got := ageParts(birth, on); got != want {
			t.Fatalf("ageParts in %s = %+v, want %+v", loc, got, want)
		}
	}
}

// TestGroupageForMatchesSimpus locks the band edges of Simpus::kelompok_umur().
func TestGroupageForMatchesSimpus(t *testing.T) {
	tests := []struct {
		name string
		age  Age
		want int
	}{
		{"newborn day 0", Age{Days: 0}, 1},
		{"7 days", Age{Days: 7}, 1},
		{"8 days", Age{Days: 8}, 2},
		{"30 days", Age{Days: 30}, 2},
		{"one month", Age{Months: 1, Days: 0}, 3},
		{"eleven months", Age{Months: 11, Days: 5}, 3},
		{"one year", Age{Years: 1}, 4},
		{"four years", Age{Years: 4}, 4},
		{"five years", Age{Years: 5}, 5},
		{"nine years", Age{Years: 9}, 5},
		{"ten years", Age{Years: 10}, 6},
		{"nineteen years", Age{Years: 19}, 7},
		{"twenty years", Age{Years: 20}, 8},
		{"forty four years", Age{Years: 44}, 8},
		{"forty five years", Age{Years: 45}, 9},
		{"fifty nine years", Age{Years: 59}, 10},
		{"sixty years", Age{Years: 60}, 11},
		{"sixty nine years", Age{Years: 69}, 11},
		{"seventy years", Age{Years: 70}, 12},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := groupageFor(test.age); got != test.want {
				t.Fatalf("groupageFor(%+v) = %d, want %d", test.age, got, test.want)
			}
		})
	}
}

// TestAgeAndGroupageForInfantBands guards the reported symptom end to end: the
// leftover fields and the band have to move together.
func TestAgeAndGroupageForInfantBands(t *testing.T) {
	tests := []struct {
		name     string
		on       time.Time
		wantAge  Age
		wantBand int
	}{
		{"3 days", visit(2026, time.January, 12), Age{Days: 3}, 1},
		{"8 days", visit(2026, time.January, 17), Age{Days: 8}, 2},
		{"30 days", visit(2026, time.February, 8), Age{Days: 30}, 2},
		{"31 days", visit(2026, time.February, 9), Age{Months: 1}, 3},
		{"6 months", visit(2026, time.July, 9), Age{Months: 6}, 3},
		{"11 months", visit(2026, time.December, 14), Age{Months: 11, Days: 5}, 3},
	}

	birth := dob(2026, time.January, 9)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			age := ageParts(birth, test.on)
			if age != test.wantAge {
				t.Fatalf("ageParts = %+v, want %+v", age, test.wantAge)
			}
			if got := groupageFor(age); got != test.wantBand {
				t.Fatalf("groupageFor = %d, want %d", got, test.wantBand)
			}
		})
	}
}
