package services

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/i18n"
)

// ASVS V6.2.1 / V6.2.5: length is the only way to be weak.
func TestValidatePasswordStrength_RejectsWeakPasswords(t *testing.T) {
	testCases := []string{
		"Short1",
		"1234567",
		"",
	}

	for _, password := range testCases {
		if err := ValidatePasswordStrength(password, ""); !errors.Is(err, ErrWeakPassword) {
			t.Fatalf("expected ErrWeakPassword for %q, got %v", password, err)
		}
	}
}

func TestValidatePasswordStrength_AcceptsStrongPassword(t *testing.T) {
	if err := ValidatePasswordStrength("StrongPass1", ""); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
}

// TestValidatePasswordStrength_EnforcesBcryptByteLimit pins the 72-byte
// maximum: bcrypt rejects longer inputs, so the policy must catch them as a
// stable validation error before hashing. The boundary is bytes, not code
// points — a multi-byte passphrase can exceed it with far fewer characters.
func TestValidatePasswordStrength_EnforcesBcryptByteLimit(t *testing.T) {
	atLimit := "Aa1" + strings.Repeat("x", maxPasswordBytes-3)
	if len(atLimit) != maxPasswordBytes {
		t.Fatalf("test setup: at-limit password is %d bytes, want %d", len(atLimit), maxPasswordBytes)
	}
	if err := ValidatePasswordStrength(atLimit, ""); err != nil {
		t.Fatalf("expected exactly-%d-byte password to pass, got %v", maxPasswordBytes, err)
	}

	overLimit := atLimit + "x"
	if err := ValidatePasswordStrength(overLimit, ""); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("expected ErrPasswordTooLong for %d-byte password, got %v", len(overLimit), err)
	}

	// 35 two-byte Cyrillic runes + ASCII classes = 38 runes but 73 bytes.
	multibyte := "Aa1" + strings.Repeat("ф", 35)
	if got := len(multibyte); got <= maxPasswordBytes {
		t.Fatalf("test setup: multibyte password is %d bytes, want > %d", got, maxPasswordBytes)
	}
	if err := ValidatePasswordStrength(multibyte, ""); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("expected ErrPasswordTooLong for multibyte over-limit password, got %v", err)
	}
}

// passwordLengthCopyKeys are the three owner-facing strings that describe the
// length rule: the resting hint under the field, and the two refusals the split
// produced.
var passwordLengthCopyKeys = []string{
	"auth.password_requirements",
	"auth.error.weak_password",
	"auth.error.password_too_long",
}

// passwordCountsAsSeveralQualifiers names, per locale, the clause carrying the
// one fact that makes a character-stated limit honest: a letter outside the
// Latin alphabet consumes more than one character's worth of the budget.
//
// The invariant it enforces is a CLASS, not a sentence — no owner-facing
// message may state a bare character maximum. So the clause is required of any
// of the three strings that names the maximum, whichever of them that turns out
// to be, rather than of one nominated key. That way moving the number between
// the hint and an error cannot slip the qualifier off it.
var passwordCountsAsSeveralQualifiers = map[string]string{
	i18n.LangEN: "count as several",
	i18n.LangRU: "считаются за несколько",
	i18n.LangDE: "zählen mehrfach",
	i18n.LangES: "cuentan varias veces",
	i18n.LangFR: "comptent plusieurs fois",
	i18n.LangIT: "contano più volte",
	i18n.LangDA: "tæller som flere tegn",
	i18n.LangMS: "dikira sebagai beberapa",
}

// overLimitCyrillicPassphrase is the owner's case throughout this file: 37
// characters — nowhere near any maximum the copy could state — but 73 bytes,
// and carrying an uppercase letter, a lowercase letter and a digit, so length
// is the ONLY rule it breaks.
func overLimitCyrillicPassphrase(t *testing.T) string {
	t.Helper()

	passphrase := "Пароль1" + strings.Repeat("ы", 30)
	if runes := len([]rune(passphrase)); runes > maxPasswordBytes {
		t.Fatalf("test setup: passphrase is %d runes, want no more than the %d a character-based reading of the copy would allow", runes, maxPasswordBytes)
	}
	if bytes := len(passphrase); bytes <= maxPasswordBytes {
		t.Fatalf("test setup: passphrase is %d bytes, want > %d", bytes, maxPasswordBytes)
	}
	return passphrase
}

