package bootstrap

import (
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// TestImportSymptomsInTxBindsOnlyTheDatabaseHandle: the transaction handle the
// runner passes gets a symptom reconciler on that handle; any other handle gets
// none, so the import refuses instead of writing beside the transaction.
func TestImportSymptomsInTxBindsOnlyTheDatabaseHandle(t *testing.T) {
	bind := importSymptomsInTx(services.NewSymptomService(nil))
	if bind(&db.DailyLogRepository{}) == nil {
		t.Fatal("expected the database handle to get a transaction-bound reconciler")
	}
	if bind(nil) != nil {
		t.Fatal("expected a handle that is not the database's to get none")
	}
}
