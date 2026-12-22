package services

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/crypto/bcrypt"
)

// A password is stored and compared as typed. Accounts written while every
// write and compare trimmed edge whitespace hold a hash of the TRIMMED value, so
// each compare site tries the raw input first and, only for an input with edge
// whitespace, its trimmed form. These tests pin the three halves of that rule:
// what is stored (raw), what a legacy hash still accepts (trimmed), and what an
// address with no account costs (one comparison per candidate, like an account).

const (
	paddedPassword  = " Zq4mLamp "
	trimmedPassword = "Zq4mLamp"
)

func TestPasswordCandidatesListsTheRawInputThenItsTrimmedLegacyForm(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		input string
		want  []string
	}{
		{"no edge whitespace", "Pass1word", []string{"Pass1word"}},
		{"leading and trailing", " Pass1word ", []string{" Pass1word ", "Pass1word"}},
		{"leading only", "\tPass1word", []string{"\tPass1word", "Pass1word"}},
		{"trailing only", "Pass1word\n", []string{"Pass1word\n", "Pass1word"}},
		{"inner whitespace is part of the password", "Pass 1word", []string{"Pass 1word"}},
		{"whitespace only has no trimmed form", "    ", []string{"    "}},
		{"empty", "", []string{""}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if got := passwordCandidates(testCase.input); !reflect.DeepEqual(got, testCase.want) {
				t.Fatalf("passwordCandidates(%q) = %q, want %q", testCase.input, got, testCase.want)
			}
		})
	}
}

func TestMatchPasswordHashReturnsTheCandidateThatMatched(t *testing.T) {
	rawHash := mintBcryptHashAtCost(t, paddedPassword, bcrypt.MinCost)
	legacyHash := mintBcryptHashAtCost(t, trimmedPassword, bcrypt.MinCost)

	if matched, ok := matchPasswordHash(rawHash, paddedPassword); !ok || matched != paddedPassword {
		t.Fatalf("a hash of the padded value must match the padded input as typed, got %q, %v", matched, ok)
	}
	if matched, ok := matchPasswordHash(rawHash, trimmedPassword); ok {
		t.Fatalf("a hash of the padded value must not accept its trimmed form, matched %q", matched)
	}
	if matched, ok := matchPasswordHash(legacyHash, paddedPassword); !ok || matched != trimmedPassword {
		t.Fatalf("a legacy hash of the trimmed value must match the padded input through the trimmed candidate, got %q, %v", matched, ok)
	}
	if _, ok := matchPasswordHash(legacyHash, "Other1word"); ok {
		t.Fatal("a wrong password matched")
	}
}

// TestMatchPasswordHashComparesEveryCandidateEvenAfterAMatch pins, from the
// shipped source, that the loop runs to its end: a comparison that returned or
// broke out at the first match would make "password right, code wrong" cheaper
// than "password wrong" on the recovery reset, telling a guesser the password
// without the code. The compare has no runtime seam that observes it, so the
// loop body is read instead. It goes through comparePasswordHash, which
// TestComparePasswordHashAlwaysRunsOneBcryptCompare holds to one bcrypt compare.
func TestMatchPasswordHashComparesEveryCandidateEvenAfterAMatch(t *testing.T) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, "auth_password_candidates.go", nil, 0)
	if err != nil {
		t.Fatalf("parse auth_password_candidates.go: %v", err)
	}
	var body *ast.BlockStmt
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "matchPasswordHash" {
			body = fn.Body
		}
	}
	if body == nil {
		t.Fatal("matchPasswordHash is missing from auth_password_candidates.go")
	}

	loops, compares := 0, 0
	ast.Inspect(body, func(node ast.Node) bool {
		loop, ok := node.(*ast.RangeStmt)
		if !ok {
			return true
		}
		loops++
		ast.Inspect(loop.Body, func(inner ast.Node) bool {
			switch stmt := inner.(type) {
			case *ast.ReturnStmt:
				t.Errorf("matchPasswordHash returns inside its candidate loop at %s: the work would depend on which candidate matched", fileSet.Position(stmt.Pos()))
			case *ast.BranchStmt:
				if stmt.Tok == token.BREAK || stmt.Tok == token.GOTO {
					t.Errorf("matchPasswordHash leaves its candidate loop at %s: the work would depend on which candidate matched", fileSet.Position(stmt.Pos()))
				}
			case *ast.CallExpr:
				if ident, ok := stmt.Fun.(*ast.Ident); ok && ident.Name == "comparePasswordHash" {
					compares++
				}
			}
			return true
		})
		return true
	})
	if loops != 1 || compares != 1 {
		t.Fatalf("matchPasswordHash has %d candidate loops and %d comparePasswordHash calls inside them, want 1 and 1", loops, compares)
	}
}

