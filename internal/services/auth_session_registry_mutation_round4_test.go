package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// seedRecordingRegistry keeps the row a session check hands to the registry and
// answers a sign-out with ended.
type seedRecordingRegistry struct {
	*stubSessionRegistryRepo
	seed  models.AuthSession
	ended bool
}

func (repo *seedRecordingRegistry) ResolveAuthSessionRecord(_ context.Context, _ models.AuthSessionIdleLimits, seed models.AuthSession, _ time.Time) (bool, error) {
	repo.seed = seed
	return false, repo.err
}

func (repo *seedRecordingRegistry) RevokeAuthSession(context.Context, uint, int, string, time.Time) (bool, error) {
	return repo.ended, repo.err
}

func newSeedRecordingService() (*AuthService, *seedRecordingRegistry) {
	repo := &seedRecordingRegistry{stubSessionRegistryRepo: &stubSessionRegistryRepo{stubAuthUserRepo: &stubAuthUserRepo{}}}
	return NewAuthService(repo), repo
}

func TestMR4ASessionIsAddressedByTheHashOfItsID(t *testing.T) {
	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := AuthSessionIDHash(" abc "); got != want {
		t.Errorf("hash of a session id = %q, want its SHA-256", got)
	}
	if got := AuthSessionIDHash("  "); got != "" {
		t.Errorf("hash of no session id = %q, want none", got)
	}
}

// A session the registry has not met is registered with its own cookie's times:
// with any others the owner would see a wrong sign-in time, and the row would
// outlive the cookie or end before it.
func TestMR4AnUnregisteredSessionKeepsTheTimesOfItsCookie(t *testing.T) {
	now := time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)
	issued, expires := now.Add(-48*time.Hour), now.Add(72*time.Hour)
	for name, tc := range map[string]struct {
		issued, expires      *jwt.NumericDate
		wantCreated, wantEnd time.Time
	}{
		"both times": {jwt.NewNumericDate(issued), jwt.NewNumericDate(expires), issued, expires},
		"no times":   {nil, nil, now, now.Add(DefaultAuthSessionTTL)},
	} {
		t.Run(name, func(t *testing.T) {
			service, repo := newSeedRecordingService()
			claims := &AuthSessionClaims{UserID: 7, SessionVersion: 1, SessionID: "abc"}
			claims.IssuedAt, claims.ExpiresAt = tc.issued, tc.expires
			if err := service.checkAuthSessionRegistry(context.Background(), models.AuthSessionIdleLimits{}, claims, now); err != nil {
				t.Fatalf("checkAuthSessionRegistry: %v", err)
			}
			if !repo.seed.CreatedAt.Equal(tc.wantCreated) || !repo.seed.ExpiresAt.Equal(tc.wantEnd) {
				t.Fatalf("registered from %v to %v, want %v to %v", repo.seed.CreatedAt, repo.seed.ExpiresAt, tc.wantCreated, tc.wantEnd)
			}
		})
	}
}

func TestMR4OnlyASessionLongerThanTheOrdinaryOneIsRemembered(t *testing.T) {
	issued := time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)
	claims := func(issuedAt, expiresAt *jwt.NumericDate) *AuthSessionClaims {
		result := &AuthSessionClaims{}
		result.IssuedAt, result.ExpiresAt = issuedAt, expiresAt
		return result
	}
	start := jwt.NewNumericDate(issued)
	for name, tc := range map[string]struct {
		claims *AuthSessionClaims
		want   bool
	}{
		"the ordinary lifetime":  {claims(start, jwt.NewNumericDate(issued.Add(DefaultAuthSessionTTL))), false},
		"a longer lifetime":      {claims(start, jwt.NewNumericDate(issued.Add(DefaultAuthSessionTTL+time.Hour))), true},
		"no issue time":          {claims(nil, start), false},
		"no expiry time":         {claims(start, nil), false},
		"neither of the two set": {claims(nil, nil), false},
	} {
		if got := authSessionClaimsRemembered(tc.claims); got != tc.want {
			t.Errorf("%s: remembered = %t, want %t", name, got, tc.want)
		}
	}
}

func TestMR4SigningOutADeviceReportsWhatTheRegistryAnswered(t *testing.T) {
	storageFault := errors.New("database is locked")
	for name, tc := range map[string]struct {
		ended bool
		err   error
		want  error
	}{
		"ended":             {true, nil, nil},
		"nothing to end":    {false, nil, ErrAuthSessionNotFound},
		"the storage fails": {false, storageFault, storageFault},
	} {
		service, repo := newSeedRecordingService()
		repo.ended, repo.err = tc.ended, tc.err
		if err := service.RevokeAuthSession(context.Background(), 7, 1, "another-device", "current", time.Now()); !errors.Is(err, tc.want) {
			t.Errorf("%s: error = %v, want %v", name, err, tc.want)
		}
	}
}