// TestValidatePasswordStrengthDistinguishesTooLongFromWeak is the case that
// read as false to the owner: a passphrase that satisfies every composition
// rule and breaks only the byte limit was refused as "weak", under a message
// reciting requirements it already met. Length now has its own sentinel, and
// the two must not be aliases — a caller switching on ErrPasswordTooLong has to
// be able to miss ErrWeakPassword and vice versa.
func TestValidatePasswordStrengthDistinguishesTooLongFromWeak(t *testing.T) {
	if errors.Is(ErrPasswordTooLong, ErrWeakPassword) || errors.Is(ErrWeakPassword, ErrPasswordTooLong) {
		t.Fatal("ErrPasswordTooLong and ErrWeakPassword must stay distinct sentinels, or every caller's switch collapses back into one message")
	}

	atLimit := "Aa1" + strings.Repeat("x", maxPasswordBytes-3)
	if len(atLimit) != maxPasswordBytes || len([]rune(atLimit)) != maxPasswordBytes {
		t.Fatalf("test setup: Latin password is %d bytes / %d runes, want %d of each", len(atLimit), len([]rune(atLimit)), maxPasswordBytes)
	}
	if err := ValidatePasswordStrength(atLimit, ""); err != nil {
		t.Fatalf("expected a %d-byte Latin password to be accepted, got %v", maxPasswordBytes, err)
	}
	if err := ValidatePasswordStrength(atLimit+"x", ""); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("expected ErrPasswordTooLong for a %d-byte Latin password, got %v", maxPasswordBytes+1, err)
	}

	cyrillic := overLimitCyrillicPassphrase(t)
	if err := ValidatePasswordStrength(cyrillic, ""); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("expected ErrPasswordTooLong for a %d-character / %d-byte Cyrillic passphrase, got %v", len([]rune(cyrillic)), len(cyrillic), err)
	}

	// The length failures keep the weak sentinel, so the split did not
	// simply rename one error into the other.
	for _, weak := range []string{"Short1", "1234567", "Ab1"} {
		if err := ValidatePasswordStrength(weak, ""); !errors.Is(err, ErrWeakPassword) {
			t.Errorf("expected ErrWeakPassword for %q, got %v", weak, err)
		}
	}
}

// TestValidatePasswordStrengthReportsOneRefusalByPrecedence pins the
// precedence documented on ValidatePasswordStrength for a password that breaks
// more than one rule: too long beats the context word, because shortening is
// required either way, and a listed password is reported as listed even when it
// also holds a context word.
func TestValidatePasswordStrengthReportsOneRefusalByPrecedence(t *testing.T) {
	overLong := productContextWord + strings.Repeat("x", maxPasswordBytes)
	if err := ValidatePasswordStrength(overLong, ""); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("expected ErrPasswordTooLong to win over the context word, got %v", err)
	}

	const listedWithContextWord = "ovumcy123"
	if !isCommonPassword(listedWithContextWord) || !passwordContainsContextWord(listedWithContextWord, "") {
		t.Fatalf("test setup: %q must be both listed and hold a context word", listedWithContextWord)
	}
	err := ValidatePasswordStrength(listedWithContextWord, "")
	if !errors.Is(err, ErrPasswordTooCommon) || errors.Is(err, ErrPasswordContextWord) {
		t.Fatalf("expected the common-password refusal to win over the context word, got %v", err)
	}
}

