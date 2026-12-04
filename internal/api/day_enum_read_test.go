package api

import (
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/i18n"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

func TestDayResponseNormalisesSexActivityAndTests(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name               string
		sex, pregnancy, lh string
		wantSex, wantPreg  string
		wantLH             string
	}{
		{"mixed case", "Protected", "POSITIVE", "Negative",
			models.SexActivityProtected, models.PregnancyTestPositive, models.LHTestNegative},
		{"padded", " unprotected ", " negative ", " positive ",
			models.SexActivityUnprotected, models.PregnancyTestNegative, models.LHTestPositive},
		{"canonical", models.SexActivityProtected, models.PregnancyTestPositive, models.LHTestNegative,
			models.SexActivityProtected, models.PregnancyTestPositive, models.LHTestNegative},
		{"padded none and unknown", " NONE ", "bogus", "",
			models.SexActivityNone, models.PregnancyTestNone, models.LHTestNone},
	} {
		got := newDayResponse(models.DailyLog{SexActivity: tc.sex, PregnancyTest: tc.pregnancy, LHTest: tc.lh})
		if got.SexActivity != tc.wantSex || got.PregnancyTest != tc.wantPreg || got.LHTest != tc.wantLH {
			t.Fatalf("%s: expected %q/%q/%q, got %q/%q/%q", tc.name,
				tc.wantSex, tc.wantPreg, tc.wantLH, got.SexActivity, got.PregnancyTest, got.LHTest)
		}
	}
}

func TestOwnerLogSummaryReadsSexActivityAndTestsNormalised(t *testing.T) {
	t.Parallel()

	manager, err := i18n.NewManager("en")
	if err != nil {
		t.Fatalf("new i18n manager: %v", err)
	}
	messages := manager.Messages("en")
	block := `class="grid gap-3 sm:grid-cols-2"`

	quiet := models.DailyLog{SexActivity: " NONE ", PregnancyTest: "None ", LHTest: " none"}
	if rendered := renderOwnerLogSummary(t, messages, quiet); strings.Count(rendered, block) != 1 {
		t.Fatalf("padded or mixed-case none values must not open the observations block, got:\n%s", rendered)
	}

	for _, tc := range []struct {
		name string
		log  models.DailyLog
		want string
	}{
		{"sex mixed case", models.DailyLog{SexActivity: " Protected ", PregnancyTest: "none", LHTest: "none"},
			messages[services.SexActivityTranslationKey(models.SexActivityProtected)]},
		{"pregnancy padded", models.DailyLog{SexActivity: "none", PregnancyTest: " POSITIVE ", LHTest: "none"},
			messages[services.PregnancyTestTranslationKey(models.PregnancyTestPositive)]},
		{"lh mixed case", models.DailyLog{SexActivity: "none", PregnancyTest: "none", LHTest: "Negative"},
			messages[services.LHTestTranslationKey(models.LHTestNegative)]},
		{"canonical", models.DailyLog{SexActivity: models.SexActivityUnprotected, PregnancyTest: "none", LHTest: "none"},
			messages[services.SexActivityTranslationKey(models.SexActivityUnprotected)]},
	} {
		if tc.want == "" {
			t.Fatalf("%s: no label resolved", tc.name)
		}
		rendered := renderOwnerLogSummary(t, messages, tc.log)
		if strings.Count(rendered, block) != 2 || !strings.Contains(rendered, tc.want) {
			t.Fatalf("%s: expected the block with %q, got:\n%s", tc.name, tc.want, rendered)
		}
	}
}
