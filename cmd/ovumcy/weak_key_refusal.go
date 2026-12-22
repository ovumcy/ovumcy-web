package main

import (
	"fmt"

	"github.com/ovumcy/ovumcy-web/internal/bootstrap"
	"github.com/ovumcy/ovumcy-web/internal/db"
)

// secretKeyAllowWeakEnv starts a new server under a weak key; every start then
// prints secretKeyWeaknessWarning.
const secretKeyAllowWeakEnv = "SECRET_KEY_ALLOW_WEAK"

// weakKeyRefusal is the error that stops a new server under a weak key, or nil
// when the key is not weak or the operator accepted it.
func weakKeyRefusal(secret string, allowWeak bool) error {
	weakness := secretKeyWeakness(secret)
	if weakness == "" || allowWeak {
		return nil
	}
	return fmt.Errorf("SECRET_KEY %s. It can be guessed, and this server is new: replace it now, while nothing is sealed under it. Generate a key with `openssl rand -hex 32` and put it in SECRET_KEY or in the file SECRET_KEY_FILE names. To start with this key anyway, set %s=true", weakness, secretKeyAllowWeakEnv)
}

// refuseWeakKeyOnNewServer applies weakKeyRefusal when the database is new
// (bootstrap.IsNewServer). It must run before the first boot pass that writes
// app_state, or that pass would make a refused server an existing one.
func refuseWeakKeyOnNewServer(repositories *db.Repositories, secret string, allowWeak bool) error {
	refusal := weakKeyRefusal(secret, allowWeak)
	if refusal == nil {
		return nil
	}
	ctx, cancel := bootPassContext()
	defer cancel()
	isNew, err := bootstrap.IsNewServer(ctx, repositories)
	if err != nil {
		return fmt.Errorf("check whether this server is new: %w", err)
	}
	if !isNew {
		return nil
	}
	return refusal
}

// resolveNewServerKeyRefusal is weakKeyRefusal for `ovumcy users create`, which
// needs no key itself: the account it adds makes the server an existing one, so
// it must not pass a key the server would be refused under. A key this command
// is not given, or cannot read, is not judged here.
func resolveNewServerKeyRefusal() error {
	allowWeak, err := getEnvBoolStrict(secretKeyAllowWeakEnv, false)
	if err != nil {
		return err
	}
	secret, err := resolveSecretFromEnvOrFile("SECRET_KEY", "SECRET_KEY_FILE", maxSecretKeyFileBytes)
	if err != nil || secret == "" {
		return nil
	}
	return weakKeyRefusal(secret, allowWeak)
}