// ASVS V6.2.4: every entry of the curated list the denylist replaced stays
// refused, so a list refresh cannot quietly accept a guess that was blocked.
// The list is written out in full; entries holding the product name may be
// refused by the context word instead, which reads the same to a caller.
func TestASVS_V6_2_4_PreviouslyCuratedPasswordsStayRefused(t *testing.T) {
	curated := strings.Fields(`
password1 password12 password123 password1234 password12345 password123456 password01 password2 password3 password7 password9 password99 password2024 password2025 password2026
passw0rd p4ssw0rd p@ssw0rd1 passw0rd1 pa55w0rd pa55word1 password1! password123!
qwerty12 qwerty123 qwerty1234 qwerty12345 qwerty123456 qwertyui1 qwerty01 qwerty11 1qaz2wsx qazwsx123 1q2w3e4r 1q2w3e4r5t 1q2w3e4r5t6y q1w2e3r4 q1w2e3r4t5 zaq12wsx asdfgh123 asdf1234 zxcvbn123 zxcvbnm1
abc12345 abcd1234 abcde12345 abc123456 abcdef123 a1b2c3d4 aa123456 aa12345678 abc123abc
welcome1 welcome12 welcome123 welcome2024 welcome2025 welcome2026
iloveyou1 iloveyou2 iloveyou12 iloveyou123 loveyou123
admin123 admin1234 admin12345 administrator1 root1234 changeme1 changeme123 letmein1 letmein12 letmein123 default123 temp1234 test1234 test12345 testing123 secret123 master123 login123 user1234 guest123
monkey123 dragon123 football1 football12 football123 baseball1 baseball123 basketball1 soccer123 hockey123 superman1 superman123 batman123 pokemon123 starwars1 princess1 princess123 sunshine1 sunshine123 shadow123 michael1 jessica1 jennifer1 charlie123 freedom1 whatever1 trustno1 master12 summer2024 summer2025 summer2026 winter2024 winter2025 winter2026 spring2025 autumn2025 football2025 january2025 december2025
hello123 hello1234 hellokitty1 flower123 cookie123 chocolate1 butterfly1 lovely123 angel123 baby1234 mother123 family123 friends1
computer1 internet1 samsung123 google123 facebook1 apple123 microsoft1 linux123 ubuntu123
qwertyuiop1 asdfghjkl1 zxcvbnm123 mypassword1 newpassword1 mypass123 pass1234 pass12345 passpass1
ovumcy123 ovumcy2025 ovumcy2026 period123 cycle1234
`)
	if len(curated) != 158 {
		t.Fatalf("test setup: the curated list holds %d entries, want 158", len(curated))
	}
	for _, entry := range curated {
		// As listed, and capitalised the way the old composition rule forced.
		for _, password := range []string{entry, strings.ToUpper(entry[:1]) + entry[1:]} {
			if err := ValidatePasswordStrength(password, ""); !errors.Is(err, ErrPasswordTooCommon) {
				t.Errorf("ValidatePasswordStrength(%q) = %v, want ErrPasswordTooCommon", password, err)
			}
		}
	}
}

// ASVS V6.2.1 V6.2.4: padding at either end does not make a short password long
// enough, nor hide a listed one, whichever invisible character it is made of.
func TestASVS_V6_2_1_PaddingDoesNotReachTheMinimum(t *testing.T) {
	for name, pad := range map[string]string{
		"space":                 " ",
		"tab":                   "\t",
		"NUL":                   "\x00",
		"zero-width space":      "\u200b",
		"byte-order mark":       "\ufeff",
		"soft hyphen":           "\u00ad",
		"Hangul filler":         "\u3164",
		"variation selector":    "\ufe0f",
		"braille blank":         "\u2800",
		"space then zero-width": " \u200b",
	} {
		for _, short := range []string{
			strings.Repeat(pad, minPasswordRunes) + "abcdefg",
			"abcdefg" + strings.Repeat(pad, minPasswordRunes),
			pad + "123456" + pad,
		} {
			if err := ValidatePasswordStrength(short, ""); !errors.Is(err, ErrWeakPassword) {
				t.Errorf("%s: ValidatePasswordStrength(%q) = %v, want ErrWeakPassword", name, short, err)
			}
		}
		if err := ValidatePasswordStrength(pad+"password123"+pad, ""); !errors.Is(err, ErrPasswordTooCommon) {
			t.Errorf("%s: a padded listed password = %v, want ErrPasswordTooCommon", name, err)
		}
		if err := ValidatePasswordStrength(pad+"zebra-lamp"+pad, ""); err != nil {
			t.Errorf("%s: a password long enough without its padding was refused: %v", name, err)
		}
	}
}

// ASVS V6.2.4: a password with no visible character is refused, whichever
// whitespace or invisible characters it is made of. Whitespace around or between
// other characters stays part of a password judged as typed.
func TestASVS_V6_2_4_BlankPasswordIsRefused(t *testing.T) {
	for name, blank := range map[string]string{
		"spaces":            strings.Repeat(" ", minPasswordRunes),
		"tabs":              strings.Repeat("\t", minPasswordRunes),
		"no-break spaces":   strings.Repeat("\u00a0", minPasswordRunes),
		"ideographic space": strings.Repeat("\u3000", minPasswordRunes),
		"mixed":             " \t\r\n\u2003\u2028\u0085\v\f",
		"zero-width spaces": strings.Repeat("\u200b", minPasswordRunes),
		"NUL bytes":         strings.Repeat("\x00", minPasswordRunes),
		"braille blanks":    strings.Repeat("\u2800", minPasswordRunes),
	} {
		if err := ValidatePasswordStrength(blank, ""); !errors.Is(err, ErrPasswordTooCommon) {
			t.Errorf("%s: ValidatePasswordStrength(%q) = %v, want ErrPasswordTooCommon", name, blank, err)
		}
	}
	if err := ValidatePasswordStrength("  abc    d ", ""); err != nil {
		t.Fatalf("a password with spaces around other characters was refused: %v", err)
	}
}

