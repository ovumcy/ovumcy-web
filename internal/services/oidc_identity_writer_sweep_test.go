package services

import (
	"go/ast"
	"go/constant"
	"go/types"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/testpackages"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

const (
	oidcWriterAPIPath     = "github.com/ovumcy/ovumcy-web/internal/api"
	oidcWriterCLIPath     = "github.com/ovumcy/ovumcy-web/internal/cli"
	oidcWriterModelsPath  = "github.com/ovumcy/ovumcy-web/internal/models"
	oidcWriterFixtureFile = "zz_oidc_identity_writer_fixture.go"

	oidcWriterConfirm        = "(*" + emailGuardServicesPath + ".OIDCLoginService).ConfirmAndLinkIdentity"
	oidcWriterProvision      = "(*" + emailGuardServicesPath + ".RegistrationService).AutoProvisionOwnerAccount"
	oidcWriterRepoNewAccount = "(*" + emailGuardDBPath + ".UserRepository).CreateUserWithSymptomsAndIdentity"
	oidcWriterRepoRevoking   = "(*" + emailGuardDBPath + ".OIDCIdentityRepository).CreateAndRevokeSessions"
)

// oidcIdentityWriterCallers names, for each step on the way to a new
// oidc_identities row, the only declarations allowed to reach it — directly
// or through any interface the receiver satisfies. SECURITY.md allows two
// ways to bind an identity to an existing account; the other writer inserts the
// account and its identity together, and binds no account but the one it
// inserts (TestASVS_V2_3_3_AProviderAccountWhoseIdentityCannotBeStoredIsNotCreatedSQLite
// and its Postgres twin in internal/db).
var oidcIdentityWriterCallers = map[string]map[string]string{
	oidcWriterConfirm: {
		"(*" + oidcWriterAPIPath + ".Handler).ConfirmOIDCIdentityLink": "the Settings link confirm, behind the OIDC step-up",
		oidcWriterCLIPath + ".linkOIDCIdentity":                        "the operator's link-oidc-identity command",
	},
	oidcWriterRepoRevoking: {
		oidcWriterConfirm: "the link to an existing account, which revokes its sessions in the same write",
	},
	oidcWriterRepoNewAccount: {
		oidcWriterProvision: "the identity stored with the account it was created for",
	},
	oidcWriterProvision: {
		"(*" + emailGuardServicesPath + ".OIDCLoginService).autoProvisionOrLookupUser": "a sign-in whose verified address no account holds",
	},
}

// oidcIdentityRowInserters are the only declarations whose gorm calls insert
// an OIDCIdentity: the two repository methods above.
var oidcIdentityRowInserters = map[string]bool{
	oidcWriterRepoNewAccount: true,
	oidcWriterRepoRevoking:   true,
}

var gormInsertMethods = map[string]bool{"Create": true, "CreateInBatches": true, "Save": true, "FirstOrCreate": true}

var oidcIdentityInsertSQL = regexp.MustCompile(`(?i)insert\s+(or\s+\w+\s+)?into\s+["` + "`" + `]?oidc_identities\b`)

var gormUpdateMethods = map[string]bool{"Update": true, "UpdateColumn": true, "Updates": true, "UpdateColumns": true}

var oidcIdentityUpdateSQL = regexp.MustCompile(`(?i)update\s+(or\s+\w+\s+)?["` + "`" + `]?oidc_identities\b`)

// oidcIdentityBindingColumns decide which account an identity row opens. No
// row of any table is moved to another owner, so an update naming one of them
// is refused whatever table its query is on.
var oidcIdentityBindingColumns = map[string]bool{"user_id": true, "issuer": true, "subject": true}

// oidcIdentityUpdatableColumn is the one column of a stored identity that may
// change: when it was last used.
const oidcIdentityUpdatableColumn = "last_used_at"

func constantStringOf(info *types.Info, expression ast.Expr) (string, bool) {
	value := info.Types[expression].Value
	if value == nil || value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(value), true
}

func isGormCall(info *types.Info, call *ast.CallExpr, methods map[string]bool) (string, bool) {
	callee, ok := typeutil.Callee(info, call).(*types.Func)
	if !ok || callee.Pkg() == nil || callee.Pkg().Path() != emailGuardGormPath || !methods[callee.Name()] {
		return "", false
	}
	return callee.Name(), true
}

// chainIsOnOIDCIdentities reports whether the calls a gorm call is chained on
// name the identities table, by model or by table name.
func chainIsOnOIDCIdentities(info *types.Info, call *ast.CallExpr, isIdentityRow func(types.Type) bool) bool {
	for {
		selector, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if !ok {
			return false
		}
		if call, ok = ast.Unparen(selector.X).(*ast.CallExpr); !ok {
			return false
		}
		method, ok := isGormCall(info, call, map[string]bool{"Model": true, "Table": true})
		if !ok || len(call.Args) == 0 {
			continue
		}
		if method == "Model" {
			return isIdentityRow(info.TypeOf(call.Args[0]))
		}
		table, _ := constantStringOf(info, call.Args[0])
		return strings.HasPrefix(table, "oidc_identities")
	}
}

// updatesOnlyLastUse reports whether an update on the identities table writes
// last_used_at and nothing else. An argument that does not spell its columns
// out is not such an update.
func updatesOnlyLastUse(info *types.Info, method string, arguments []ast.Expr) bool {
	if len(arguments) == 0 {
		return false
	}
	if method == "Update" || method == "UpdateColumn" {
		column, _ := constantStringOf(info, arguments[0])
		return column == oidcIdentityUpdatableColumn
	}
	literal, ok := arguments[0].(*ast.CompositeLit)
	if !ok || len(literal.Elts) == 0 {
		return false
	}
	for _, element := range literal.Elts {
		pair, ok := element.(*ast.KeyValueExpr)
		if !ok {
			return false
		}
		if column, _ := constantStringOf(info, pair.Key); column != oidcIdentityUpdatableColumn {
			return false
		}
	}
	return true
}

// findOIDCIdentityRowWrites returns two sets keyed by enclosing declaration.
//
// inserts: every gorm insert whose argument is an OIDCIdentity (value,
// pointer, slice or pointer to slice) or whose query is on that table, and
// every string constant spelling an INSERT into oidc_identities.
//
// rewrites: every update of a stored identity beyond last_used_at, every gorm
// update that names a binding column, every column map in internal/db that
// carries one, and every string constant spelling an UPDATE of
// oidc_identities.
func findOIDCIdentityRowWrites(loaded []*packages.Package) (inserts, rewrites map[string]string) {
	inserts, rewrites = map[string]string{}, map[string]string{}
	for _, pkg := range loaded {
		models := pkg.Imports[oidcWriterModelsPath]
		var identityType types.Type
		if models != nil {
			if object := models.Types.Scope().Lookup("OIDCIdentity"); object != nil {
				identityType = object.Type()
			}
		}
		isIdentityRow := func(kind types.Type) bool {
			for kind != nil && identityType != nil {
				if types.Identical(kind, identityType) {
					return true
				}
				switch typed := kind.(type) {
				case *types.Pointer:
					kind = typed.Elem()
				case *types.Slice:
					kind = typed.Elem()
				default:
					return false
				}
			}
			return false
		}
		for _, file := range pkg.Syntax {
			for _, declaration := range file.Decls {
				site := emailGuardReference{}
				if function, ok := declaration.(*ast.FuncDecl); ok {
					site.enclosing, _ = pkg.TypesInfo.Defs[function.Name].(*types.Func)
				}
				namesBindingColumn := func(column ast.Expr) bool {
					text, known := constantStringOf(pkg.TypesInfo, column)
					return known && oidcIdentityBindingColumns[text]
				}
				ast.Inspect(declaration, func(node ast.Node) bool {
					if node == nil {
						return true
					}
					at := pkg.Fset.Position(node.Pos()).String()
					switch typed := node.(type) {
					case *ast.CallExpr:
						takesIdentity := chainIsOnOIDCIdentities(pkg.TypesInfo, typed, isIdentityRow)
						for _, argument := range typed.Args {
							takesIdentity = takesIdentity || isIdentityRow(pkg.TypesInfo.TypeOf(argument))
						}
						if _, ok := isGormCall(pkg.TypesInfo, typed, gormInsertMethods); ok && takesIdentity {
							inserts[site.enclosingName()] = at
						}
						if method, ok := isGormCall(pkg.TypesInfo, typed, gormUpdateMethods); ok {
							bindingColumn := len(typed.Args) > 0 && namesBindingColumn(typed.Args[0])
							if bindingColumn || takesIdentity && !updatesOnlyLastUse(pkg.TypesInfo, method, typed.Args) {
								rewrites[site.enclosingName()] = at
							}
						}
					case *ast.KeyValueExpr:
						if pkg.PkgPath == emailGuardDBPath && namesBindingColumn(typed.Key) {
							rewrites[site.enclosingName()] = at
						}
					case *ast.AssignStmt:
						for _, target := range typed.Lhs {
							if index, ok := target.(*ast.IndexExpr); ok && pkg.PkgPath == emailGuardDBPath && namesBindingColumn(index.Index) {
								rewrites[site.enclosingName()] = at
							}
						}
					case ast.Expr:
						text, _ := constantStringOf(pkg.TypesInfo, typed)
						if oidcIdentityInsertSQL.MatchString(text) {
							inserts[site.enclosingName()] = at
						}
						if oidcIdentityUpdateSQL.MatchString(text) {
							rewrites[site.enclosingName()] = at
						}
					}
					return true
				})
			}
		}
	}
	return inserts, rewrites
}

// TestOIDCIdentityRowsHaveAClosedSetOfWriters holds SECURITY.md's claim that
// the Settings step-up and the operator CLI are the only ways to bind a new
// OIDC identity to an existing account. Resolved by declaration over the whole
// tree: who reaches ConfirmAndLinkIdentity and the provisioning of an account,
// who reaches each repository insert, which declarations insert an
// OIDCIdentity at all, and that none moves a stored one to another account.
func TestOIDCIdentityRowsHaveAClosedSetOfWriters(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	loaded := withoutEmailGuardFixtures(loadEmailGuardTree(t))
	targets := map[string]*types.Func{
		oidcWriterConfirm:        lookupEmailGuardMethod(t, loaded, emailGuardServicesPath, "OIDCLoginService", "ConfirmAndLinkIdentity"),
		oidcWriterProvision:      lookupEmailGuardMethod(t, loaded, emailGuardServicesPath, "RegistrationService", "AutoProvisionOwnerAccount"),
		oidcWriterRepoNewAccount: lookupEmailGuardMethod(t, loaded, emailGuardDBPath, "UserRepository", "CreateUserWithSymptomsAndIdentity"),
		oidcWriterRepoRevoking:   lookupEmailGuardMethod(t, loaded, emailGuardDBPath, "OIDCIdentityRepository", "CreateAndRevokeSessions"),
	}
	for _, name := range sortedKeys(oidcIdentityWriterCallers) {
		allowed := oidcIdentityWriterCallers[name]
		seen := map[string]bool{}
		for _, site := range referencesTo(loaded, targets[name]) {
			seen[site.enclosingName()] = true
			if _, ok := allowed[site.enclosingName()]; !ok {
				t.Errorf("%s reaches %s at %s: a new way to write an OIDC identity must be named in SECURITY.md and here", site.enclosingName(), name, site.at)
			}
		}
		for _, caller := range sortedKeys(allowed) {
			if !seen[caller] {
				t.Errorf("named caller %s no longer reaches %s: drop the entry", caller, name)
			}
		}
	}

	inserts, rewrites := findOIDCIdentityRowWrites(loaded)
	for _, name := range sortedKeys(rewrites) {
		t.Errorf("%s rewrites a stored OIDC identity, or the owner of a stored row, at %s: a row's user_id, issuer and subject never change", name, rewrites[name])
	}
	for _, name := range sortedKeys(inserts) {
		if !oidcIdentityRowInserters[name] {
			t.Errorf("%s inserts an OIDCIdentity at %s outside the repository's two writers", name, inserts[name])
		}
	}
	for _, name := range sortedKeys(oidcIdentityRowInserters) {
		if _, ok := inserts[name]; !ok {
			t.Errorf("%s no longer inserts an OIDCIdentity: the insert scan is not measuring what it claims", name)
		}
	}
}

// TestOIDCIdentityWriterScanClassifiesItsOwnFixtures proves each detector on
// shapes overlaid into internal/db and internal/services: a call through an
// interface, inserts by value, slice, map and raw SQL, updates of a binding
// column in each form gorm takes, and bystanders that write neither.
func TestOIDCIdentityWriterScanClassifiesItsOwnFixtures(t *testing.T) {
	if testpackages.Isolate(t) {
		return
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve module root: %v", err)
	}
	loaded, err := testpackages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports,
		Dir:  root,
		Overlay: map[string][]byte{
			filepath.Join(root, "internal", "db", oidcWriterFixtureFile):       []byte(oidcWriterDBFixtureSource),
			filepath.Join(root, "internal", "services", oidcWriterFixtureFile): []byte(oidcWriterServicesFixtureSource),
		},
	}, "./internal/db", "./internal/services")
	if err != nil {
		t.Fatalf("load the fixture packages: %v", err)
	}
	for _, pkg := range loaded {
		for _, packageError := range pkg.Errors {
			t.Fatalf("%s does not type-check: %v", pkg.PkgPath, packageError)
		}
	}

	callersOf := func(pkgPath, typeName, method string) map[string]bool {
		callers := map[string]bool{}
		for _, site := range referencesTo(loaded, lookupEmailGuardMethod(t, loaded, pkgPath, typeName, method)) {
			callers[site.enclosingName()] = true
		}
		return callers
	}
	if callers := callersOf(emailGuardDBPath, "OIDCIdentityRepository", "CreateAndRevokeSessions"); !callers[emailGuardServicesPath+".oidcWriterFixtureStoreCreate"] {
		t.Errorf("the reference scan missed an insert through OIDCIdentityStore (found %v)", sortedKeys(callers))
	}
	if callers := callersOf(emailGuardDBPath, "UserRepository", "CreateUserWithSymptomsAndIdentity"); !callers[emailGuardServicesPath+".oidcWriterFixtureNewAccount"] {
		t.Errorf("the reference scan missed an insert through RegistrationPersistence (found %v)", sortedKeys(callers))
	}
	confirmCallers := callersOf(emailGuardServicesPath, "OIDCLoginService", "ConfirmAndLinkIdentity")
	for _, name := range []string{"oidcWriterFixtureConfirm", "oidcWriterFixtureConfirmThroughPort"} {
		if !confirmCallers[emailGuardServicesPath+"."+name] {
			t.Errorf("the reference scan missed %s (found %v)", name, sortedKeys(confirmCallers))
		}
	}

	inserts, rewrites := findOIDCIdentityRowWrites(loaded)
	fixtureMethod := func(name string) string { return "(*" + emailGuardDBPath + ".OIDCIdentityRepository)." + name }
	for _, name := range []string{
		"oidcWriterFixtureGormCreate", "oidcWriterFixtureGormSaveSlice", "oidcWriterFixtureRawInsert",
		"oidcWriterFixtureMapCreate", "oidcWriterFixtureTableCreate", "CreateAndRevokeSessions",
	} {
		if _, ok := inserts[fixtureMethod(name)]; !ok {
			t.Errorf("the insert scan missed %s (found %v)", name, sortedKeys(inserts))
		}
	}
	for _, name := range []string{
		"oidcWriterFixtureUpdateOwner", "oidcWriterFixtureUpdateOnHeldQuery", "oidcWriterFixtureUpdatesStruct",
		"oidcWriterFixtureUpdatesUnreadMap", "oidcWriterFixtureUpdatesIndexedMap", "oidcWriterFixtureRawUpdate",
	} {
		if _, ok := rewrites[fixtureMethod(name)]; !ok {
			t.Errorf("the update scan missed %s (found %v)", name, sortedKeys(rewrites))
		}
	}
	for _, name := range []string{"oidcWriterFixtureBystanderUserCreate", "oidcWriterFixtureBystanderLastUse", "oidcWriterFixtureBystanderUserUpdate", "TouchLastUsed"} {
		if _, ok := inserts[fixtureMethod(name)]; ok {
			t.Errorf("%s inserts no OIDCIdentity and must not count", name)
		}
		if _, ok := rewrites[fixtureMethod(name)]; ok {
			t.Errorf("%s moves no stored identity and must not count", name)
		}
	}
}

