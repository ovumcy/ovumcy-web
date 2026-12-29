package ciguards

import (
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

// The cross-site sign-in spec skips itself without its environment, and a job
// of skipped tests is green. The step has to name the spec in both login modes
// and set the variable that turns a missing environment into a failure, on a
// shard the matrix really has.
func TestTheCrossSiteSignInSpecRunsInTheBrowserJob(t *testing.T) {
	job := workflowfile.Job(t, ciWorkflow, "e2e-shard")
	step := workflowfile.Step(t, ciWorkflow, "e2e-shard", job, "Run the cross-site sign-in e2e")

	const run = "npm run e2e:ci -- e2e/auth-oidc-cross-site.spec.ts\n"
	for _, want := range []string{
		"          OIDC_LOGIN_MODE=hybrid " + run,
		"          OIDC_LOGIN_MODE=oidc_only OIDC_AUTO_PROVISION=true " + run,
		"          E2E_OIDC_PROVIDER: local\n",
		"          E2E_OIDC_HOST: 127.0.0.2\n",
		"          E2E_OIDC_CROSS_SITE_REQUIRED: \"true\"\n",
		"        if: env.RUN_E2E != 'false' && env.RUN_SHARDS != 'false' && matrix.shard == 3\n",
	} {
		if !strings.Contains(step, want) {
			t.Errorf("the step lacks %q", strings.TrimSpace(want))
		}
	}
	if strings.Contains(step, "continue-on-error") {
		t.Error("the step lets its own failure through")
	}
	if !strings.Contains(job, "\n        shard:\n") || !strings.Contains(job, "\n          - 3\n") {
		t.Error("the matrix has no shard 3, so the step never runs")
	}
}
