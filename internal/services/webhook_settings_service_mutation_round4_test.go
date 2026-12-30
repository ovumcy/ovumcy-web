package services

import (
	"context"
	"errors"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The consent to send reminder labels stands while delivery stays on the same
// host. A stored address that cannot be read counts as moved, so the consent is
// withdrawn rather than carried to an unknown one.
func TestMR4AnAddressMovesWithItsHost(t *testing.T) {
	const userID uint = 42
	stored := encryptTestWebhookURL(t, "https://hooks.example.com/one", userID)
	for name, tc := range map[string]struct {
		stored  string
		loadErr error
		next    string
		want    bool
	}{
		"another path of the same host": {stored, nil, "https://HOOKS.example.com/two", false},
		"another host":                  {stored, nil, "https://other.example.com/one", true},
		"the address is removed":        {stored, nil, "", true},
		"the account cannot be read":    {stored, errors.New("database is locked"), "https://hooks.example.com/one", true},
		"the address cannot be opened":  {"not-a-ciphertext", nil, "https://hooks.example.com/one", true},
	} {
		service, repo := newWebhookServiceForTest()
		repo.loadUser, repo.loadErr = models.User{ID: userID, WebhookURL: tc.stored}, tc.loadErr
		if got := service.destinationHostChanged(context.Background(), userID, tc.next); got != tc.want {
			t.Errorf("%s: moved = %t, want %t", name, got, tc.want)
		}
	}
}
