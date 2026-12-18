package services

import (
	"strings"
	"testing"
	"time"
)

func TestCapitalizeFirstLeavesAnEmptyNameEmpty(t *testing.T) {
	if got := capitalizeFirst(""); got != "" {
		t.Fatalf("capitalizeFirst(\"\") = %q, want empty", got)
	}
	if got := capitalizeFirst("четверг"); got != "Четверг" {
		t.Fatalf("capitalizeFirst = %q, want %q", got, "Четверг")
	}
}

func TestLocalizedDateDayMonthWordsNamesTheMonthWithoutAYear(t *testing.T) {
	if got := LocalizedDateDayMonthWords("ru", time.Time{}); got != "" {
		t.Fatalf("zero date = %q, want empty", got)
	}
	day := time.Date(2026, time.December, 30, 0, 0, 0, 0, time.UTC)
	if got := LocalizedDateDayMonthWords("ru", day); got != "30 дек" {
		t.Fatalf("ru = %q, want %q", got, "30 дек")
	}
	if got := LocalizedDateDayMonthWords("en", day); strings.Contains(got, "2026") || !strings.Contains(got, "30") {
		t.Fatalf("en = %q, want day and month without the year", got)
	}
}