// TestComparePasswordHashAlwaysRunsOneBcryptCompare reads the shipped source:
// the function holds one bcrypt compare, in a statement every call reaches,
// with no return before it and no loop around it. A refusal placed ahead of the
// compare would answer sooner for a candidate of the wrong length for the
// stored form, and so tell from outside whether an account exists or has a
// long password.
func TestComparePasswordHashAlwaysRunsOneBcryptCompare(t *testing.T) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, "password_hash.go", nil, 0)
	if err != nil {
		t.Fatalf("parse password_hash.go: %v", err)
	}
	var body *ast.BlockStmt
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "comparePasswordHash" {
			body = fn.Body
		}
	}
	if body == nil {
		t.Fatal("comparePasswordHash is missing from password_hash.go")
	}

	countCompares := func(root ast.Node) int {
		compares := 0
		ast.Inspect(root, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok && isBcryptCompareCall(call) {
				compares++
			}
			return true
		})
		return compares
	}
	if total := countCompares(body); total != 1 {
		t.Fatalf("comparePasswordHash holds %d bcrypt compares, want 1", total)
	}
	for _, statement := range body.List {
		// Of an if statement only the init part runs on every call.
		reached := ast.Node(statement)
		if branch, ok := statement.(*ast.IfStmt); ok && branch.Init != nil {
			reached = branch.Init
		}
		_, plain := reached.(*ast.AssignStmt)
		if plain && countCompares(reached) == 1 {
			return
		}
		ast.Inspect(statement, func(node ast.Node) bool {
			if early, ok := node.(*ast.ReturnStmt); ok {
				t.Errorf("comparePasswordHash returns at %s, before its bcrypt compare", fileSet.Position(early.Pos()))
			}
			return true
		})
	}
	t.Fatal("the bcrypt compare of comparePasswordHash is conditional: some calls would skip it")
}

func TestNormalizersKeepAPasswordExactlyAsTyped(t *testing.T) {
	email, password, err := NormalizeCredentialsInput("Owner@Example.com", paddedPassword)
	if err != nil || email != "owner@example.com" || password != paddedPassword {
		t.Fatalf("NormalizeCredentialsInput = %q, %q, %v; want the padded password untouched", email, password, err)
	}
	if _, _, err := NormalizeCredentialsInput("owner@example.com", ""); !errors.Is(err, ErrAuthCredentialsInvalid) {
		t.Fatalf("an empty password must be refused, got %v", err)
	}

	password, confirm, err := NormalizeResetPasswordInput(paddedPassword, paddedPassword)
	if err != nil || password != paddedPassword || confirm != paddedPassword {
		t.Fatalf("NormalizeResetPasswordInput = %q, %q, %v; want both untouched", password, confirm, err)
	}
	if _, _, err := NormalizeResetPasswordInput(paddedPassword, ""); !errors.Is(err, ErrAuthResetInputInvalid) {
		t.Fatalf("an empty confirmation must be refused, got %v", err)
	}

	forced, err := NormalizeForcedResetPassword(paddedPassword, "")
	if err != nil || forced != paddedPassword {
		t.Fatalf("NormalizeForcedResetPassword = %q, %v; want the padded password untouched", forced, err)
	}
	if _, err := NormalizeForcedResetPassword("", ""); !errors.Is(err, ErrAuthResetInvalid) {
		t.Fatalf("an empty forced-reset password must be refused, got %v", err)
	}
}

