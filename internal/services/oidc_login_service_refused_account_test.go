package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

// ASVS V16.2.1: a refused provider sign-in names the account it resolved to,
// for the audit line alone, and names none where it resolved to none or to an
// address two accounts share.
func TestASVS_V16_2_1_ARefusedProviderSignInNamesTheAccountItResolved(t *testing.T) {
	t.Parallel()

	const stored = "stored@example.com"
	owner := models.User{ID: 8, Email: stored, Role: models.RoleOwner}
	foreignRole := models.User{ID: 8, Email: stored, Role: "operator"}
	enrolled := owner
	enrolled.TOTPEnabled = true
	linked := func() *stubOIDCIdentityStore {
		return &stubOIDCIdentityStore{found: true, identity: models.OIDCIdentity{ID: 9, UserID: 8, Issuer: "https://id.example.com", Subject: "subject"}}
	}

	cases := map[string]struct {
		identities  *stubOIDCIdentityStore
		users       *stubOIDCUserStore
		provisioner *stubOIDCAutoProvisioner
		wantErr     error
		want        string
	}{
		"linked, role refused":           {identities: linked(), users: &stubOIDCUserStore{byID: foreignRole}, wantErr: ErrOIDCAccountUnavailable, want: stored},
		"linked, second factor unusable": {identities: linked(), users: &stubOIDCUserStore{byID: enrolled}, wantErr: ErrAuthSecondFactorUnavailable, want: stored},
		"by address, role refused":       {users: &stubOIDCUserStore{byEmailFound: true, byEmail: foreignRole}, wantErr: ErrOIDCAccountUnavailable, want: stored},
		"by address, not linked":         {users: &stubOIDCUserStore{byEmailFound: true, byEmail: owner}, wantErr: ErrOIDCLinkRequiresConfirmation, want: stored},
		"created, link not written":      {identities: &stubOIDCIdentityStore{createErr: errors.New("injected")}, users: &stubOIDCUserStore{}, provisioner: &stubOIDCAutoProvisioner{user: owner}, wantErr: ErrOIDCLinkFailed, want: stored},
		"shared address":                 {users: &stubOIDCUserStore{byEmailAll: []models.User{owner, {ID: 9, Email: stored, Role: models.RoleOwner}}}, wantErr: ErrOIDCLinkRequiresConfirmation},
		"no account":                     {users: &stubOIDCUserStore{}, wantErr: ErrOIDCAccountUnavailable},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			identities := tc.identities
			if identities == nil {
				identities = &stubOIDCIdentityStore{}
			}
			var provisioner OIDCAutoProvisioner
			if tc.provisioner != nil {
				provisioner = tc.provisioner
			}
			service := NewOIDCLoginService(&stubOIDCProviderClient{
				enabled: true,
				config:  security.OIDCConfig{Enabled: true, AutoProvision: tc.provisioner != nil},
				exchange: security.OIDCExchangeResult{Claims: security.OIDCClaims{
					Issuer: "https://id.example.com", Subject: "subject", Email: "claimed@example.com", EmailVerified: true,
				}},
			}, identities, tc.users, provisioner)
			service.SetTOTPVerifier(&stubTOTPFactorVerifier{unverifiable: map[uint]bool{8: true}})

			result, err := service.Authenticate(context.Background(), "code", "verifier", "nonce", time.Time{})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Authenticate() error = %v, want %v", err, tc.wantErr)
			}
			if result.RefusedAccountEmail != tc.want {
				t.Fatalf("RefusedAccountEmail = %q, want %q", result.RefusedAccountEmail, tc.want)
			}
		})
	}
}
