package services

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/crypto/bcrypt"
)

// mintLongPasswordHashAtCost builds the stored form of a long password at a
// chosen cost, so tests stay cheap and can stand for a hash made below today's.
func mintLongPasswordHashAtCost(t *testing.T, password string, cost int) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword(longPasswordDigest(password), cost)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	return longPasswordHashMarker + string(hash)
}

// ASVS V6.2.9: 64 characters are accepted whatever they are, on every path that
// sets a password, and the password signs in afterwards.
func TestASVS_V6_2_9_SixtyFourCharactersOfAnyAlphabetWorkOnEveryPath(t *testing.T) {
	const email = "owner@example.com"
	const current = "CurrentPass9x"
	currentHash := mintBcryptHashAtCost(t, current, bcrypt.MinCost)
	cyrillic := strings.Repeat("жирафлун", 8)
	emoji := strings.Repeat("🦒🌙🍋🪁", 16)
	for _, password := range []string{cyrillic, emoji} {
		if runes := len([]rune(password)); runes != 64 || len(password) <= bcryptInputLimit {
			t.Fatalf("test setup: %d characters / %d bytes, want 64 and more than %d", runes, len(password), bcryptInputLimit)
		}
	}

	paths := []struct {
		name string
		set  func(t *testing.T, password string) (string, error)
	}{
		{"sign-up", func(t *testing.T, password string) (string, error) {
			user, _, err := NewAuthService(&stubAuthUserRepo{}).RegisterOwner(context.Background(), email, password, password, time.Now())
			return user.PasswordHash, err
		}},
		{"recovery reset", func(t *testing.T, password string) (string, error) {
			repo := &stubAuthUserRepo{}
			user := &models.User{ID: 7, PasswordHash: currentHash, AuthSessionVersion: 1}
			_, err := NewAuthService(repo).ResetPasswordAndRotateRecoveryCodeCAS(context.Background(), user, currentHash, password, false, noopRecoveryCodeDelivery)
			return repo.updatedPasswordHash, err
		}},
		{"forced reset keeping the recovery code", func(t *testing.T, password string) (string, error) {
			repo := &stubAuthUserRepo{user: models.User{ID: 7, PasswordHash: currentHash, AuthSessionVersion: 1}}
			user := repo.user
			err := NewAuthService(repo).ResetPasswordKeepRecoveryCodeCAS(context.Background(), &user, currentHash, password, noopRecoveryCodeDelivery)
			return user.PasswordHash, err
		}},
		{"operator reset", func(t *testing.T, password string) (string, error) {
			repo := &stubAuthUserRepo{findByIDOptionalFound: true, findByIDOptionalUser: models.User{ID: 7, Email: email}}
			err := NewAuthService(repo).ForceResetPasswordByID(context.Background(), 7, password, false)
			return repo.updatedPasswordHash, err
		}},
		{"password change", func(t *testing.T, password string) (string, error) {
			user := &models.User{ID: 7, Email: email, LocalAuthEnabled: true, PasswordHash: currentHash, AuthSessionVersion: 1}
			attempt := ReauthAttempt{ClientKey: "192.0.2.1", UserID: 7, Now: time.Now()}
			err := NewSettingsService(&stubSettingsUserRepo{}).ChangePassword(context.Background(), attempt, user, current, password, password)
			return user.PasswordHash, err
		}},
		{"local password enrollment", func(t *testing.T, password string) (string, error) {
			return NewSettingsService(nil).PrepareLocalPasswordHash(&models.User{ID: 7, Email: email}, password, password)
		}},
	}
	for name, password := range map[string]string{"Cyrillic": cyrillic, "emoji": emoji} {
		for _, path := range paths {
			t.Run(path.name+"/"+name, func(t *testing.T) {
				hash, err := path.set(t, password)
				if err != nil {
					t.Fatalf("a 64-character password was refused: %v", err)
				}
				service := NewAuthService(&stubAuthUserRepo{emailMatches: []models.User{
					{ID: 7, Email: email, PasswordHash: hash, LocalAuthEnabled: true, Role: models.RoleOwner},
				}})
				if _, err := service.AuthenticateCredentials(context.Background(), email, password); err != nil {
					t.Fatalf("the password does not sign in: %v", err)
				}
				runes := []rune(password)
				runes[len(runes)-1] = 'x'
				if _, err := service.AuthenticateCredentials(context.Background(), email, string(runes)); err == nil {
					t.Fatal("a password that differs only in its last character signed in")
				}
			})
		}
	}
}