// TestPasswordLengthCopySeparatesTooLongFromWeakAndNeverStatesABareMaximum is
// the copy half of the split, and it enforces a class rather than three
// sentences:
//
//   - Whichever owner-facing string names the maximum must carry the
//     "counts as several" qualifier. A bare character maximum is the original
//     defect — a 37-character passphrase refused by a message promising 72.
//   - The weak-password message must not name the maximum at all. Reciting the
//     length rule inside the composition error is what forced both messages to
//     be long enough to push the submit button off a 375px screen.
//   - The too-long message must carry the qualifier, since it is the one place
//     the owner learns why a short-looking passphrase was refused.
//
// The branch behaviour asserted at the top is unchanged by the copy: the same
// passphrase was refused before the split and is refused after it. What changed
// is which of the two messages it now gets.
func TestPasswordLengthCopySeparatesTooLongFromWeakAndNeverStatesABareMaximum(t *testing.T) {
	cyrillic := overLimitCyrillicPassphrase(t)
	if err := ValidatePasswordStrength(cyrillic, ""); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("expected ErrPasswordTooLong for the %d-character passphrase this copy is about, got %v", len([]rune(cyrillic)), err)
	}

	tooLongKey := AuthErrorTranslationKey(ErrPasswordTooLong.Error())
	if tooLongKey != "auth.error.password_too_long" {
		t.Fatalf("AuthErrorTranslationKey(%q) = %q, want auth.error.password_too_long", ErrPasswordTooLong.Error(), tooLongKey)
	}
	weakKey := AuthErrorTranslationKey(ErrWeakPassword.Error())
	if weakKey != "auth.error.weak_password" {
		t.Fatalf("AuthErrorTranslationKey(%q) = %q, want auth.error.weak_password", ErrWeakPassword.Error(), weakKey)
	}

	manager, err := i18n.NewManager(i18n.LangEN)
	if err != nil {
		t.Fatalf("init i18n manager: %v", err)
	}
	languages := manager.SupportedLanguages()
	if len(languages) != len(passwordCountsAsSeveralQualifiers) {
		t.Fatalf("passwordCountsAsSeveralQualifiers covers %d languages, the manager reports %d: %v", len(passwordCountsAsSeveralQualifiers), len(languages), languages)
	}

	maximum := strconv.Itoa(maxPasswordBytes)
	for _, language := range languages {
		qualifier, ok := passwordCountsAsSeveralQualifiers[language]
		if !ok {
			t.Errorf("locale %q has no expected qualifier: add one when adding the language", language)
			continue
		}

		messages := manager.Messages(language)
		for _, copyKey := range passwordLengthCopyKeys {
			sentence, ok := messages[copyKey]
			if !ok || sentence == "" {
				t.Errorf("locale %q has no entry for %q", language, copyKey)
				continue
			}
			if strings.Contains(sentence, maximum) && !strings.Contains(sentence, qualifier) {
				t.Errorf("locale %q, key %q: %q names the maximum %s without the qualifier %q — a %d-character passphrase is refused by a %d-byte cap, so a bare character maximum is false for it",
					language, copyKey, sentence, maximum, qualifier, len([]rune(cyrillic)), maxPasswordBytes)
			}
		}

		if sentence := messages[weakKey]; strings.Contains(sentence, maximum) {
			t.Errorf("locale %q, key %q: %q still names the maximum — the length rule belongs to %q now, and reciting it here is what made both messages too long to fit a phone screen",
				language, weakKey, sentence, tooLongKey)
		}
		if sentence := messages[tooLongKey]; !strings.Contains(sentence, qualifier) {
			t.Errorf("locale %q, key %q: %q must carry the qualifier %q — it is the only place the owner learns why a short-looking passphrase was refused",
				language, tooLongKey, sentence, qualifier)
		}
	}
}

