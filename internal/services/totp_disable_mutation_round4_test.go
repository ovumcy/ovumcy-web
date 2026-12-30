package services

import "testing"

// Every digit is a digit of a code, 0 and 9 included, and the characters next to
// them are not.
func TestMR4AnAuthenticatorCodeHoldsAnySixDigits(t *testing.T) {
	for code, want := range map[string]bool{
		"000000": true, "999999": true, "123456": true,
		"12345/": false, "12345:": false, "12345": false, "1234567": false,
	} {
		if got := isSixDigitCode(code); got != want {
			t.Errorf("isSixDigitCode(%q) = %t, want %t", code, got, want)
		}
	}
}
