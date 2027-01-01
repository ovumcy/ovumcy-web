package cli

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"gorm.io/gorm"
)

// actingReader runs act before it hands the confirmation over: something else
// happens to the database while the operator reads the question.
type actingReader struct {
	act    func()
	answer io.Reader
}

func (reader *actingReader) Read(buffer []byte) (int, error) {
	if reader.act != nil {
		reader.act()
		reader.act = nil
	}
	return reader.answer.Read(buffer)
}

func withCLIUsersDatabase(t *testing.T, databasePath string, run func(database *gorm.DB)) {
	t.Helper()

	database, err := db.OpenDatabase(db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatalf("open sql db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()
	run(database)
}

func requireUpdatedRow(t *testing.T, result *gorm.DB) {
	t.Helper()
	if result.Error != nil || result.RowsAffected != 1 {
		t.Fatalf("change the account during the prompt: rows=%d err=%v", result.RowsAffected, result.Error)
	}
}

// The operator confirms one account: its address, id and role are on the
// screen. Whatever happens while the question stands, the command erases that
// account or nothing.
func TestUsersDeleteErasesTheAccountItShowedOrNothing(t *testing.T) {
	const shownEmail = "shown@example.com"
	const movedEmail = "moved@example.com"
	createdAt := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		byID bool
		// during changes the database while the question is open.
		during func(t *testing.T, database *gorm.DB, shownID uint, otherID uint)
		// wantShownRows is how many accounts hold the shown id afterwards.
		wantShownRows int64
	}{
		{
			name: "the address moved to another account",
			during: func(t *testing.T, database *gorm.DB, shownID uint, otherID uint) {
				requireUpdatedRow(t, database.Model(&models.User{}).Where("id = ?", shownID).Update("email", movedEmail))
				requireUpdatedRow(t, database.Model(&models.User{}).Where("id = ?", otherID).Update("email", shownEmail))
			},
			wantShownRows: 1,
		},
		{
			name: "the account got another address, addressed by id",
			byID: true,
			during: func(t *testing.T, database *gorm.DB, shownID uint, _ uint) {
				requireUpdatedRow(t, database.Model(&models.User{}).Where("id = ?", shownID).Update("email", movedEmail))
			},
			wantShownRows: 1,
		},
		{
			name: "the id names an account created at another time",
			byID: true,
			during: func(t *testing.T, database *gorm.DB, shownID uint, _ uint) {
				requireUpdatedRow(t, database.Model(&models.User{}).Where("id = ?", shownID).Update("created_at", createdAt.Add(time.Hour)))
			},
			wantShownRows: 1,
		},
		{
			name: "the account was removed",
			during: func(t *testing.T, database *gorm.DB, shownID uint, _ uint) {
				requireUpdatedRow(t, database.Where("id = ?", shownID).Delete(&models.User{}))
			},
			wantShownRows: 0,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			databasePath := createCLIUsersDatabase(t)
			shown := createCLIUsersUser(t, databasePath, shownEmail, "", models.RoleOwner, true, createdAt)
			other := createCLIUsersUser(t, databasePath, "other@example.com", "", models.RoleOwner, true, createdAt)
			seedCLIUsersHealthData(t, databasePath, shown.ID)
			seedCLIUsersHealthData(t, databasePath, other.ID)
			fencePath := armOperatorFence(t, databasePath)

			args := []string{"delete", shownEmail}
			if testCase.byID {
				args = []string{"delete", "--id", strconv.FormatUint(uint64(shown.ID), 10)}
			}
			input := &actingReader{
				act: func() {
					withCLIUsersDatabase(t, databasePath, func(database *gorm.DB) { testCase.during(t, database, shown.ID, other.ID) })
				},
				answer: strings.NewReader("DELETE\n"),
			}
			var output bytes.Buffer
			err := runUsersCommand(db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}, args, fencePath, input, &output)

			// The accounts first: a wrong erasure matters more than its wording.
			assertCLIUsersDataCounts(t, databasePath, other.ID, 1, 1, 1)
			assertCLIUsersDataCounts(t, databasePath, shown.ID, testCase.wantShownRows, testCase.wantShownRows, testCase.wantShownRows)
			if err == nil {
				t.Fatalf("expected a refusal, got output %q", output.String())
			}
			for _, want := range []string{"has changed or is gone", "Nothing was deleted", "ovumcy users list"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("expected the refusal to contain %q, got %v", want, err)
				}
			}
			if strings.Contains(output.String(), "Deleted account") {
				t.Fatalf("a refused deletion must not report one, got %q", output.String())
			}
			// No account in the row: the shown one may be erased by now, and an
			// erased owner's id must not come back into the journal.
			wantFlags := ""
			if testCase.byID {
				wantFlags = "--id"
			}
			assertJournalRow(t, onlyJournalRow(t, databasePath), "users delete", 0, models.OperatorActionOutcomeRefused, wantFlags)
			if halves := readFenceHalves(t, databasePath, fencePath); !halves.markerFound || strings.TrimSpace(halves.file) != halves.marker {
				t.Fatalf("a refused deletion must leave the two fence halves agreeing, got %+v", halves)
			}
		})
	}
}

// What the question does not show is the owner's own business: a changed name
// or password during the prompt is still the same account.
func TestUsersDeleteStillErasesAnAccountWhoseOwnerWasBusy(t *testing.T) {
	t.Parallel()

	databasePath := createCLIUsersDatabase(t)
	shown := createCLIUsersUser(t, databasePath, "shown@example.com", "Before", models.RoleOwner, false, time.Now())
	seedCLIUsersHealthData(t, databasePath, shown.ID)
	fencePath := armOperatorFence(t, databasePath)
	input := &actingReader{
		act: func() {
			withCLIUsersDatabase(t, databasePath, func(database *gorm.DB) {
				requireUpdatedRow(t, database.Model(&models.User{}).Where("id = ?", shown.ID).Updates(map[string]any{
					"display_name": "After", "onboarding_completed": true, "auth_session_version": 7,
				}))
			})
		},
		answer: strings.NewReader("DELETE\n"),
	}
	var output bytes.Buffer
	if err := runUsersCommand(db.Config{Driver: db.DriverSQLite, SQLitePath: databasePath}, []string{"delete", "shown@example.com"}, fencePath, input, &output); err != nil {
		t.Fatalf("runUsersCommand(delete) returned error: %v", err)
	}
	if want := `Deleted account "shown@example.com" (id=` + strconv.FormatUint(uint64(shown.ID), 10) + `).`; !strings.Contains(output.String(), want) {
		t.Fatalf("expected %q, got %q", want, output.String())
	}
	assertCLIUsersDataCounts(t, databasePath, shown.ID, 0, 0, 0)
}