// TestIsChangePasswordErrorMessageCoversTheTooLongRefusal guards the half of
// the threading that fails by MISPLACEMENT rather than by absence: an
// unrecognised change-password key still renders its copy, but as a general
// settings error rather than one attached to the form the owner just submitted.
func TestIsChangePasswordErrorMessageCoversTheTooLongRefusal(t *testing.T) {
	if !IsChangePasswordErrorMessage(SettingsPasswordChangeKeyPasswordTooLong) {
		t.Fatal("the too-long key must route to the change-password form, not to the general settings error slot")
	}
	if got := ClassifySettingsErrorSource(SettingsPasswordChangeKeyPasswordTooLong); got != SettingsErrorTargetChangePassword {
		t.Fatalf("ClassifySettingsErrorSource(too long) = %q, want %q", got, SettingsErrorTargetChangePassword)
	}
}

// TestValidatePasswordStrengthRefusesCommonPasswords pins OVW-012: a password
// that meets the composition rule but heads every breach corpus is refused,
// case-insensitively, with its own sentinel rather than the weak one, whose
// copy recites rules the password already meets.
func TestValidatePasswordStrengthRefusesCommonPasswords(t *testing.T) {
	for _, password := range []string{"Password1", "PassWord123", "Qwerty123", "Welcome1", "pASSw0rd", "  password123  "} {
		err := ValidatePasswordStrength(password, "")
		if !errors.Is(err, ErrPasswordTooCommon) {
			t.Fatalf("ValidatePasswordStrength(%q) = %v, want ErrPasswordTooCommon", password, err)
		}
		if errors.Is(err, ErrWeakPassword) {
			t.Fatalf("ValidatePasswordStrength(%q): the common-password refusal must not read as the composition one", password)
		}
	}
	for _, password := range []string{"StrongPass1", "Password1Garden", "Tulip7Harbor"} {
		if err := ValidatePasswordStrength(password, ""); err != nil {
			t.Fatalf("ValidatePasswordStrength(%q) = %v, want nil", password, err)
		}
	}
	// A short entry keeps the weak refusal: the length it breaks is the
	// actionable fact.
	if err := ValidatePasswordStrength("passwor", ""); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("ValidatePasswordStrength(passwor) = %v, want ErrWeakPassword", err)
	}
}

// ASVS V6.2.5 V6.2.4: no composition rule — an all-lowercase and an
// all-digit password of eight characters that is on no list is accepted — and
// the embedded list holds at least 3000 entries, each at least 8 characters.
func TestASVS_V6_2_5_NoCompositionRuleAndLargeDenylist(t *testing.T) {
	for _, password := range []string{"zebra-lamp-orbit", "alllowercase", "ALLUPPERCASE", "49182736", "пароль-для-лампы"} {
		if err := ValidatePasswordStrength(password, ""); err != nil {
			t.Fatalf("ValidatePasswordStrength(%q) = %v, want nil: the policy has no composition rule", password, err)
		}
	}
	if len(commonPasswords) < 3000 {
		t.Fatalf("the embedded denylist holds %d entries, want at least 3000", len(commonPasswords))
	}
	for _, listed := range []string{"123456789", "iloveyou", "QWERTYUIOP", "  1q2w3e4r5t  "} {
		if err := ValidatePasswordStrength(listed, ""); !errors.Is(err, ErrPasswordTooCommon) {
			t.Fatalf("ValidatePasswordStrength(%q) = %v, want ErrPasswordTooCommon", listed, err)
		}
	}
}

// ASVS V6.2.5: the auth policy doc states the denylist as the code ships it —
// the entry count of the embedded list, its source and licence — and no longer
// states a composition rule, so a list refresh or a rule change cannot leave
// the doc promising the old behaviour.
func TestASVS_V6_2_5_PolicyDocStatesTheDenylistAsShipped(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "security", "auth-policy-and-rate-limits.md"))
	if err != nil {
		t.Fatalf("read the auth policy doc: %v", err)
	}
	doc := string(raw)
	if want := "holds " + strconv.Itoa(len(commonPasswords)) + " entries"; !strings.Contains(doc, want) {
		t.Fatalf("the auth policy doc does not state %q, but the embedded list holds %d entries", want, len(commonPasswords))
	}
	for _, claim := range []string{"ignis-100K", "MIT licence", "No composition rule", "Context words"} {
		if !strings.Contains(doc, claim) {
			t.Fatalf("the auth policy doc does not state %q", claim)
		}
	}
	if strings.Contains(doc, "Required character classes") {
		t.Fatal("the auth policy doc still states a character-class requirement the policy no longer has")
	}
}