func TestPasswordValidatorsJudgeAndCompareThePasswordAsTyped(t *testing.T) {
	service := NewAuthService(&stubAuthUserRepo{})

	if err := service.ValidateRegistrationCredentials("", paddedPassword, paddedPassword); err != nil {
		t.Fatalf("ValidateRegistrationCredentials refused a padded password: %v", err)
	}
	if err := service.ValidateRegistrationCredentials("", paddedPassword, trimmedPassword); !errors.Is(err, ErrAuthPasswordMismatch) {
		t.Fatalf("a confirmation that differs only by padding must mismatch, got %v", err)
	}
	if err := service.ValidateResetPasswordInput(paddedPassword, paddedPassword); err != nil {
		t.Fatalf("ValidateResetPasswordInput refused a padded password: %v", err)
	}
	if err := service.ValidateResetPasswordInput(trimmedPassword, paddedPassword); !errors.Is(err, ErrAuthPasswordMismatch) {
		t.Fatalf("a reset confirmation that differs only by padding must mismatch, got %v", err)
	}
	// The padding is stored but does not make up the minimum: eight characters
	// of which the trimmed form has six.
	if err := service.ValidateRegistrationCredentials("", " Pass1w ", " Pass1w "); !errors.Is(err, ErrAuthWeakPassword) {
		t.Fatalf("a password long enough only with its padding must be refused as weak, got %v", err)
	}
}

func loginServiceFor(hash string, userID uint) (*AuthService, *stubAuthUserRepo) {
	repo := &stubAuthUserRepo{emailMatches: []models.User{{
		ID:               userID,
		Email:            "owner@example.com",
		Role:             models.RoleOwner,
		LocalAuthEnabled: true,
		PasswordHash:     hash,
	}}}
	return NewAuthService(repo), repo
}

// TestSignInAcceptsAPasswordSetWithEdgeWhitespaceOnlyAsTyped drives the set
// path and the compare path together: the hash a registration builds holds the
// padded value, the padded value signs in, and its trimmed form does not.
func TestSignInAcceptsAPasswordSetWithEdgeWhitespaceOnlyAsTyped(t *testing.T) {
	builder := NewAuthService(&stubAuthUserRepo{})
	user, _, err := builder.BuildOwnerUserWithRecovery("owner@example.com", paddedPassword, true, time.Now())
	if err != nil {
		t.Fatalf("build owner: %v", err)
	}

	service, _ := loginServiceFor(user.PasswordHash, 7)
	if _, err := service.AuthenticateCredentials(context.Background(), "owner@example.com", paddedPassword); err != nil {
		t.Fatalf("the password as set must sign in, got %v", err)
	}
	if _, err := service.AuthenticateCredentials(context.Background(), "owner@example.com", trimmedPassword); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("the trimmed form of a padded password must be refused, got %v", err)
	}
}

// TestSignInAcceptsALegacyTrimmedHashForTheSamePaddedInput is the fallback leg,
// and the rehash leg with it: the stale-cost hash of the TRIMMED value signs in
// with the padded input, and the upgrade it triggers keeps the trimmed form —
// hashing the raw input there would lock the owner out of the value the account
// has always held.
func TestSignInAcceptsALegacyTrimmedHashForTheSamePaddedInput(t *testing.T) {
	legacyHash := mintBcryptHashAtCost(t, trimmedPassword, bcrypt.DefaultCost)
	service, repo := loginServiceFor(legacyHash, 77)

	if _, err := service.AuthenticateCredentials(context.Background(), "owner@example.com", paddedPassword); err != nil {
		t.Fatalf("a legacy hash of the trimmed value must accept the padded input, got %v", err)
	}
	if repo.upgradeHashCalls != 1 {
		t.Fatalf("expected the stale hash to be rehashed once, got %d", repo.upgradeHashCalls)
	}
	if got := mustBcryptCost(t, repo.upgradeHashNew); got != passwordHashCost {
		t.Fatalf("rehash wrote cost %d, want %d", got, passwordHashCost)
	}
	if bcrypt.CompareHashAndPassword([]byte(repo.upgradeHashNew), []byte(trimmedPassword)) != nil {
		t.Fatal("the rehash must keep the trimmed form the account always held")
	}
	if bcrypt.CompareHashAndPassword([]byte(repo.upgradeHashNew), []byte(paddedPassword)) == nil {
		t.Fatal("the rehash hashed the padded input: the owner is now locked out of the trimmed value")
	}
}

