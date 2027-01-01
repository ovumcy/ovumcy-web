package db

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/testpackages"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

// The guards over writes to the users table read the whole package, because the
// table has writers in several repositories. Each of them is also shown
// forbidden writers: usersWriterFixtureSource is type-checked as one more file
// of this package, on a repository other than UserRepository, so a guard that
// went back to reading one file would miss its own samples and fail.

const (
	usersWriterFixtureFile   = "zz_users_writer_fixture.go"
	usersWriterFixturePrefix = "SymptomRepository.fixture"
	gormDBMethodPrefix       = "(*gorm.io/gorm.DB)."
	modelsPackagePath        = "github.com/ovumcy/ovumcy-web/internal/models"
)

var loadDBPackageWithFixtureOnce = sync.OnceValues(func() ([]*packages.Package, error) {
	fixturePath, err := filepath.Abs(usersWriterFixtureFile)
	if err != nil {
		return nil, err
	}
	return testpackages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax |
			packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports,
		Overlay: map[string][]byte{fixturePath: []byte(usersWriterFixtureSource)},
	}, ".")
})

// loadDBPackageWithFixture is the type-checked package with the forbidden
// samples beside the real files. A test that calls it opens with
// testpackages.Isolate.
func loadDBPackageWithFixture(t *testing.T) *packages.Package {
	t.Helper()

	loaded, err := loadDBPackageWithFixtureOnce()
	if err != nil {
		t.Fatalf("type-check the db package with its samples: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected one package, loaded %d", len(loaded))
	}
	for _, packageError := range loaded[0].Errors {
		t.Fatalf("the db package with its samples does not type-check: %v", packageError)
	}
	return loaded[0]
}

// forEachFunction calls visit for every function with a body, under a name that
// carries the receiver: two repositories may have a method of the same name.
func forEachFunction(files []*ast.File, visit func(name string, function *ast.FuncDecl)) {
	for _, file := range files {
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			visit(declarationName(function), function)
		}
	}
}

// splitFixtureFindings separates what a guard found in the samples from what it
// found in the product.
func splitFixtureFindings(names []string) (product []string, samples map[string]bool) {
	samples = map[string]bool{}
	for _, name := range names {
		if strings.HasPrefix(name, usersWriterFixturePrefix) {
			samples[name] = true
			continue
		}
		product = append(product, name)
	}
	return product, samples
}

// requireSamples compares the samples a guard refused with the ones it must
// refuse, in both directions.
func requireSamples(t *testing.T, refused map[string]bool, want ...string) {
	t.Helper()

	expected := map[string]bool{}
	for _, name := range want {
		expected[usersWriterFixturePrefix+name] = true
		if !refused[usersWriterFixturePrefix+name] {
			t.Errorf("the guard did not refuse its forbidden sample %s, so it would not refuse such a writer either", name)
		}
	}
	for _, name := range sortedNamesOf(refused) {
		if !expected[name] {
			t.Errorf("the guard refused %s, which is a permitted shape", name)
		}
	}
}

// constantText is the value of a string expression the compiler knows: a
// literal, a named constant or a concatenation of both. Without type
// information it reads a plain literal only.
func constantText(info *types.Info, expression ast.Expr) (string, bool) {
	if info != nil {
		if value := info.Types[expression].Value; value != nil && value.Kind() == constant.String {
			return constant.StringVal(value), true
		}
	}
	literal, ok := expression.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return "", false
	}
	text, err := strconv.Unquote(literal.Value)
	return text, err == nil
}

// gormMethod is the name of the *gorm.DB method a call reaches, or "".
func gormMethod(info *types.Info, call *ast.CallExpr) string {
	callee, ok := typeutil.Callee(info, call).(*types.Func)
	if !ok {
		return ""
	}
	method, found := strings.CutPrefix(callee.FullName(), gormDBMethodPrefix)
	if !found {
		return ""
	}
	return method
}