// ASVS V6.2.11: a password containing a word specific to the product, the
// account's email (local part or domain label) or the instance host is refused,
// case-insensitively; the refusal reads as the common-password one to callers
// that map only that, and is distinguishable by ErrPasswordContextWord.
func TestASVS_V6_2_11_ContextWordsAreRefused(t *testing.T) {
	ConfigurePasswordPolicyInstanceHost("https://tracker.example.net:8443")
	t.Cleanup(func() { ConfigurePasswordPolicyInstanceHost("") })

	const email = "Jane.Smithson@Mailbox.Example.org"
	for _, password := range []string{
		"my-OVUMCY-secret",
		"xx jane.smithson xx",
		"smithson-is-here!",
		"mailbox-of-the-day",
		"example-purple-lamp",
		"tracker.example.net-ok",
		"Tracker-lamp-purple",
	} {
		err := ValidatePasswordStrength(password, email)
		if !errors.Is(err, ErrPasswordContextWord) || !errors.Is(err, ErrPasswordTooCommon) {
			t.Fatalf("ValidatePasswordStrength(%q) = %v, want a context-word refusal that also reads as too common", password, err)
		}
	}
	if got := ErrPasswordContextWord.Error(); got != "password contains a context word" {
		t.Fatalf("ErrPasswordContextWord.Error() = %q", got)
	}
	// The public suffix, a short local-part run and an unrelated passphrase are
	// not context words; and with no address only the product and host apply.
	for _, password := range []string{"green-org-lantern", "zebra-lamp-orbit-7"} {
		if err := ValidatePasswordStrength(password, email); err != nil {
			t.Fatalf("ValidatePasswordStrength(%q) = %v, want nil", password, err)
		}
	}
	if err := ValidatePasswordStrength("jane.smithson-lamp-zebra", ""); err != nil {
		t.Fatalf("without an address the local part is not a context word, got %v", err)
	}
	if err := ValidatePasswordStrength("a-tracker-here", ""); !errors.Is(err, ErrPasswordContextWord) {
		t.Fatalf("the instance host applies without an address, got %v", err)
	}
	// The context-word refusal must not be reported for the common-password
	// refusal itself, so the two stay distinguishable.
	if err := ValidatePasswordStrength("123456789", email); errors.Is(err, ErrPasswordContextWord) {
		t.Fatalf("a listed password was reported as a context-word refusal: %v", err)
	}
}

// ASVS V6.2.7 V6.2.8: the password is judged exactly as typed — no trimming,
// no truncation: spaces inside it count toward the minimum, and edge whitespace
// counts toward the maximum, since bcrypt gets every byte.
func TestASVS_V6_2_7_PasswordIsJudgedAsTyped(t *testing.T) {
	if err := ValidatePasswordStrength("  abc    d ", ""); err != nil {
		t.Fatalf("an eight-character password with spaces inside was refused: %v", err)
	}
	if err := ValidatePasswordStrength("zebra-lamp"+strings.Repeat(" ", maxPasswordBytes), ""); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("padding past the byte limit must be refused as too long, got %v", err)
	}
	if err := ValidatePasswordStrength("a b c d", ""); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("seven characters including spaces must still be too short, got %v", err)
	}
}

func TestCommonPasswordListIsLowercaseAndReachable(t *testing.T) {
	if len(commonPasswords) == 0 {
		t.Fatal("the common-password list is empty")
	}
	for entry := range commonPasswords {
		if entry != strings.ToLower(entry) {
			t.Fatalf("entry %q is not lowercase, so no input can match it", entry)
		}
		if len([]rune(entry)) < 8 {
			t.Fatalf("entry %q is shorter than the 8-rune floor, so the length rule refuses it first", entry)
		}
	}
}

func TestIsChangePasswordErrorMessageCoversTheTooCommonRefusal(t *testing.T) {
	if !IsChangePasswordErrorMessage(SettingsPasswordChangeKeyPasswordTooCommon) {
		t.Fatal("the too-common key must route to the change-password form, not to the general settings error slot")
	}
}

func TestPasswordTooCommonKeyMapsToItsCopyAndField(t *testing.T) {
	key := authErrorTranslationKeys[SettingsPasswordChangeKeyPasswordTooCommon]
	if key != "auth.error.password_too_common" {
		t.Fatalf("translation key = %q", key)
	}
	if fields := invalidAuthFields[key]; len(fields) != 1 || fields[0] != "password" {
		t.Fatalf("invalid fields = %v, want [password]", fields)
	}
}
