package ciguards

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/scripts/workflowfile"
)

// The provider sign-in spec skips every test without its environment, and a job
// of skipped tests is green. CI has to run the file once per lane the spec
// declares, with the variable that turns a missing environment into a failure,
// on a shard the matrix really has.
func TestEveryProviderSignInLaneRunsInTheBrowserJob(t *testing.T) {
	job := workflowfile.Job(t, ciWorkflow, "e2e-shard")
	provider := workflowfile.Step(t, ciWorkflow, "e2e-shard", job, "Run the provider sign-in e2e")
	unreachable := workflowfile.Step(t, ciWorkflow, "e2e-shard", job, "Run the unreachable-provider e2e")

	const run = "npm run e2e:ci -- e2e/auth-oidc.spec.ts\n"
	for step, wants := range map[string][]string{
		provider: {
			"          export E2E_OIDC_PROVIDER=local\n" +
				"          E2E_OIDC_LANE_REQUIRED=hybrid " + run +
				"          export OIDC_LOGIN_MODE=oidc_only OIDC_AUTO_PROVISION=true\n" +
				"          E2E_OIDC_LANE_REQUIRED=oidc_only OIDC_LOGOUT_MODE=provider " + run +
				"          export E2E_OIDC_LANE_REQUIRED=userinfo OIDC_TEST_PROVIDER_EMAIL_CLAIMS=userinfo\n" +
				"          OIDC_RESPONSE_MODE=form_post " + run +
				"          OIDC_RESPONSE_MODE=query " + run,
		},
		unreachable: {
			"        run: " + run,
			"          E2E_OIDC_LANE_REQUIRED: unavailable\n",
			"          OIDC_ENABLED: \"true\"\n",
		},
	} {
		wants = append(wants, "        if: env.RUN_E2E != 'false' && env.RUN_SHARDS != 'false' && matrix.shard == 3\n")
		for _, want := range wants {
			if !strings.Contains(step, want) {
				t.Errorf("a provider sign-in step lacks %q", strings.TrimSpace(want))
			}
		}
		if strings.Contains(step, "continue-on-error") {
			t.Error("a provider sign-in step lets its own failure through")
		}
	}
	if !strings.Contains(job, "\n        shard:\n") || !strings.Contains(job, "\n          - 3\n") {
		t.Error("the matrix has no shard 3, so the steps never run")
	}

	spec, err := os.ReadFile(filepath.Join("..", "..", "e2e", "auth-oidc.spec.ts"))
	if err != nil {
		t.Fatalf("read the spec: %v", err)
	}
	asked := provider + unreachable
	lanes := map[string]bool{}
	for _, match := range regexp.MustCompile(`runOnlyIn\(\s*'(\w+)'`).FindAllStringSubmatch(string(spec), -1) {
		lanes[match[1]] = true
	}
	if len(lanes) < 4 {
		t.Fatalf("read %d lanes from the spec, expected at least four", len(lanes))
	}
	for lane := range lanes {
		if !regexp.MustCompile(`E2E_OIDC_LANE_REQUIRED[=:] ?` + lane + `\b`).MatchString(asked) {
			t.Errorf("no step asks for the %s lane", lane)
		}
	}
}
