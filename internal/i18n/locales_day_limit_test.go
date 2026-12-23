package i18n_test

import (
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// The refusals of a day past the limit name the limit the server enforces, in
// every language's own number format.
func TestDayLimitMessagesNameTheEnforcedLimit(t *testing.T) {
	catalogues := shippedCatalogues(t)
	if len(catalogues) < 8 {
		t.Fatalf("read %d catalogues, want all eight", len(catalogues))
	}
	want := strconv.Itoa(models.MaxStoredDaysPerOwner)
	for language, messages := range catalogues {
		for _, key := range []string{"settings.import_too_many_days", "dashboard.error.day_limit"} {
			digits := strings.Map(func(character rune) rune {
				if unicode.IsDigit(character) {
					return character
				}
				return -1
			}, messages[key])
			if digits != want {
				t.Errorf("%s: %s names %q, want %s", language, key, digits, want)
			}
		}
	}
}