// namedUpdateColumns lists, per function, the columns it names as written: a
// map key, an index into a map, or the column of Update/UpdateColumn. The read
// projections name a column as a plain argument of Select and do not count.
func namedUpdateColumns(info *types.Info, files []*ast.File) map[string]map[string]bool {
	named := map[string]map[string]bool{}
	forEachFunction(files, func(name string, function *ast.FuncDecl) {
		ast.Inspect(function.Body, func(node ast.Node) bool {
			var column ast.Expr
			switch typed := node.(type) {
			case *ast.KeyValueExpr:
				column = typed.Key
			case *ast.IndexExpr:
				column = typed.Index
			case *ast.CallExpr:
				if method := gormMethod(info, typed); (method == "Update" || method == "UpdateColumn") && len(typed.Args) > 0 {
					column = typed.Args[0]
				}
			}
			if column == nil {
				return true
			}
			if text, ok := constantText(info, column); ok {
				if named[name] == nil {
					named[name] = map[string]bool{}
				}
				named[name][text] = true
			}
			return true
		})
	})
	return named
}

// usersWriterFixtureSource holds the samples. None of it is compiled into the
// product or the test binary.
const usersWriterFixtureSource = `package db

import (
	"errors"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

const fixtureByID = "id = ?"

var errFixture = errors.New("fixture")

// Scoping: forbidden.

func (repo *SymptomRepository) fixtureBareClause(userID uint) error {
	return repo.database.Model(&models.User{}).Where("id = ?", userID).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureConstantClause(userID uint) error {
	return repo.database.Model(&models.User{}).Where(fixtureByID, userID).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureLeadingClause(userID uint, text string) error {
	return repo.database.Model(&models.User{}).Where("id = ? AND email = ?", userID, text).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureTrailingClause(userID uint) error {
	return repo.database.Model(&models.User{}).Where("totp_enabled = ? AND id = ?", true, userID).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureConcatenatedClause(userID uint, text string) error {
	return repo.database.Model(&models.User{}).Where("id = ? AND "+text+" = ?", userID, 1).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureRowsDropped(userID uint, text string) error {
	result := repo.database.Model(&models.User{}).Where("id = ? AND email = ?", userID, text).Update("a", 1)
	_ = result.RowsAffected
	return result.Error
}

func (repo *SymptomRepository) fixtureGuardTooLate(userID uint, text string) error {
	query := repo.database.Model(&models.User{}).Where("id = ? AND email = ?", userID, text)
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return query.Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureGuardDiscarded(userID uint, text string) error {
	_ = requireUserOwnerID(userID)
	return repo.database.Model(&models.User{}).Where("id = ? AND email = ?", userID, text).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureGuardSwallowed(userID uint, text string) error {
	if err := requireUserOwnerID(userID); err != nil {
		return nil
	}
	return repo.database.Model(&models.User{}).Where("id = ? AND email = ?", userID, text).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureZeroRowsNil(userID uint, text string) error {
	result := repo.database.Model(&models.User{}).Where("id = ? AND email = ?", userID, text).Update("a", 1)
	if result.RowsAffected == 0 {
		return nil
	}
	return result.Error
}

func (repo *SymptomRepository) fixtureZeroRowsQueryError(userID uint, text string) error {
	result := repo.database.Model(&models.User{}).Where("id = ? AND email = ?", userID, text).Update("a", 1)
	if result.RowsAffected == 0 {
		return result.Error
	}
	return nil
}

func (repo *SymptomRepository) fixtureTableUnknown(userID uint, text string) error {
	return repo.database.Table(text).Where("id = ?", userID).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureTableByName(userID uint) error {
	return repo.database.Table("users").Where("id = ?", userID).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureInlineDelete(userID uint) error {
	return repo.database.Delete(&models.User{}, userID).Error
}

func (repo *SymptomRepository) fixtureRawSQL(userID uint) error {
	return repo.database.Exec("UPDATE users SET a = 1 WHERE id = ?", userID).Error
}

func (repo *SymptomRepository) fixtureRead(userID uint) error {
	var user models.User
	return repo.database.Where("id = ?", userID).First(&user).Error
}

func (repo *SymptomRepository) fixtureUnreadable(userID uint, text string) error {
	return repo.database.Model(&models.User{}).Where(text, userID).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureEveryRow() error {
	return repo.database.Model(&models.User{}).Where("1 = 1").Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureEveryRowDeleted() error {
	return repo.database.Where("1 = 1").Delete(&models.User{}).Error
}

func (repo *SymptomRepository) fixtureQueryHandedOn(text string) error {
	query := repo.database.Model(&models.User{})
	return query.Where("email = ?", text).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureNotByID(userID uint, text string) error {
	return repo.database.Model(&models.User{}).Where("email = ? AND id != ?", text, userID).Update("a", 1).Error
}

// Scoping: permitted.

func (repo *SymptomRepository) fixtureReadAll() (count int64, err error) {
	err = repo.database.Model(&models.User{}).Where("totp_enabled = ?", true).Count(&count).Error
	return count, err
}

func (repo *SymptomRepository) fixtureThroughBuilder(userID uint) error {
	query, err := scopedUserUpdateTx(repo.database, userID)
	if err != nil {
		return err
	}
	return query.Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureGuardFirst(userID uint, text string) error {
	if err := requireUserOwnerID(userID); err != nil {
		return err
	}
	return repo.database.Model(&models.User{}).Where("id = ? AND "+text+" = ?", userID, 1).Update("a", 1).Error
}

func (repo *SymptomRepository) fixtureZeroRowsReturned(userID uint, text string) (bool, error) {
	result := repo.database.Model(&models.User{}).Where("id = ? AND email = ?", userID, text).Update("a", 1)
	return result.RowsAffected == 1, result.Error
}

func (repo *SymptomRepository) fixtureZeroRowsBranch(userID uint, text string) error {
	result := repo.database.Model(&models.User{}).Where("id = ? AND email = ?", userID, text).Update("a", 1)
	if result.RowsAffected == 0 {
		return errFixture
	}
	return result.Error
}

func (repo *SymptomRepository) fixtureOtherTable(dayID uint, text string) error {
	if err := repo.database.Model(&models.DailyLog{}).Where(text, dayID).Update("a", 1).Error; err != nil {
		return err
	}
	return repo.database.Model(&models.DailyLog{}).Where("id = ?", dayID).Update("a", 1).Error
}

// Columns that belong together.

func (repo *SymptomRepository) fixtureURLWithoutMark(text string) error {
	return repo.database.Model(&models.User{}).Where("email = ?", text).Updates(map[string]any{"webhook_url": text}).Error
}

func (repo *SymptomRepository) fixtureURLAloneWithoutMark(text string) error {
	return repo.database.Model(&models.User{}).Where("email = ?", text).Update("webhook_url", text).Error
}

func (repo *SymptomRepository) fixtureMarkWithoutURLOrFailure(text string) error {
	return repo.database.Model(&models.User{}).Where("email = ?", text).Update("webhook_last_delivered_at", nil).Error
}

func (repo *SymptomRepository) fixtureFailureWithoutMark(text string) error {
	values := map[string]any{}
	values["webhook_last_failed_at"] = nil
	return repo.database.Model(&models.User{}).Where("email = ?", text).Updates(values).Error
}

const fixtureRecoveryColumn = "recovery_code_hash"

func (repo *SymptomRepository) fixtureMintWithoutMark(text string) error {
	return repo.database.Model(&models.User{}).Where("email = ?", text).Updates(map[string]any{fixtureRecoveryColumn: text}).Error
}

func (repo *SymptomRepository) fixtureMintAlone(text string) error {
	return repo.database.Model(&models.User{}).Where("email = ?", text).Update("calendar_feed_selector", text).Error
}

func (repo *SymptomRepository) fixtureMintByIndex(text string) error {
	values := map[string]any{"recovery_code_revealed_at": nil}
	values[fixtureRecoveryColumn] = text
	return repo.database.Model(&models.User{}).Where("email = ?", text).Updates(values).Error
}

func (repo *SymptomRepository) fixtureRevoke(text string) error {
	return repo.database.Model(&models.User{}).Where("email = ?", text).Updates(map[string]any{"calendar_feed_selector": nil}).Error
}
`