// TestRehashOfAPaddedPasswordKeepsThePaddedForm is the raw side of the same
// rule: an account set with padding is rehashed from the padded value.
func TestRehashOfAPaddedPasswordKeepsThePaddedForm(t *testing.T) {
	staleHash := mintBcryptHashAtCost(t, paddedPassword, bcrypt.DefaultCost)
	service, repo := loginServiceFor(staleHash, 78)

	if _, err := service.AuthenticateCredentials(context.Background(), "owner@example.com", paddedPassword); err != nil {
		t.Fatalf("sign-in: %v", err)
	}
	if repo.upgradeHashCalls != 1 {
		t.Fatalf("expected one rehash, got %d", repo.upgradeHashCalls)
	}
	if bcrypt.CompareHashAndPassword([]byte(repo.upgradeHashNew), []byte(paddedPassword)) != nil {
		t.Fatal("the rehash lost the padded form the account was set with")
	}
	if bcrypt.CompareHashAndPassword([]byte(repo.upgradeHashNew), []byte(trimmedPassword)) == nil {
		t.Fatal("the rehash trimmed what it hashed")
	}
}

// TestSignInEqualizerSpendsOneComparisonPerCandidateForAMissingAccount: an
// existing account answers an edge-whitespace input with two comparisons, so an
// address with no account has to as well, or the count is an enumeration oracle.
func TestSignInEqualizerSpendsOneComparisonPerCandidateForAMissingAccount(t *testing.T) {
	for _, testCase := range []struct {
		name     string
		password string
		operands []string
	}{
		{"edge whitespace", paddedPassword, []string{paddedPassword, trimmedPassword}},
		{"no edge whitespace", trimmedPassword, []string{trimmedPassword}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			recorded := withEqualizerCompareRecorder(t)
			missing := NewAuthService(&stubAuthUserRepo{emailErr: errors.New("not found")})

			if _, err := missing.AuthenticateCredentials(context.Background(), "nobody@example.com", testCase.password); !errors.Is(err, ErrAuthInvalidCreds) {
				t.Fatalf("expected ErrAuthInvalidCreds, got %v", err)
			}
			wantHashes := make([]string, len(testCase.operands))
			for index := range wantHashes {
				wantHashes[index] = credentialsTimingEqualizationHash
			}
			if len(*recorded) != len(testCase.operands) {
				t.Fatalf("the unknown-address branch spent %d comparisons, want %d", len(*recorded), len(testCase.operands))
			}
			for index, wantOperand := range testCase.operands {
				assertEqualizerSpent(t, (*recorded)[index:index+1], wantHashes[index:index+1], wantOperand)
			}
		})
	}
}