const oidcWriterDBFixtureSource = `package db

import "github.com/ovumcy/ovumcy-web/internal/models"

func (repo *OIDCIdentityRepository) oidcWriterFixtureGormCreate() {
	repo.database.Create(&models.OIDCIdentity{})
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureGormSaveSlice(rows []models.OIDCIdentity) {
	repo.database.Save(&rows)
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureRawInsert() {
	repo.database.Exec("INSERT INTO oidc_identities (user_id) VALUES (1)")
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureMapCreate(values map[string]any) {
	repo.database.Model(&models.OIDCIdentity{}).Create(values)
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureTableCreate(values []map[string]any) {
	repo.database.Table("oidc_identities").Create(values)
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureUpdateOwner(id uint, owner uint) {
	repo.database.Model(&models.OIDCIdentity{}).Where("id = ?", id).Update("user_id", owner)
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureUpdateOnHeldQuery(id uint, subject string) {
	query := repo.database.Model(&models.OIDCIdentity{}).Where("id = ?", id)
	query.UpdateColumn("subject", subject)
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureUpdatesStruct(id uint, row models.OIDCIdentity) {
	query := repo.database.Where("id = ?", id)
	query.Updates(&row)
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureUpdatesUnreadMap(id uint, values map[string]any) {
	repo.database.Table("oidc_identities").Where("id = ?", id).Updates(values)
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureUpdatesIndexedMap(id uint, issuer string) {
	values := map[string]any{}
	values["issuer"] = issuer
	query := repo.database.Model(&models.OIDCIdentity{}).Where("id = ?", id)
	query.Updates(values)
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureRawUpdate() {
	repo.database.Exec("UPDATE oidc_identities SET user_id = 1")
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureBystanderUserCreate() {
	repo.database.Create(&models.User{})
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureBystanderLastUse(id uint) {
	repo.database.Model(&models.OIDCIdentity{}).Where("id = ?", id).Updates(map[string]any{"last_used_at": nil})
}

func (repo *OIDCIdentityRepository) oidcWriterFixtureBystanderUserUpdate(id uint) {
	repo.database.Model(&models.User{}).Where("id = ?", id).Updates(map[string]any{"email": "sample"})
}
`

const oidcWriterServicesFixtureSource = `package services

import (
	"context"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
)

func oidcWriterFixtureStoreCreate(ctx context.Context, store OIDCIdentityStore) {
	_ = store.CreateAndRevokeSessions(ctx, &models.OIDCIdentity{}, 1)
}

func oidcWriterFixtureNewAccount(ctx context.Context, store RegistrationPersistence) {
	_ = store.CreateUserWithSymptomsAndIdentity(ctx, &models.User{}, nil, models.OIDCIdentity{}, false)
}

func oidcWriterFixtureConfirm(ctx context.Context, service *OIDCLoginService) {
	_, _ = service.ConfirmAndLinkIdentity(ctx, 1, 0, security.OIDCClaims{}, time.Time{})
}

type oidcWriterFixtureLinker interface {
	ConfirmAndLinkIdentity(ctx context.Context, targetUserID uint, expectedSessionVersion int, claims security.OIDCClaims, linkTime time.Time) (int, error)
}

func oidcWriterFixtureConfirmThroughPort(ctx context.Context, linker oidcWriterFixtureLinker) {
	_, _ = linker.ConfirmAndLinkIdentity(ctx, 1, 0, security.OIDCClaims{}, time.Time{})
}
`
