package services

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"gorm.io/gorm"
)

// TestProviderIdentityOfARemovedAccountSignsUpAgainAfterTheUpgrade upgrades a
// database that still holds the provider link of an account that is gone. The
// person who returns with that identity gets a new account of their own, as
// anyone who signs in for the first time does.
//
// SQLite only: Postgres cannot store a link without its account.
func TestProviderIdentityOfARemovedAccountSignsUpAgainAfterTheUpgrade(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, time.September, 27, 10, 0, 0, 0, time.UTC)
	config := db.Config{Driver: db.DriverSQLite, SQLitePath: filepath.Join(t.TempDir(), "returning.db")}
	signIn := func(database *gorm.DB) (OIDCLoginResult, error) {
		repositories := db.NewRepositories(database)
		registration := NewRegistrationService(NewAuthService(repositories.Users), repositories.Users, RegistrationModeOpen, nil)
		return NewOIDCLoginService(&stubOIDCProviderClient{
			enabled: true,
			config:  security.OIDCConfig{Enabled: true, AutoProvision: true},
			exchange: security.OIDCExchangeResult{Claims: security.OIDCClaims{
				Issuer: "https://id.example.com", Subject: "returning", Email: "returning@example.com", EmailVerified: true,
			}},
		}, repositories.OIDCIdentities, repositories.Users, registration).Authenticate(ctx, "code", "verifier", "nonce", now)
	}

	before := newTwoOwnerIntegrationDatabaseWithConfig(t, config)
	first, err := signIn(before)
	if err != nil {
		t.Fatalf("first sign-in: %v", err)
	}
	// The account goes and its link stays, in a database of a release before
	// migration 056. One connection, because the pragma belongs to it.
	if err := before.Connection(func(connection *gorm.DB) error {
		for _, statement := range []string{
			`PRAGMA foreign_keys = OFF`,
			`DELETE FROM symptom_types`,
			`DELETE FROM users`,
			`DELETE FROM schema_migrations WHERE version = '056'`,
			`PRAGMA foreign_keys = ON`,
		} {
			if err := connection.Exec(statement).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("remove the account and keep its link: %v", err)
	}
	var links int64
	if err := before.Model(&models.OIDCIdentity{}).Count(&links).Error; err != nil || links != 1 {
		t.Fatalf("links before the upgrade = %d (err %v), want the one without an account", links, err)
	}
	sqlDB, err := before.DB()
	if err != nil {
		t.Fatalf("get the database handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close before the upgrade: %v", err)
	}

	upgraded := newTwoOwnerIntegrationDatabaseWithConfig(t, config)
	again, err := signIn(upgraded)
	if err != nil {
		t.Fatalf("the returning person must get in: %v", err)
	}
	if !again.AutoProvisioned || !again.NewlyLinked || again.User.ID == first.User.ID || again.User.Email != "returning@example.com" {
		t.Errorf("returning sign-in = account %d %q (provisioned %v, linked %v), want a new account instead of %d",
			again.User.ID, again.User.Email, again.AutoProvisioned, again.NewlyLinked, first.User.ID)
	}
	var stored []models.OIDCIdentity
	if err := upgraded.Find(&stored).Error; err != nil {
		t.Fatalf("read the links: %v", err)
	}
	if len(stored) != 1 || stored[0].UserID != again.User.ID {
		t.Errorf("links after the sign-in = %+v, want one of account %d", stored, again.User.ID)
	}
}