// TestSignInAccountsEqualWorkForMissingAndStaleAccountOnAPaddedInput is the
// work-parity leg for the sign-in top-up: both candidates leave a deficit, so
// both are paid.
func TestSignInAccountsEqualWorkForMissingAndStaleAccountOnAPaddedInput(t *testing.T) {
	const submitted = " WrongGuess1! "
	staleHash := mintBcryptHashAtCost(t, "CorrectHorse1!", bcrypt.DefaultCost)
	staleCost := mustBcryptCost(t, staleHash)
	ledger := withLoginWorkLedger(t)

	missing := NewAuthService(&stubAuthUserRepo{emailErr: errors.New("not found")})
	if _, err := missing.AuthenticateCredentials(context.Background(), "nobody@example.com", submitted); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected ErrAuthInvalidCreds, got %v", err)
	}
	missingUnits := ledger.drain()
	if want := 2 * bcryptWorkUnits(passwordHashCost); missingUnits != want {
		t.Fatalf("the unknown-address branch accounts to %d work units for a padded input, want %d (two full comparisons)", missingUnits, want)
	}

	stale, _ := loginServiceFor(staleHash, 9)
	if _, err := stale.AuthenticateCredentials(context.Background(), "owner@example.com", submitted); !errors.Is(err, ErrAuthInvalidCreds) {
		t.Fatalf("expected ErrAuthInvalidCreds, got %v", err)
	}
	staleUnits := ledger.drain() + 2*bcryptWorkUnits(staleCost)
	if staleUnits != missingUnits {
		t.Fatalf("a wrong padded password against a cost-%d hash accounts to %d work units, an unknown address to %d: the difference tells an attacker the account exists",
			staleCost, staleUnits, missingUnits)
	}
}

const recoveryTestCode = "OVUM-ABCD-2345-EFGH"

func recoveryServiceFor(t *testing.T, passwordHash string, recoveryCodeHash string) *AuthService {
	t.Helper()
	repo := &stubAuthUserRepo{emailMatches: []models.User{{
		ID:               21,
		Email:            "owner@example.com",
		Role:             models.RoleOwner,
		LocalAuthEnabled: true,
		PasswordHash:     passwordHash,
		RecoveryCodeHash: recoveryCodeHash,
	}}}
	service := NewAuthService(repo)
	service.ConfigureSessionEpoch(testSessionEpoch)
	return service
}

// TestRecoveryResetComparesThePasswordAsTypedWithATrimmedLegacyFallback drives
// the reset service, not just the lookup: a padded password set as typed passes,
// its trimmed form does not, and a legacy trimmed hash accepts the padded input.
func TestRecoveryResetComparesThePasswordAsTypedWithATrimmedLegacyFallback(t *testing.T) {
	codeHash := mintBcryptHashAtCost(t, NormalizeRecoveryCode(recoveryTestCode), bcrypt.MinCost)
	paddedHash := mintBcryptHashAtCost(t, paddedPassword, bcrypt.MinCost)
	legacyHash := mintBcryptHashAtCost(t, trimmedPassword, bcrypt.MinCost)
	now := time.Date(2026, time.March, 1, 10, 0, 0, 0, time.UTC)

	start := func(hash string, password string) error {
		auth := recoveryServiceFor(t, hash, codeHash)
		service := NewPasswordResetService(auth, NewAttemptLimiter())
		_, err := service.StartRecovery(context.Background(), []byte("test-secret"), "127.0.0.1", "owner@example.com", recoveryTestCode, password, now, 30*time.Minute)
		return err
	}

	if err := start(paddedHash, paddedPassword); err != nil {
		t.Fatalf("a password set with padding must pass the recovery reset as typed, got %v", err)
	}
	if err := start(paddedHash, trimmedPassword); !errors.Is(err, ErrPasswordRecoveryCodeInvalid) {
		t.Fatalf("the trimmed form of a padded password must be refused, got %v", err)
	}
	if err := start(legacyHash, paddedPassword); err != nil {
		t.Fatalf("a legacy trimmed hash must accept the padded input, got %v", err)
	}
}

