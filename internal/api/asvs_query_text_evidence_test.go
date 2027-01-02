package api

import (
	"go/ast"
	"go/types"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/testpackages"
)

// queryTextArgument is the index of the argument that becomes SQL text, for
// every call of the database libraries that takes one. Everything after it is
// bound as a parameter.
var queryTextArgument = map[string]int{
	"(*gorm.io/gorm.DB).Distinct":     0,
	"(*gorm.io/gorm.DB).Exec":         0,
	"(*gorm.io/gorm.DB).Group":        0,
	"(*gorm.io/gorm.DB).Having":       0,
	"(*gorm.io/gorm.DB).InnerJoins":   0,
	"(*gorm.io/gorm.DB).Joins":        0,
	"(*gorm.io/gorm.DB).Not":          0,
	"(*gorm.io/gorm.DB).Omit":         0,
	"(*gorm.io/gorm.DB).Or":           0,
	"(*gorm.io/gorm.DB).Order":        0,
	"(*gorm.io/gorm.DB).Pluck":        0,
	"(*gorm.io/gorm.DB).Preload":      0,
	"(*gorm.io/gorm.DB).Raw":          0,
	"(*gorm.io/gorm.DB).RollbackTo":   0,
	"(*gorm.io/gorm.DB).SavePoint":    0,
	"(*gorm.io/gorm.DB).Select":       0,
	"(*gorm.io/gorm.DB).Table":        0,
	"(*gorm.io/gorm.DB).Update":       0,
	"(*gorm.io/gorm.DB).UpdateColumn": 0,
	"(*gorm.io/gorm.DB).Where":        0,
	"gorm.io/gorm.Expr":               0,

	// A string among the inline conditions is SQL text, not a key.
	"(*gorm.io/gorm.DB).Delete":        1,
	"(*gorm.io/gorm.DB).Find":          1,
	"(*gorm.io/gorm.DB).First":         1,
	"(*gorm.io/gorm.DB).FirstOrCreate": 1,
	"(*gorm.io/gorm.DB).FirstOrInit":   1,
	"(*gorm.io/gorm.DB).Last":          1,
	"(*gorm.io/gorm.DB).Take":          1,
}

// rawQueryText extends the table to every type of database/sql, and of the
// interfaces GORM and the drivers put over it: they share the method names.
func rawQueryText(callee *types.Func) (int, bool) {
	if index, ok := queryTextArgument[callee.FullName()]; ok {
		return index, true
	}
	if callee.Pkg() == nil || callee.Signature().Recv() == nil {
		return 0, false
	}
	switch path := callee.Pkg().Path(); {
	case path == "database/sql", strings.HasPrefix(path, "database/sql/"), strings.HasPrefix(path, "gorm.io/"):
	default:
		return 0, false
	}
	switch callee.Name() {
	case "Exec", "Query", "QueryRow", "Prepare":
		return 0, true
	case "ExecContext", "QueryContext", "QueryRowContext", "PrepareContext":
		return 1, true
	}
	return 0, false
}

// ASVS V1.2.4: the text of every database query is a constant of the program,
// so a value a request or a stored record supplied reaches the database only as
// a bound parameter. The reviewed sites build their text from other constants.
func TestASVS_V1_2_4_EveryQueryTextIsAConstantOfTheProgram(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	got := map[string]int{}
	constant := 0
	sawLoginLookup := false
	evidence := loadTreeEvidence(t)
	for _, site := range applicationCalls(t, evidence) {
		index, ok := rawQueryText(site.callee)
		if !ok || index >= len(site.call.Args) {
			continue
		}
		if site.pkg.TypesInfo.Types[site.call.Args[index]].Value != nil {
			constant++
			if strings.HasPrefix(site.function, "internal/db/user_repository_accounts.go ") {
				sawLoginLookup = true
			}
			continue
		}
		if basic, ok := site.pkg.TypesInfo.TypeOf(site.call.Args[index]).Underlying().(*types.Basic); ok && basic.Info()&types.IsInteger != 0 {
			continue // an inline condition that is a number is bound as the key
		}
		got[site.function+" "+site.callee.Name()]++
	}
	if constant < 100 || !sawLoginLookup {
		t.Fatalf("found %d constant query texts (account lookups seen: %v): the sweep does not see the database calls", constant, sawLoginLookup)
	}
	compareSites(t, "computed query text", got, map[string]int{
		// One of two column names written in the function.
		"internal/db/field_ciphertext_repository.go ListFieldCiphertexts Select": 1,
		"internal/db/field_ciphertext_repository.go ListFieldCiphertexts Where":  1,
		// The migration files embedded in the program.
		"internal/db/migrations.go applyMigrationIfPending Exec": 1,
		"internal/db/migrations.go loadDuplicateKeyGroups Raw":   1,
		// One of two constants, chosen by the database engine.
		"internal/db/normalized_email_index.go loadIndexCatalogEntry Raw": 1,
		// Column names out of webhookWatermarkColumns; an unknown key is refused.
		"internal/db/user_repository_webhook.go ClaimWebhookWatermark Update":  1,
		"internal/db/user_repository_webhook.go ClaimWebhookWatermark Where":   3,
		"internal/db/user_repository_webhook.go ReleaseWebhookWatermark Where": 1,
	})

	// GORM takes SQL text through these literals too.
	for _, pkg := range evidence.packages {
		if !strings.HasPrefix(pkg.PkgPath, modulePath+"/internal/") && !strings.HasPrefix(pkg.PkgPath, modulePath+"/cmd/") {
			continue
		}
		for _, file := range pkg.Syntax {
			ast.Inspect(file, func(node ast.Node) bool {
				literal, ok := node.(*ast.CompositeLit)
				if !ok {
					return true
				}
				named, ok := types.Unalias(pkg.TypesInfo.TypeOf(literal)).(*types.Named)
				if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != "gorm.io/gorm/clause" {
					return true
				}
				for _, element := range literal.Elts {
					value := element
					if pair, ok := element.(*ast.KeyValueExpr); ok {
						value = pair.Value
					}
					basic, ok := pkg.TypesInfo.TypeOf(value).Underlying().(*types.Basic)
					if ok && basic.Info()&types.IsString != 0 && pkg.TypesInfo.Types[value].Value == nil {
						t.Errorf("%s: a clause.%s takes computed text", relativePosition(t, pkg.Fset.Position(value.Pos())), named.Obj().Name())
					}
				}
				return true
			})
		}
	}
}
