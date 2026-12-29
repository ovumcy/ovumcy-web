package services

import (
	"net/mail"
	"strings"
	"testing"
	"time"
	"unicode"
)

// Native Go fuzz targets for the pure parsing/validation policy helpers.
//
// These assert real behavioral oracles (round-trips, idempotency, range
// invariants, independent reimplementations), not just "does not panic". Under
// `go test` they run their seed corpus as ordinary regression tests; run
// `go test -run x -fuzz FuzzName ./internal/services` to actively fuzz one.
//
// This file is the source of truth for the targets, their seed corpora and
// their oracles. policy_fuzz_libfuzzer.go repeats them for ClusterFuzzLite
// behind the `gofuzz` tag and .clusterfuzzlite/build.sh names them a third time;
// policy_fuzz_parity_barrier_test.go fails when the three stop agreeing, so a
// seed or an oracle corrected here must be mirrored in the same commit.

// FuzzParseDayDate checks that date parsing never panics and that any accepted
// value is a date-only instant whose canonical rendering reparses to itself.
func FuzzParseDayDate(f *testing.F) {
	for _, seed := range []string{
		"2024-02-29", " 2023-01-01 ", "", "not-a-date",
		"2024-13-40", "0000-01-01", "2024-02-30", "99999-01-01",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		loc := time.UTC
		got, err := ParseDayDate(raw, loc)
		if err != nil {
			return // rejection is a valid outcome
		}
		if h, m, s := got.Clock(); h != 0 || m != 0 || s != 0 || got.Nanosecond() != 0 {
			t.Fatalf("ParseDayDate(%q) returned a non-midnight instant: %s", raw, got)
		}
		canonical := got.Format("2006-01-02")
		again, err := ParseDayDate(canonical, loc)
		if err != nil {
			t.Fatalf("re-parsing canonical %q failed: %v", canonical, err)
		}
		if !again.Equal(got) {
			t.Fatalf("ParseDayDate not a fixed point: %s != %s", again, got)
		}
	})
}

// FuzzParseDayRange checks that an accepted range never has to < from.
func FuzzParseDayRange(f *testing.F) {
	f.Add("2024-01-01", "2024-01-31")
	f.Add("2024-02-01", "2024-01-01")
	f.Add("", "")
	f.Fuzz(func(t *testing.T, from, to string) {
		loc := time.UTC
		gotFrom, gotTo, err := ParseDayRange(from, to, loc)
		if err != nil {
			return
		}
		if gotTo.Before(gotFrom) {
			t.Fatalf("ParseDayRange(%q,%q) returned to<from: %s < %s", from, to, gotTo, gotFrom)
		}
	})
}

// FuzzValidatePasswordStrength cross-checks the validator against an independent
// reimplementation and a metamorphic property (appending never weakens).
// passwordOracleValid is the independent fuzz oracle for
// ValidatePasswordStrength — structured differently from the implementation and
// kept as a standalone function so the fuzz body stays within complexity limits.
// A password is acceptable iff it has at least 8 runes once the padding at
// either end is peeled off, at most 128 runes with it, is not on the common list and contains neither the product
// name nor a NUL. There is no composition rule.
func passwordOracleValid(password string) bool {
	runes := []rune(password)
	for len(runes) > 0 && passwordOraclePadding(runes[0]) {
		runes = runes[1:]
	}
	for len(runes) > 0 && passwordOraclePadding(runes[len(runes)-1]) {
		runes = runes[:len(runes)-1]
	}
	_, listed := commonPasswords[strings.ToLower(string(runes))]
	return len(runes) >= 8 &&
		len([]rune(password)) <= 128 &&
		!listed &&
		!strings.Contains(password, "\x00") &&
		!strings.Contains(strings.ToLower(password), "ovumcy")
}

// passwordOraclePadding is the oracle's own reading of a rune that shows nothing.
func passwordOraclePadding(r rune) bool {
	switch {
	case unicode.IsSpace(r), unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == 0x2800:
		return true
	}
	return unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r)
}

func FuzzValidatePasswordStrength(f *testing.F) {
	for _, seed := range []string{
		"Abcdef12", "short", "alllowercase", "ALLUPPER123",
		"nodigitsAB", "12345678", "Пароль123", "",
		// 128 characters (accepted) and 129 (rejected) of otherwise-strong input.
		"Aa1" + strings.Repeat("ж", 125),
		"Aa1" + strings.Repeat("x", 126),
		"my-ovumcy-pass", "correct horse battery staple",
		"        ", "  123456  ", "\u200b\u200babcdef\u2800\ufe0f", "zebra\x00lamp",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, password string) {
		err := ValidatePasswordStrength(password, "")
		wantValid := passwordOracleValid(password)

		switch {
		case wantValid && err != nil:
			t.Fatalf("ValidatePasswordStrength(%q) rejected a strong password: %v", password, err)
		case !wantValid && err == nil:
			t.Fatalf("ValidatePasswordStrength(%q) accepted a weak password", password)
		}

		// Metamorphic: appending characters never weakens an accepted password
		// — but only while the result stays within the maximum. Appending
		// past the cap legitimately makes the password too long, so guard the
		// extended length before asserting.
		if err == nil {
			extended := password + "xZ9"
			if len([]rune(extended)) <= 128 {
				if err := ValidatePasswordStrength(extended, ""); err != nil {
					t.Fatalf("appending characters made a strong password weak: %v", err)
				}
			}
		}
	})
}