// TestRecoveryLookupEqualizerSpendsOneComparisonPerPasswordCandidate: the
// no-account branch of the reset spends the code compare and one password
// compare per candidate.
func TestRecoveryLookupEqualizerSpendsOneComparisonPerPasswordCandidate(t *testing.T) {
	normalizedCode := NormalizeRecoveryCode(recoveryTestCode)
	recorded := withEqualizerCompareRecorder(t)

	missing := NewAuthService(&stubAuthUserRepo{})
	if _, err := missing.FindUserByEmailRecoveryCodeAndPassword(context.Background(), "nobody@example.com", recoveryTestCode, paddedPassword); !errors.Is(err, ErrRecoveryCodeNotFound) {
		t.Fatalf("expected ErrRecoveryCodeNotFound, got %v", err)
	}

	want := []equalizerCompare{
		{hash: recoveryCodeTimingEqualizationHash, operand: normalizedCode},
		{hash: credentialsTimingEqualizationHash, operand: paddedPassword},
		{hash: credentialsTimingEqualizationHash, operand: trimmedPassword},
	}
	if !reflect.DeepEqual(*recorded, want) {
		t.Fatalf("the unknown-address reset spent %d comparisons %v, want the code compare and one per password candidate (%d)", len(*recorded), *recorded, len(want))
	}
}

// TestRecoveryLookupAccountsEqualWorkOnAPaddedPasswordWhateverMatched covers the
// work parity of the existing-account branch for a padded input, in the case a
// short-circuit would break: the password matches (as typed) while the code is
// wrong. Both candidates must still be compared, or "right password, wrong code"
// is cheaper than "wrong password" and tells a guesser the password.
func TestRecoveryLookupAccountsEqualWorkOnAPaddedPasswordWhateverMatched(t *testing.T) {
	const wrongCode = "OVUM-ZZZZ-2222-YYYY"
	staleCodeHash := mintBcryptHashAtCost(t, NormalizeRecoveryCode(recoveryTestCode), bcrypt.DefaultCost)
	stalePasswordHash := mintBcryptHashAtCost(t, paddedPassword, bcrypt.DefaultCost)

	ledger := &bcryptWorkLedger{}
	withTopUpCompareLedger(t, ledger)
	withEqualizerCompareLedger(t, ledger)

	missing := NewAuthService(&stubAuthUserRepo{})
	if _, err := missing.FindUserByEmailRecoveryCodeAndPassword(context.Background(), "nobody@example.com", wrongCode, paddedPassword); !errors.Is(err, ErrRecoveryCodeNotFound) {
		t.Fatalf("expected ErrRecoveryCodeNotFound, got %v", err)
	}
	missingUnits := ledger.drain()
	if want := 3 * bcryptWorkUnits(passwordHashCost); missingUnits != want {
		t.Fatalf("the unknown-address reset accounts to %d work units for a padded password, want %d", missingUnits, want)
	}

	existing := recoveryServiceFor(t, stalePasswordHash, staleCodeHash)
	if _, err := existing.FindUserByEmailRecoveryCodeAndPassword(context.Background(), "owner@example.com", wrongCode, paddedPassword); !errors.Is(err, ErrRecoveryCodeNotFound) {
		t.Fatalf("expected ErrRecoveryCodeNotFound for a wrong code, got %v", err)
	}
	existingUnits := ledger.drain() +
		bcryptWorkUnits(mustBcryptCost(t, staleCodeHash)) +
		2*bcryptWorkUnits(mustBcryptCost(t, stalePasswordHash))
	if existingUnits != missingUnits {
		t.Fatalf("a right padded password with a wrong code accounts to %d work units, an unknown address to %d: the cheaper branch confirms the password or the account",
			existingUnits, missingUnits)
	}
}

