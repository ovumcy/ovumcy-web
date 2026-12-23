package api

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// threeGroupRecoveryCode is the shape printed before codes grew to seven
// groups. Nothing mints it any more, so the fixture is written out.
const threeGroupRecoveryCode = "OVUM-ABCD-2345-EFGH"

func mustSetThreeGroupRecoveryCode(t *testing.T, database *gorm.DB, userID uint) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(threeGroupRecoveryCode), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash recovery code: %v", err)
	}
	if err := database.Model(&models.User{}).Where("id = ?", userID).Update("recovery_code_hash", string(hash)).Error; err != nil {
		t.Fatalf("update recovery hash: %v", err)
	}
}

// ASVS V11.5.1: a code already printed keeps working until it is used: it turns
// two-factor sign-in off and recovers the account, and each use spends it.
func TestASVS_V11_5_1_AThreeGroupCodeStillRedeemsAndIsSpent(t *testing.T) {
	t.Run("turns two-factor off", func(t *testing.T) {
		ctx := newTOTPSettingsContext(t, "three-group-disable@example.com")
		mustSetThreeGroupRecoveryCode(t, ctx.database, ctx.user.ID)
		enableTOTPForSettingsTest(t, &ctx)

		resp := sendDisableTOTPWithCode(t, ctx, "StrongPass1", "ovum abcd 2345 efgh")
		assertDisableTOTPSucceeded(t, ctx, resp, "password and a three-group recovery code")
		if storedRecoveryCodeHash(t, ctx) != "" {
			t.Fatal("the three-group code that confirmed the disable is still stored")
		}
	})

	t.Run("recovers the account", func(t *testing.T) {
		app, database := newOnboardingTestApp(t)
		user := createOnboardingTestUser(t, database, "three-group-reset@example.com", "StrongPass1", true)
		mustSetThreeGroupRecoveryCode(t, database, user.ID)
		resetCookieValue := requestResetCookieByRecoveryCode(t, app, resetPasswordCookieName, user.Email, threeGroupRecoveryCode, "StrongPass1")

		request := httptest.NewRequest(http.MethodPost, "/api/v1/password-resets/redeem", strings.NewReader(url.Values{
			"password":         {"EvenStronger2"},
			"confirm_password": {"EvenStronger2"},
		}.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Cookie", resetPasswordCookieName+"="+resetCookieValue)
		response, err := app.Test(request, testConfigNoTimeout)
		if err != nil {
			t.Fatalf("redeem request failed: %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		if location := response.Header.Get("Location"); location != "/recovery-code" {
			t.Fatalf("expected redirect /recovery-code, got %d %q", response.StatusCode, location)
		}

		stored := reloadUserForTest(t, database, user.ID).RecoveryCodeHash
		if stored == "" || bcrypt.CompareHashAndPassword([]byte(stored), []byte(threeGroupRecoveryCode)) == nil {
			t.Fatal("the three-group code that recovered the account was not replaced")
		}
	})
}

// ASVS V16.2.5, V11.5.1: neither length reaches a log line when its groups are
// typed with spaces, whole or in part, and ordinary text around it survives.
func TestASVS_V16_2_5_ARecoveryCodeTypedWithSpacesIsRedactedFromLogs(t *testing.T) {
	minted, err := services.GenerateRecoveryCode()
	if err != nil {
		t.Fatalf("GenerateRecoveryCode: %v", err)
	}
	for _, code := range []string{minted, threeGroupRecoveryCode} {
		body := strings.TrimPrefix(code, "OVUM-")
		half := strings.LastIndex(body[:len(body)/2+1], "-")
		for name, spelling := range map[string]string{
			"spaces":                 strings.ReplaceAll(code, "-", " "),
			"lowercase":              strings.ToLower(strings.ReplaceAll(code, "-", " ")),
			"space on each side":     strings.ReplaceAll(code, "-", " - "),
			"two spaces and a tab":   strings.ReplaceAll(code, "-", "  \t"),
			"space after the prefix": "OVUM " + body,
			"prefix, then unbroken":  "OVUM " + strings.ReplaceAll(body, "-", ""),
			"one space inside":       "OVUM-" + body[:half] + " " + body[half+1:],
			"one space at the end":   code[:len(code)-5] + " " + code[len(code)-4:],
			"glued to a word":        "code=xOVUM " + body,
		} {
			got := SafeLogError(errors.New("rejected value " + spelling + " / refused"))
			for _, group := range strings.Split(body, "-") {
				if strings.Contains(strings.ToUpper(got), group) {
					t.Errorf("%s: SafeLogError left %q of %q in %q", name, group, spelling, got)
				}
			}
			if !strings.HasPrefix(got, "rejected value ") || !strings.HasSuffix(got, " / refused") {
				t.Errorf("%s: SafeLogError took the text around the code: %q", name, got)
			}
		}
	}
	for _, message := range []string{
		"ovum release estimate unavailable",
		"no ovum row for 2026-07-26, status 503",
	} {
		if got := SafeLogError(errors.New(message)); got != message {
			t.Errorf("SafeLogError(%q) = %q, want it unchanged", message, got)
		}
	}
}

// ASVS V11.5.1: neither length reaches a log line, in any spelling the input
// normalizer accepts without spaces.
func TestASVS_V11_5_1_BothRecoveryCodeLengthsAreRedactedFromLogs(t *testing.T) {
	minted, err := services.GenerateRecoveryCode()
	if err != nil {
		t.Fatalf("GenerateRecoveryCode: %v", err)
	}
	for _, code := range []string{minted, threeGroupRecoveryCode} {
		for _, spelling := range []string{code, strings.ReplaceAll(code, "-", ""), strings.ToLower(code), strings.Replace(code, "-", "", 1)} {
			got := SafeLogError(errors.New("rejected value " + spelling + " here"))
			if got != "rejected value :code here" && got != "rejected value :token here" {
				t.Fatalf("SafeLogError left part of %q in %q", spelling, got)
			}
		}
	}
}

var (
	templateActionPattern = regexp.MustCompile(`\{\{.*?\}\}`)
	templateInputPattern  = regexp.MustCompile(`(?s)<input\b[^>]*>`)
	codeFieldNamePattern  = regexp.MustCompile(`\sname="(code|recovery_code)"`)
	maxLengthPattern      = regexp.MustCompile(`\smaxlength="([0-9]+)"`)
)

// ASVS V11.5.1: every template field that takes a code either takes six digits
// only or holds a whole recovery code typed with a space on each side of every
// dash.
func TestASVS_V11_5_1_CodeFieldsHoldAFullRecoveryCode(t *testing.T) {
	minted, err := services.GenerateRecoveryCode()
	if err != nil {
		t.Fatalf("GenerateRecoveryCode: %v", err)
	}
	needed := len(minted) + 2*strings.Count(minted, "-")

	templates := os.DirFS("../templates")
	recoveryFields := 0
	err = fs.WalkDir(templates, ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		source, err := fs.ReadFile(templates, path)
		if err != nil {
			return err
		}
		markup := templateActionPattern.ReplaceAllString(string(source), "")
		for _, input := range templateInputPattern.FindAllString(markup, -1) {
			if !codeFieldNamePattern.MatchString(input) {
				continue
			}
			for _, match := range maxLengthPattern.FindAllStringSubmatch(input, -1) {
				limit, err := strconv.Atoi(match[1])
				if err != nil {
					return err
				}
				if limit == 6 && strings.Contains(input, `inputmode="numeric"`) {
					continue
				}
				recoveryFields++
				if limit < needed {
					t.Errorf("%s: maxlength=%d cuts a recovery code, which needs %d: %s", path, limit, needed, input)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk templates: %v", err)
	}
	if recoveryFields == 0 {
		t.Fatal("no code field with a length limit was found: the scan reads nothing")
	}
}
