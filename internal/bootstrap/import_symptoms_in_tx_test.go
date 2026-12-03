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

// TestSymptomsOnTxHandleBindsOnlyTheDatabaseHandle: the catalogue writes get
// a symptom repository only on the database's transaction handle; any other
// handle gets none, so the write is refused.
func TestSymptomsOnTxHandleBindsOnlyTheDatabaseHandle(t *testing.T) {
	if symptomsOnTxHandle(&db.DailyLogRepository{}) == nil {
		t.Fatal("expected the database handle to get a transaction-bound symptom repository")
	}
	if symptomsOnTxHandle(nil) != nil {
		t.Fatal("expected a handle that is not the database's to get none")
	}
	bindUsers := usersOnTxHandle(db.NewUserRepository(nil))
	if bindUsers(&db.DailyLogRepository{}) == nil {
		t.Fatal("expected the database handle to get a transaction-bound user repository")
	}
	if bindUsers(nil) != nil {
		t.Fatal("expected a handle that is not the database's to get no user repository")
	}
}