// TestSettingsReauthComparesThePasswordAsTypedWithATrimmedLegacyFallback covers
// the current-password check shared by the erasure gates and the 2FA disable.
func TestSettingsReauthComparesThePasswordAsTypedWithATrimmedLegacyFallback(t *testing.T) {
	service := NewSettingsService(nil)
	paddedHash := mintBcryptHashAtCost(t, paddedPassword, bcrypt.MinCost)
	legacyHash := mintBcryptHashAtCost(t, trimmedPassword, bcrypt.MinCost)

	if err := service.ValidateCurrentPassword(localPasswordUser(paddedHash), paddedPassword); err != nil {
		t.Fatalf("a padded password must re-authenticate as typed, got %v", err)
	}
	if err := service.ValidateCurrentPassword(localPasswordUser(paddedHash), trimmedPassword); !errors.Is(err, ErrSettingsPasswordInvalid) {
		t.Fatalf("the trimmed form of a padded password must be refused, got %v", err)
	}
	if err := service.ValidateCurrentPassword(localPasswordUser(legacyHash), paddedPassword); err != nil {
		t.Fatalf("a legacy trimmed hash must accept the padded input, got %v", err)
	}
}

func TestSettingsReauthEqualizerSpendsOneComparisonPerCandidateForNoLocalPassword(t *testing.T) {
	for _, testCase := range []struct {
		name string
		run  func(*SettingsService) error
	}{
		{"current-password check", func(service *SettingsService) error {
			return service.ValidateCurrentPassword(localPasswordUser(""), paddedPassword)
		}},
		{"password change", func(service *SettingsService) error {
			return service.ValidatePasswordChange(localPasswordUser(""), paddedPassword, "NewPass1x", "NewPass1x")
		}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			recorded := withEqualizerCompareRecorder(t)

			if err := testCase.run(NewSettingsService(nil)); !errors.Is(err, ErrSettingsLocalPasswordNotSet) {
				t.Fatalf("expected ErrSettingsLocalPasswordNotSet, got %v", err)
			}
			want := []equalizerCompare{
				{hash: credentialsTimingEqualizationHash, operand: paddedPassword},
				{hash: credentialsTimingEqualizationHash, operand: trimmedPassword},
			}
			if !reflect.DeepEqual(*recorded, want) {
				t.Fatalf("the no-local-password refusal spent %v, want one comparison per candidate %v", *recorded, want)
			}
		})
	}
}

func TestSettingsReauthAccountsEqualWorkOnAPaddedInput(t *testing.T) {
	const submitted = " WrongGuess1! "
	staleHash := mintBcryptHashAtCost(t, "CorrectHorse1!", bcrypt.DefaultCost)
	staleCost := mustBcryptCost(t, staleHash)
	service := NewSettingsService(nil)
	ledger := withSettingsReauthWorkLedger(t)

	if err := service.ValidateCurrentPassword(localPasswordUser(""), submitted); !errors.Is(err, ErrSettingsLocalPasswordNotSet) {
		t.Fatalf("expected ErrSettingsLocalPasswordNotSet, got %v", err)
	}
	noPassword := ledger.drain()
	if want := 2 * bcryptWorkUnits(passwordHashCost); noPassword != want {
		t.Fatalf("the no-local-password refusal accounts to %d work units for a padded input, want %d", noPassword, want)
	}

	if err := service.ValidateCurrentPassword(localPasswordUser(staleHash), submitted); !errors.Is(err, ErrSettingsPasswordInvalid) {
		t.Fatalf("expected ErrSettingsPasswordInvalid, got %v", err)
	}
	wrong := ledger.drain() + 2*bcryptWorkUnits(staleCost)
	if wrong != noPassword {
		t.Fatalf("a wrong padded password against a cost-%d hash accounts to %d work units, the no-local-password refusal to %d", staleCost, wrong, noPassword)
	}
}

