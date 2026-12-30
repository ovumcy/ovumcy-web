package services

import (
	"fmt"
	"testing"
	"time"
)

// The account ceiling belongs to an account. Requests that name none must not
// share one, or a few of them would refuse every other client's.
func TestMR4RequestsWithoutAnIdentityShareNoAccountCeiling(t *testing.T) {
	const attempts = 2
	policy := NewAuthAttemptPolicy("login", NewAttemptLimiter(), attempts, time.Minute)
	now := time.Now()
	for index := range attempts*accountCeilingFactor + 1 {
		if _, admitted, _ := policy.ReserveClientGated([]byte("key"), fmt.Sprintf("192.0.2.%d", index+1), "  ", now); !admitted {
			t.Fatalf("client %d was refused for what other clients spent", index+1)
		}
	}
}
