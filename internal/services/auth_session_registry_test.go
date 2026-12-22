package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// stubSessionRegistryRepo is the user repository stub with a registry behind
// it. err fails every registry call; the counters say which ones were reached.
type stubSessionRegistryRepo struct {
	*stubAuthUserRepo
	err          error
	revokeCalls  int
	priorRevokes []string
}

func (repo *stubSessionRegistryRepo) RegisterAuthSession(context.Context, models.AuthSession) error {
	return repo.err
}

func (repo *stubSessionRegistryRepo) ResolveAuthSessionRecord(context.Context, models.AuthSessionIdleLimits, models.AuthSession, time.Time) (bool, error) {
	return false, repo.err
}

func (repo *stubSessionRegistryRepo) ListActiveAuthSessions(context.Context, uint, int, time.Time) ([]models.AuthSession, error) {
	return nil, repo.err
}

func (repo *stubSessionRegistryRepo) RevokeAuthSession(context.Context, uint, int, string, time.Time) (bool, error) {
	repo.revokeCalls++
	return true, repo.err
}

func (repo *stubSessionRegistryRepo) RevokePriorAuthSession(_ context.Context, _ uint, sidHash string, _ time.Time) (bool, error) {
	repo.priorRevokes = append(repo.priorRevokes, sidHash)
	return true, repo.err
}

func (repo *stubSessionRegistryRepo) RevokeOtherAuthSessions(context.Context, uint, int) (int, error) {
	repo.revokeCalls++
	return 2, repo.err
}

func newRegistryAuthService(registryErr error) (*AuthService, *stubSessionRegistryRepo) {
	repo := &stubSessionRegistryRepo{stubAuthUserRepo: &stubAuthUserRepo{}, err: registryErr}
	service := NewAuthService(repo)
	service.ConfigureSessionEpoch(testSessionEpoch)
	return service, repo
}

// ASVS V7.5.2 (WEB-647): a sign-out that names no owner, no session, or the
// session it is made from never reaches the registry, and a service with no
// registry reports nothing ended rather than a success.
func TestSignOutOfADeviceRefusesAnOperandThatNamesNoOtherDevice(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	service, repo := newRegistryAuthService(nil)

	for name, target := range map[string]struct {
		userID uint
		hash   string
	}{
		"no owner":     {userID: 0, hash: "hash-other"},
		"no session":   {userID: 7, hash: "  "},
		"this session": {userID: 7, hash: AuthSessionIDHash("current")},
	} {
		if err := service.RevokeAuthSession(ctx, target.userID, 1, target.hash, "current", now); !errors.Is(err, ErrAuthSessionNotFound) {
			t.Errorf("%s: RevokeAuthSession = %v, want ErrAuthSessionNotFound", name, err)
		}
	}
	if _, err := service.RevokeOtherAuthSessions(ctx, 0, 1); !errors.Is(err, ErrAuthSessionNotFound) {
		t.Errorf("RevokeOtherAuthSessions for no owner = %v, want ErrAuthSessionNotFound", err)
	}
	if repo.revokeCalls != 0 {
		t.Fatalf("a refused sign-out reached the registry %d times", repo.revokeCalls)
	}
	if err := service.RevokeAuthSession(ctx, 7, 1, "hash-other", "current", now); err != nil || repo.revokeCalls != 1 {
		t.Fatalf("control: another device = %v after %d registry calls, want it ended", err, repo.revokeCalls)
	}

	without := NewAuthService(&stubAuthUserRepo{})
	if err := without.RevokeAuthSession(ctx, 7, 1, "hash-other", "current", now); !errors.Is(err, ErrAuthSessionNotFound) {
		t.Errorf("RevokeAuthSession without a registry = %v, want ErrAuthSessionNotFound", err)
	}
	if _, err := without.RevokeOtherAuthSessions(ctx, 7, 1); !errors.Is(err, ErrAuthSessionNotFound) {
		t.Errorf("RevokeOtherAuthSessions without a registry = %v, want ErrAuthSessionNotFound", err)
	}
}

// A list that cannot be read is an error, not an account with no devices.
func TestListAuthSessionsReportsAStorageFault(t *testing.T) {
	ctx := context.Background()
	fault := errors.New("database is locked")
	service, _ := newRegistryAuthService(fault)
	if _, err := service.ListAuthSessions(ctx, 7, 1, "current", time.Now()); !errors.Is(err, fault) {
		t.Fatalf("ListAuthSessions = %v, want the storage fault", err)
	}
	if views, err := service.ListAuthSessions(ctx, 0, 1, "current", time.Now()); err != nil || views != nil {
		t.Fatalf("ListAuthSessions for no owner = %v, %v; want nothing read", views, err)
	}
}

// ASVS V7.2.4 (WEB-647): signing in again ends the prior session only when its
// cookie verifies and the registry could record it.
func TestRevokePriorAuthSessionEndsOnlyASessionItCouldRecord(t *testing.T) {
	ctx := context.Background()
	secret := []byte("test-secret")
	now := time.Now()
	service, repo := newRegistryAuthService(nil)
	token, sessionID, err := service.BuildAuthSessionTokenWithSessionID(secret, 7, models.RoleOwner, 1, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}

	service.RevokePriorAuthSession(ctx, secret, "not-a-token", now)
	service.RevokePriorAuthSession(ctx, []byte("another-secret"), token, now)
	if len(repo.priorRevokes) != 0 {
		t.Fatalf("a token that does not verify ended %v", repo.priorRevokes)
	}

	repo.err = errors.New("database is locked")
	service.RevokePriorAuthSession(ctx, secret, token, now)
	if len(repo.priorRevokes) != 0 {
		t.Fatalf("a session the registry could not record was ended: %v", repo.priorRevokes)
	}

	repo.err = nil
	service.RevokePriorAuthSession(ctx, secret, token, now)
	if len(repo.priorRevokes) != 1 || repo.priorRevokes[0] != AuthSessionIDHash(sessionID) {
		t.Fatalf("control: ended %v, want the token's own session", repo.priorRevokes)
	}

	NewAuthService(&stubAuthUserRepo{}).RevokePriorAuthSession(ctx, secret, token, now)
}

func TestAuthSessionClaimsWithoutBothTimesAreNotRemembered(t *testing.T) {
	if authSessionClaimsRemembered(&AuthSessionClaims{}) {
		t.Fatal("claims with no issue and expiry times read as a remembered session")
	}
}
