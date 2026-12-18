package services

import (
	"strings"
	"testing"
	"time"
)

func TestLocalizedDashboardDateRussian(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	got := LocalizedDashboardDate("ru", value)
	want := "18 февраля 2026, среда"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestLocalizedDashboardDateGerman(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	got := LocalizedDashboardDate("de", value)
	want := "Mittwoch, 18. Februar 2026"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestLocalizedDashboardDateEnglish(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	got := LocalizedDashboardDate("en", value)
	want := "February 18, 2026, Wednesday"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestLocalizedDashboardDateSpanish(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	got := LocalizedDashboardDate("es", value)
	want := "18 de febrero de 2026, miércoles"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestLocalizedDashboardDateFrench(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	got := LocalizedDashboardDate("fr", value)
	want := "mercredi 18 février 2026"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestLocalizedDashboardDateItalian(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	got := LocalizedDashboardDate("it", value)
	want := "mercoledì 18 febbraio 2026"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestLocalizedDashboardDateDanish(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	got := LocalizedDashboardDate("da", value)
	want := "onsdag den 18. februar 2026"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestLocalizedDashboardDateMalay(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	got := LocalizedDashboardDate("ms", value)
	want := "Rabu, 18 Februari 2026"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestLocalizedMonthYear(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	if got := LocalizedMonthYear("de", value); got != "Februar 2026" {
		t.Fatalf("expected german month-year, got %q", got)
	}
	if got := LocalizedMonthYear("ru", value); got != "Февраль 2026" {
		t.Fatalf("expected russian month-year, got %q", got)
	}
	if got := LocalizedMonthYear("en", value); got != "February 2026" {
		t.Fatalf("expected english month-year, got %q", got)
	}
	if got := LocalizedMonthYear("es", value); got != "Febrero 2026" {
		t.Fatalf("expected spanish month-year, got %q", got)
	}
	if got := LocalizedMonthYear("fr", value); got != "Février 2026" {
		t.Fatalf("expected french month-year, got %q", got)
	}
	if got := LocalizedMonthYear("it", value); got != "Febbraio 2026" {
		t.Fatalf("expected italian month-year, got %q", got)
	}
	if got := LocalizedMonthYear("da", value); got != "Februar 2026" {
		t.Fatalf("expected danish month-year, got %q", got)
	}
	if got := LocalizedMonthYear("ms", value); got != "Februari 2026" {
		t.Fatalf("expected malay month-year, got %q", got)
	}
}

func TestLocalizedDateLabel(t *testing.T) {
	value := time.Date(2026, time.February, 18, 0, 0, 0, 0, time.UTC)

	if got := LocalizedDateLabel("de", value); got != "Mi., 18. Feb." {
		t.Fatalf("expected german date label, got %q", got)
	}
	if got := LocalizedDateLabel("ru", value); got != "Ср, 18 февраля" {
		t.Fatalf("expected russian date label, got %q", got)
	}
	if got := LocalizedDateLabel("en", value); got != "Wed, Feb 18" {
		t.Fatalf("expected english date label, got %q", got)
	}
	if got := LocalizedDateLabel("es", value); got != "mié, 18 feb" {
		t.Fatalf("expected spanish date label, got %q", got)
	}
	if got := LocalizedDateLabel("fr", value); got != "mer 18 févr" {
		t.Fatalf("expected french date label, got %q", got)
	}
	if got := LocalizedDateLabel("it", value); got != "mer 18 feb" {
		t.Fatalf("expected italian date label, got %q", got)
	}
	if got := LocalizedDateLabel("da", value); got != "ons. 18. feb." {
		t.Fatalf("expected danish date label, got %q", got)
	}
	if got := LocalizedDateLabel("ms", value); got != "Rab, 18 Feb" {
		t.Fatalf("expected malay date label, got %q", got)
	}
}

func TestLocalizedDayHeadingNamesTheYearOnlyOutsideTheCurrentYear(t *testing.T) {
	day := time.Date(2025, time.October, 5, 0, 0, 0, 0, time.UTC)
	sameYear := time.Date(2025, time.December, 31, 0, 0, 0, 0, time.UTC)
	nextYear := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

	for lang, want := range map[string]string{
		"en": "Sunday, Oct 5, 2025",
		"ru": "Воскресенье, 5 октября 2025",
		"es": "Domingo, 5 oct 2025",
		"de": "Sonntag, 5. Okt. 2025",
		"fr": "Dimanche 5 oct 2025",
		"it": "Domenica 5 ott 2025",
		"da": "Søndag 5. okt. 2025",
		"ms": "Ahad, 5 Okt 2025",
	} {
		if got := LocalizedDayHeading(lang, day, nextYear); got != want {
			t.Errorf("%s: heading for a day in another year = %q, want %q", lang, got, want)
		}
		withYear, withoutYear := LocalizedDayHeading(lang, day, nextYear), LocalizedDayHeading(lang, day, sameYear)
		if !strings.HasSuffix(withYear, " 2025") || strings.Contains(withoutYear, "2025") {
			t.Errorf("%s: year must appear only outside the current year, got %q / %q", lang, withYear, withoutYear)
		}
	}
}

func TestLocalizedDateDisplay(t *testing.T) {
	value := time.Date(2026, time.January, 29, 0, 0, 0, 0, time.UTC)

	if got := LocalizedDateDisplay("de", value); got != "29. Jan. 2026" {
		t.Fatalf("expected german display date, got %q", got)
	}
	if got := LocalizedDateDisplay("ru", value); got != "29.01.2026" {
		t.Fatalf("expected russian display date, got %q", got)
	}
	if got := LocalizedDateDisplay("en", value); got != "Jan 29, 2026" {
		t.Fatalf("expected english display date, got %q", got)
	}
	if got := LocalizedDateDisplay("es", value); got != "29 ene 2026" {
		t.Fatalf("expected spanish display date, got %q", got)
	}
	if got := LocalizedDateDisplay("fr", value); got != "29 janv 2026" {
		t.Fatalf("expected french display date, got %q", got)
	}
	if got := LocalizedDateDisplay("it", value); got != "29 gen 2026" {
		t.Fatalf("expected italian display date, got %q", got)
	}
	if got := LocalizedDateDisplay("da", value); got != "29. jan. 2026" {
		t.Fatalf("expected danish display date, got %q", got)
	}
	if got := LocalizedDateDisplay("ms", value); got != "29 Jan 2026" {
		t.Fatalf("expected malay display date, got %q", got)
	}
}

func TestLocalizedDateShort(t *testing.T) {
	value := time.Date(2026, time.January, 29, 0, 0, 0, 0, time.UTC)

	if got := LocalizedDateShort("de", value); got != "29. Jan." {
		t.Fatalf("expected german short date, got %q", got)
	}
	if got := LocalizedDateShort("ru", value); got != "29.01" {
		t.Fatalf("expected russian short date, got %q", got)
	}
	if got := LocalizedDateShort("en", value); got != "Jan 29" {
		t.Fatalf("expected english short date, got %q", got)
	}
	if got := LocalizedDateShort("es", value); got != "29 ene" {
		t.Fatalf("expected spanish short date, got %q", got)
	}
	if got := LocalizedDateShort("fr", value); got != "29 janv" {
		t.Fatalf("expected french short date, got %q", got)
	}
	if got := LocalizedDateShort("it", value); got != "29 gen" {
		t.Fatalf("expected italian short date, got %q", got)
	}
	if got := LocalizedDateShort("da", value); got != "29. jan." {
		t.Fatalf("expected danish short date, got %q", got)
	}
	if got := LocalizedDateShort("ms", value); got != "29 Jan" {
		t.Fatalf("expected malay short date, got %q", got)
	}
}

func TestLocalizedMonthNamesIsTheHeadingForm(t *testing.T) {
	names := LocalizedMonthNames("ru")
	if len(names) != 12 || names[0] != "Январь" || names[11] != "Декабрь" {
		t.Fatalf("expected the Russian standalone month names, got %v", names)
	}
	december := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	for _, language := range []string{"da", "de", "en", "es", "fr", "it", "ms", "ru", "xx"} {
		got := LocalizedMonthNames(language)[11] + " 2026"
		if want := LocalizedMonthYear(language, december); got != want {
			t.Fatalf("%s: month names give %q, the calendar heading %q", language, got, want)
		}
	}
}