// FuzzNormalizeAuthEmail checks that any non-empty result is lowercase, trimmed,
// parseable, and a fixed point under re-normalization.
func FuzzNormalizeAuthEmail(f *testing.F) {
	for _, seed := range []string{
		"User@Example.com", "  a@b.co ", "notanemail", "",
		"Имя@example.com", "a@b@c", "A@B.CO",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got := NormalizeAuthEmail(raw)
		if got == "" {
			return
		}
		if got != strings.ToLower(got) {
			t.Fatalf("NormalizeAuthEmail(%q) returned non-lowercase %q", raw, got)
		}
		if got != strings.TrimSpace(got) {
			t.Fatalf("NormalizeAuthEmail(%q) returned untrimmed %q", raw, got)
		}
		if _, err := mail.ParseAddress(got); err != nil {
			t.Fatalf("NormalizeAuthEmail(%q) returned unparseable %q", raw, got)
		}
		if again := NormalizeAuthEmail(got); again != got {
			t.Fatalf("NormalizeAuthEmail not idempotent: %q -> %q", got, again)
		}
	})
}

// FuzzNormalizeRecoveryCode checks idempotency: normalizing a normalized code
// must be a fixed point regardless of input shape, and whatever the format check
// lets through carries a body of 28 or 12 symbols.
func FuzzNormalizeRecoveryCode(f *testing.F) {
	for _, seed := range []string{
		"OVUM-ABCD-EFGH-JKLM", "ovum abcd efgh jklm", "ABCDEFGHJKLM",
		"  OVUM-abcd-efgh-jklm  ", "short", "", "OVUMOVUMOVUMOVUM",
		"OVUM-ABCD-EFGH-JKLM-NPQR-STUV-WXYZ-2345", "ovum abcdefghjklmnpqrstuvwxyz2345",
		// Regression: invalid-UTF-8 bytes that ToUpper expands to a 12-byte body,
		// which the old byte-slicing path mangled non-idempotently.
		"\xa8\xb2000\xd9",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got := NormalizeRecoveryCode(raw)
		if again := NormalizeRecoveryCode(got); again != got {
			t.Fatalf("NormalizeRecoveryCode not idempotent: %q -> %q -> %q", raw, got, again)
		}
		if ValidateRecoveryCodeFormat(got) == nil {
			body := strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(got), "OVUM-"), "-", "")
			if len(body) != 28 && len(body) != 12 {
				t.Fatalf("NormalizeRecoveryCode(%q) = %q passes the format check with a %d-symbol body", raw, got, len(body))
			}
		}
	})
}

// FuzzSanitizeOnboardingCycleAndPeriod checks that clamped output always lands
// in the valid ranges, respects the per-cycle period cap, and is idempotent.
func FuzzSanitizeOnboardingCycleAndPeriod(f *testing.F) {
	for _, seed := range [][2]int{
		{28, 5}, {10, 20}, {200, 100}, {15, 14}, {90, 14}, {-5, -5}, {0, 0},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, cycle, period int) {
		gotCycle, gotPeriod := SanitizeOnboardingCycleAndPeriod(cycle, period)
		if gotCycle < 15 || gotCycle > 90 {
			t.Fatalf("cycle %d out of [15,90] for input (%d,%d)", gotCycle, cycle, period)
		}
		if gotPeriod < 1 || gotPeriod > 14 {
			t.Fatalf("period %d out of [1,14] for input (%d,%d)", gotPeriod, cycle, period)
		}
		if cap := MaxPeriodLengthForCycle(gotCycle); gotPeriod > cap {
			t.Fatalf("period %d exceeds per-cycle cap %d (cycle %d)", gotPeriod, cap, gotCycle)
		}
		c2, p2 := SanitizeOnboardingCycleAndPeriod(gotCycle, gotPeriod)
		if c2 != gotCycle || p2 != gotPeriod {
			t.Fatalf("not idempotent: (%d,%d) -> (%d,%d)", gotCycle, gotPeriod, c2, p2)
		}
	})
}
