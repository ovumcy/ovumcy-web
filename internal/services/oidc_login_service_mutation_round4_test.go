package services

import (
	"context"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// The delete moves the account's session version on by one, and the caller
// re-issues this device's session at the version returned here.
func TestMR4UnlinkingAnIdentityReturnsTheVersionTheDeleteLeft(t *testing.T) {
	identities := &stubOIDCIdentityStore{listed: []models.OIDCIdentity{{ID: 1, UserID: 7, Issuer: "https://id.example.com", Subject: "a"}}}
	owner := unlinkTestOwner(true)
	owner.AuthSessionVersion = 4

	version, err := newUnlinkTestService(security.OIDCLoginModeHybrid, identities).UnlinkIdentity(context.Background(), owner, 1)
	if err != nil || version != 5 {
		t.Fatalf("UnlinkIdentity = %d, %v; want version 5", version, err)
	}
}