// A password bcrypt can read in full keeps the plain form earlier releases read;
// only a longer one gets the marked form.
func TestHashPasswordMarksOnlyPasswordsBcryptCannotReadInFull(t *testing.T) {
	atLimit := strings.Repeat("a", bcryptInputLimit)
	plain, err := hashPassword(atLimit)
	if err != nil {
		t.Fatal(err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(plain), []byte(atLimit)); err != nil {
		t.Fatalf("a 72-byte password must stay a plain bcrypt hash of itself: %v", err)
	}

	long, err := hashPassword(atLimit + "b")
	if err != nil {
		t.Fatal(err)
	}
	inner, marked := strings.CutPrefix(long, longPasswordHashMarker)
	if !marked {
		t.Fatalf("a 73-byte password must carry the marker, got %q", long)
	}
	if cost := mustBcryptCost(t, inner); cost != passwordHashCost {
		t.Fatalf("long password hashed at cost %d, want %d", cost, passwordHashCost)
	}
	// Releases before the marker hand the whole value to bcrypt: they refuse it
	// rather than match something else.
	if err := bcrypt.CompareHashAndPassword([]byte(long), []byte(atLimit+"b")); err == nil {
		t.Fatal("a marked hash must not verify as plain bcrypt")
	}
}

// The stored value is a contract: a change to the marker, the label or the
// digest would end every long password already set.
func TestComparePasswordHashOpensAGoldenLongPasswordHash(t *testing.T) {
	password := strings.Repeat("жирафлун", 8)
	// openssl dgst -sha256 -hmac ovumcy.password.long.v1 -binary | base64, unpadded.
	const wantDigest = "2yMZuKdtnezWJDQuZP1EXNlnktM9EqG2OV2cMJtdwU0"
	if got := string(longPasswordDigest(password)); got != wantDigest {
		t.Fatalf("digest = %q, want %q", got, wantDigest)
	}
	stored := "$ovumcy-hmac-sha256$v=1" + mintBcryptHashAtCost(t, wantDigest, bcrypt.MinCost)
	if err := comparePasswordHash(stored, password); err != nil {
		t.Fatalf("the golden long password no longer verifies: %v", err)
	}
	// The digest is not a password: whoever reads it signs in with nothing.
	if err := comparePasswordHash(stored, wantDigest); err == nil {
		t.Fatal("the digest itself was accepted as the password")
	}
}

func TestComparePasswordHashRefusesACandidatePastTheMaximum(t *testing.T) {
	oversized := strings.Repeat("a", maxStoredPasswordBytes+1)
	if err := comparePasswordHash(mintLongPasswordHashAtCost(t, oversized, bcrypt.MinCost), oversized); err == nil {
		t.Fatal("a candidate no policy-accepted password can equal was accepted")
	}
	if hash, err := hashPassword(oversized); !errors.Is(err, ErrPasswordTooLong) || hash != "" {
		t.Fatalf("hashPassword stored a password that never verifies: %q, %v", hash, err)
	}
	atMaximum := strings.Repeat("🦒", maxPasswordRunes)
	if err := comparePasswordHash(mintLongPasswordHashAtCost(t, atMaximum, bcrypt.MinCost), atMaximum); err != nil {
		t.Fatalf("a password at the maximum must verify: %v", err)
	}
}

// The timing equalizers and the plain-hash compare hand bcrypt a long candidate
// as typed, while a long-password hash is compared with a 43-byte digest. The
// two cost the same only while bcrypt's compare reads 72 bytes and runs in
// full. A library release that refused the longer input, as
// GenerateFromPassword does, would answer an unknown address at once and an
// account with a long password after a whole bcrypt run.
func TestBcryptCompareRunsInFullOnACandidateItTruncates(t *testing.T) {
	readInFull := strings.Repeat("a", bcryptInputLimit)
	hash := []byte(mintBcryptHashAtCost(t, readInFull, bcrypt.MinCost))
	for _, extra := range []int{1, maxStoredPasswordBytes - bcryptInputLimit} {
		// Only a compare that computed the hash can find the first 72 bytes equal.
		if err := authTimingEqualizerCompare(hash, []byte(readInFull+strings.Repeat("b", extra))); err != nil {
			t.Fatalf("bcrypt no longer runs in full on %d bytes: %v; give the equalizers the operand comparePasswordHash uses", bcryptInputLimit+extra, err)
		}
	}
}

// A long password's hash below today's cost is raised on sign-in and stays a
// long-password hash; its rejection pays the same top-up as a plain hash.
func TestLongPasswordHashBelowTheCostIsRaisedAndToppedUp(t *testing.T) {
	password := strings.Repeat("жирафлун", 8)
	stored := mintLongPasswordHashAtCost(t, password, bcrypt.MinCost)
	repo := &stubAuthUserRepo{emailMatches: []models.User{
		{ID: 7, Email: "owner@example.com", PasswordHash: stored, LocalAuthEnabled: true, Role: models.RoleOwner},
	}}
	if _, err := NewAuthService(repo).AuthenticateCredentials(context.Background(), "owner@example.com", password); err != nil {
		t.Fatal(err)
	}
	if repo.upgradeHashCalls != 1 || repo.upgradeHashOld != stored {
		t.Fatalf("expected one upgrade of the stored hash, got %d", repo.upgradeHashCalls)
	}
	if cost, err := passwordHashStoredCost(repo.upgradeHashNew); err != nil || cost != passwordHashCost {
		t.Fatalf("upgraded cost = %d, %v; want %d", cost, err, passwordHashCost)
	}
	if err := comparePasswordHash(repo.upgradeHashNew, password); err != nil {
		t.Fatalf("the upgraded hash does not verify: %v", err)
	}

	ledger := &bcryptWorkLedger{}
	withTopUpCompareLedger(t, ledger)
	topUpAuthCredentialsTiming(mintBcryptHashAtCost(t, "StrongPass1", bcrypt.MinCost), "wrong")
	plain := ledger.drain()
	topUpAuthCredentialsTiming(stored, "wrong")
	if long := ledger.drain(); plain == 0 || long != plain {
		t.Fatalf("top-up spent %d units for a long-password hash, %d for a plain one", long, plain)
	}
}
