package services

import (
	"testing"
	"time"
)

// A zero timeout is ignored like a negative one: taken as given, it would fail
// every probe at once.
func TestMR4ANonPositiveProbeTimeoutIsIgnored(t *testing.T) {
	for _, timeout := range []time.Duration{0, -time.Second} {
		service := NewReadinessService(&stubStorageProbe{})
		service.ConfigureProbeTimeout(timeout)
		if service.probeTimeout != DefaultReadinessProbeTimeout {
			t.Errorf("after a timeout of %v the probe gets %v, want the default %v", timeout, service.probeTimeout, DefaultReadinessProbeTimeout)
		}
	}
}