func TestPasswordChangeJudgesTheNewPasswordAsTypedAndComparesTheMatchedCurrentOne(t *testing.T) {
	service := NewSettingsService(nil)
	legacyHash := mintBcryptHashAtCost(t, trimmedPassword, bcrypt.MinCost)

	// The legacy account holds the trimmed form: typing it padded and asking for
	// the trimmed form as the new password is "the same password".
	if err := service.ValidatePasswordChange(localPasswordUser(legacyHash), paddedPassword, trimmedPassword, trimmedPassword); !errors.Is(err, ErrSettingsNewPasswordMustDiffer) {
		t.Fatalf("expected ErrSettingsNewPasswordMustDiffer, got %v", err)
	}
	// A new password differing only by padding is a different password.
	if err := service.ValidatePasswordChange(localPasswordUser(legacyHash), trimmedPassword, " Newpass1 ", " Newpass1 "); err != nil {
		t.Fatalf("a padded new password must be accepted as typed, got %v", err)
	}
	if err := service.ValidatePasswordChange(localPasswordUser(legacyHash), trimmedPassword, " Newpass1 ", "Newpass1"); !errors.Is(err, ErrSettingsPasswordMismatch) {
		t.Fatalf("a confirmation that differs only by padding must mismatch, got %v", err)
	}
}

func TestPasswordChangeRefusesANewPasswordTheTrimmedFallbackWouldBridge(t *testing.T) {
	service := NewSettingsService(nil)
	paddedHash := mintBcryptHashAtCost(t, paddedPassword, bcrypt.MinCost)
	trimmedHash := mintBcryptHashAtCost(t, trimmedPassword, bcrypt.MinCost)

	// Stored " Pass1word ": its trimmed form is no new password.
	if err := service.ValidatePasswordChange(localPasswordUser(paddedHash), paddedPassword, trimmedPassword, trimmedPassword); !errors.Is(err, ErrSettingsNewPasswordMustDiffer) {
		t.Fatalf("padded -> trimmed: expected ErrSettingsNewPasswordMustDiffer, got %v", err)
	}
	// Stored "Pass1word": padding it is no new password either.
	if err := service.ValidatePasswordChange(localPasswordUser(trimmedHash), trimmedPassword, paddedPassword, paddedPassword); !errors.Is(err, ErrSettingsNewPasswordMustDiffer) {
		t.Fatalf("trimmed -> padded: expected ErrSettingsNewPasswordMustDiffer, got %v", err)
	}
	// Moving the padding to the other edge is a different password: neither
	// form signs in with the other.
	if err := service.ValidatePasswordChange(localPasswordUser(mintBcryptHashAtCost(t, " Zq4mLamp", bcrypt.MinCost)), " Zq4mLamp", "Zq4mLamp ", "Zq4mLamp "); err != nil {
		t.Fatalf("leading -> trailing padding must be accepted, got %v", err)
	}
}

func TestMatchPasswordHashNeverMatchesACandidateBcryptWouldTruncate(t *testing.T) {
	stored := strings.Repeat("A", 70) + "a1"
	hash := mintBcryptHashAtCost(t, stored, bcrypt.MinCost)

	if _, ok := matchPasswordHash(hash, stored+"extra"); ok {
		t.Fatal("a candidate over 72 bytes matched by its first 72")
	}
	if matched, ok := matchPasswordHash(hash, " "+stored+" "); !ok || matched != stored {
		t.Fatalf("a padded 74-byte input must still reach its 72-byte trimmed form, got %q %v", matched, ok)
	}
	if matched, ok := matchPasswordHash(hash, stored); !ok || matched != stored {
		t.Fatalf("an exact 72-byte input must match, got %q %v", matched, ok)
	}
}

func TestPrepareLocalPasswordHashHashesThePasswordAsTyped(t *testing.T) {
	service := NewSettingsService(nil)
	hash, err := service.PrepareLocalPasswordHash(&models.User{ID: 5}, " Newpass1 ", " Newpass1 ")
	if err != nil {
		t.Fatalf("PrepareLocalPasswordHash: %v", err)
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(" Newpass1 ")) != nil {
		t.Fatal("the prepared hash must verify the password as typed")
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte("Newpass1")) == nil {
		t.Fatal("the prepared hash was made from the trimmed value")
	}
	if _, err := service.PrepareLocalPasswordHash(&models.User{ID: 5}, " Newpass1 ", "Newpass1"); !errors.Is(err, ErrSettingsPasswordMismatch) {
		t.Fatalf("a confirmation that differs only by padding must mismatch, got %v", err)
	}
}
