package services

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// MaxCustomSymptomsPerOwner bounds one account's custom symptoms, hidden ones
// included: a hidden row still exists and there is no delete. A restore creates
// its symptoms under the same bound, so an account inside it can restore its
// own export into an empty account. One already past it keeps every symptom and
// can still rename, hide and show them; it cannot add another, and its export,
// which lists them all, restores only into an account that has the surplus.
const MaxCustomSymptomsPerOwner = 200

var ErrInvalidSymptomID = errors.New("invalid symptom id")

var (
	ErrCustomSymptomLimit           = errors.New("custom symptom limit reached")
	ErrSymptomNameRequired          = errors.New("symptom name is required")
	ErrSymptomNameTooLong           = errors.New("symptom name is too long")
	ErrSymptomNameInvalidCharacters = errors.New("symptom name contains invalid characters")
	ErrInvalidSymptomColor          = errors.New("invalid symptom color")
	ErrSymptomNameAlreadyExists     = errors.New("symptom name already exists")
	ErrSymptomNotFound              = errors.New("symptom not found")
	ErrSymptomChangedElsewhere      = errors.New("symptom changed elsewhere")
	ErrBuiltinSymptomEditForbidden  = errors.New("built-in symptom cannot be edited")
	ErrBuiltinSymptomHideForbidden  = errors.New("built-in symptom cannot be hidden")
	ErrBuiltinSymptomShowForbidden  = errors.New("built-in symptom cannot be restored")
	ErrCreateSymptomFailed          = errors.New("create symptom failed")
	ErrUpdateSymptomFailed          = errors.New("update symptom failed")
	ErrArchiveSymptomFailed         = errors.New("archive symptom failed")
	ErrRestoreSymptomFailed         = errors.New("restore symptom failed")
)

type SymptomRepository interface {
	CountBuiltinByUser(ctx context.Context, userID uint) (int64, error)
	CountByUserAndIDs(ctx context.Context, userID uint, ids []uint) (int64, error)
	ListByUser(ctx context.Context, userID uint) ([]models.SymptomType, error)
	Create(ctx context.Context, symptom *models.SymptomType) error
	CreateBatch(ctx context.Context, symptoms []models.SymptomType) error
	FindByIDForUser(ctx context.Context, symptomID uint, userID uint) (models.SymptomType, error)
	Update(ctx context.Context, symptom *models.SymptomType) error
}

type SymptomService struct {
	symptoms         SymptomRepository
	reservedNameKeys map[string]struct{}
	runInTx          DayLogTxRunner
	txSymptoms       func(DayLogRepository) SymptomRepository
	// inCheckedTx: WithRepository scoped this service to a transaction its
	// caller already runs under the owner-session check.
	inCheckedTx bool
}

// legacyEntryPickerHiddenSymptoms names the builtins the day-entry picker keeps
// out of the list unless the day already carries them.
//
// It is keyed on models.BuiltinSymptom.Key — the identity the catalogue itself
// carries — rather than on a spelling of the display name. Keyed on a spelling
// it was silently short: the entry "moodswings" was looked up through a
// normalizer that lowercases and collapses whitespace runs but never removes
// them, so it matched nothing at all, and the set declared four symptoms hidden
// while three were. A key that names no builtin now fails
// TestEveryEntryPickerHiddenKeyNamesABuiltinSymptom instead of hiding nothing.
var legacyEntryPickerHiddenSymptoms = map[string]struct{}{
	"mood_swings":  {},
	"fatigue":      {},
	"irritability": {},
	"insomnia":     {},
}

type SymptomFrequency struct {
	Name      string
	Icon      string
	Count     int
	TotalDays int
}

func NewSymptomService(symptoms SymptomRepository, reservedBuiltinNames ...string) *SymptomService {
	return &SymptomService{
		symptoms:         symptoms,
		reservedNameKeys: builtinSymptomReservedNameKeys(reservedBuiltinNames),
	}
}

// OnCheckedTransaction is this service, with its reserved names, on symptoms:
// a repository on a transaction its caller already runs under the
// owner-session check. Its writes skip the unbound refusal on that promise, so
// it is for that handle only.
func (service *SymptomService) OnCheckedTransaction(symptoms SymptomRepository) *SymptomService {
	return &SymptomService{symptoms: symptoms, reservedNameKeys: service.reservedNameKeys, inCheckedTx: true}
}

// BindOwnerSessionTx runs the owner's catalogue writes in runInTx under the
// owner-session check (withinOwnerSessionTransaction): a create, edit, hide or
// restore authenticated before clear-data never commits after the wipe.
// txSymptoms is the symptom repository on the transaction's handle; a handle it
// yields none for is refused rather than written beside the transaction.
func (service *SymptomService) BindOwnerSessionTx(runInTx DayLogTxRunner, txSymptoms func(DayLogRepository) SymptomRepository) {
	service.runInTx = runInTx
	service.txSymptoms = txSymptoms
}

// withinOwnerSession runs fn on this service bound to the checked transaction's
// handle. Unbound (no runner) it runs fn on this service as it is only when
// OnCheckedTransaction scoped it to a checked transaction or the context carries no
// owner session (a unit test, an operator CLI); a request's owner session is
// refused (refuseUnboundOwnerSession).
func (service *SymptomService) withinOwnerSession(ctx context.Context, userID uint, fn func(*SymptomService) error) error {
	if service.runInTx == nil {
		if !service.inCheckedTx {
			if err := refuseUnboundOwnerSession(ctx); err != nil {
				return err
			}
		}
		return fn(service)
	}
	return withinOwnerSessionTransaction(ctx, service.runInTx, userID, func(tx DayLogRepository) error {
		var symptoms SymptomRepository
		if service.txSymptoms != nil {
			symptoms = service.txSymptoms(tx)
		}
		if symptoms == nil {
			return errOwnerTxHandleUnsupported
		}
		return fn(service.OnCheckedTransaction(symptoms))
	})
}

func (service *SymptomService) CreateSymptomForUser(ctx context.Context, userID uint, name string, icon string, color string) (models.SymptomType, error) {
	var symptom models.SymptomType
	err := service.withinOwnerSession(ctx, userID, func(txService *SymptomService) error {
		var err error
		symptom, err = txService.createSymptom(ctx, userID, name, icon, color)
		return err
	})
	if err != nil {
		return models.SymptomType{}, err
	}
	return symptom, nil
}

func (service *SymptomService) createSymptom(ctx context.Context, userID uint, name string, icon string, color string) (models.SymptomType, error) {
	normalized, err := service.normalizeCustomSymptomInput(ctx, userID, 0, name, icon, color, defaultSymptomColor)
	if err != nil {
		if isSymptomValidationError(err) {
			return models.SymptomType{}, err
		}
		return models.SymptomType{}, fmt.Errorf("%w: %v", ErrCreateSymptomFailed, err)
	}
	// Two creates of one owner cannot both read the last free place: each runs in
	// a transaction that has locked the owner row (withinOwnerSession).
	if err := service.ensureCustomSymptomCapacity(ctx, userID); err != nil {
		return models.SymptomType{}, err
	}

	if err := service.symptoms.Create(ctx, &normalized); err != nil {
		if isSymptomNameConstraintViolation(err) {
			return models.SymptomType{}, ErrSymptomNameAlreadyExists
		}
		return models.SymptomType{}, fmt.Errorf("%w: %v", ErrCreateSymptomFailed, err)
	}
	return normalized, nil
}

func (service *SymptomService) ensureCustomSymptomCapacity(ctx context.Context, userID uint) error {
	symptoms, err := service.symptoms.ListByUser(ctx, userID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCreateSymptomFailed, err)
	}
	custom := 0
	for _, symptom := range symptoms {
		if !symptom.IsBuiltin {
			custom++
		}
	}
	if custom >= MaxCustomSymptomsPerOwner {
		return ErrCustomSymptomLimit
	}
	return nil
}

// isSymptomNameConstraintViolation reports whether a symptom write was refused
// by the database's own per-owner name index.
//
// ensureSymptomNameAvailable reads the catalogue and the write happens after
// it, so between the two another request can claim the name — the loser then
// arrives at storage with a decision that was true when it was made. The index
// added in migration 037 is what refuses it, and symptom_types carries no other
// unique constraint besides its primary key, whose values this layer never
// supplies. The shape of the error is the persistence layer's, matched
// structurally the way the registration path already matches it, so this
// package keeps its distance from the driver.
func isSymptomNameConstraintViolation(err error) bool {
	var uniqueErr interface{ UniqueConstraint() string }
	return errors.As(err, &uniqueErr)
}

func (service *SymptomService) UpdateSymptomForUser(ctx context.Context, userID uint, symptomID uint, name string, icon string, color string) (models.SymptomType, error) {
	return service.UpdateSymptomFromPage(ctx, userID, symptomID, name, icon, color, SymptomShown{})
}

// UpdateSymptomFromPage is UpdateSymptomForUser for a write that says what its
// form showed (SymptomShown); the stored values are read and judged inside the
// write's own transaction.
func (service *SymptomService) UpdateSymptomFromPage(ctx context.Context, userID uint, symptomID uint, name string, icon string, color string, shown SymptomShown) (models.SymptomType, error) {
	var symptom models.SymptomType
	err := service.withinOwnerSession(ctx, userID, func(txService *SymptomService) error {
		var err error
		symptom, err = txService.updateSymptom(ctx, userID, symptomID, name, icon, color, shown)
		return err
	})
	if err != nil {
		return models.SymptomType{}, err
	}
	return symptom, nil
}

func (service *SymptomService) updateSymptom(ctx context.Context, userID uint, symptomID uint, name string, icon string, color string, shown SymptomShown) (models.SymptomType, error) {
	symptom, err := service.symptoms.FindByIDForUser(ctx, symptomID, userID)
	if err != nil {
		return models.SymptomType{}, fmt.Errorf("%w: %v", ErrSymptomNotFound, err)
	}
	if symptom.IsBuiltin {
		return models.SymptomType{}, ErrBuiltinSymptomEditForbidden
	}

	nameEdit := newSymptomFieldEdit(shown.Name, name, symptom.Name)
	iconEdit := newSymptomFieldEdit(shown.Icon, icon, symptom.Icon)
	normalized, err := service.normalizeCustomSymptomInput(ctx, userID, symptom.ID, nameEdit.value, iconEdit.value, color, symptom.Color)
	if err != nil {
		if isSymptomValidationError(err) {
			return models.SymptomType{}, err
		}
		return models.SymptomType{}, fmt.Errorf("%w: %v", ErrUpdateSymptomFailed, err)
	}
	if err := applySymptomEdit(&symptom, nameEdit, iconEdit, normalized); err != nil {
		return models.SymptomType{}, err
	}

	if err := service.symptoms.Update(ctx, &symptom); err != nil {
		if isSymptomNameConstraintViolation(err) {
			return models.SymptomType{}, ErrSymptomNameAlreadyExists
		}
		return models.SymptomType{}, fmt.Errorf("%w: %v", ErrUpdateSymptomFailed, err)
	}
	return symptom, nil
}

func (service *SymptomService) ArchiveSymptomForUser(ctx context.Context, userID uint, symptomID uint, archivedAt time.Time) error {
	return service.ArchiveSymptomFromPage(ctx, userID, symptomID, nil, archivedAt)
}

// ArchiveSymptomFromPage is ArchiveSymptomForUser for a page that says which name
// it showed: a symptom renamed since is another one to the person hiding it.
func (service *SymptomService) ArchiveSymptomFromPage(ctx context.Context, userID uint, symptomID uint, shownName *string, archivedAt time.Time) error {
	return service.withinOwnerSession(ctx, userID, func(txService *SymptomService) error {
		return txService.archiveSymptom(ctx, userID, symptomID, shownName, archivedAt)
	})
}

func (service *SymptomService) archiveSymptom(ctx context.Context, userID uint, symptomID uint, shownName *string, archivedAt time.Time) error {
	symptom, err := service.symptoms.FindByIDForUser(ctx, symptomID, userID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSymptomNotFound, err)
	}
	if symptom.IsBuiltin {
		return ErrBuiltinSymptomHideForbidden
	}
	if shownName != nil && *shownName != symptom.Name {
		return ErrSymptomChangedElsewhere
	}
	if symptom.ArchivedAt != nil {
		return nil
	}

	archivedAt = archivedAt.UTC()
	symptom.ArchivedAt = &archivedAt
	if err := service.symptoms.Update(ctx, &symptom); err != nil {
		return fmt.Errorf("%w: %v", ErrArchiveSymptomFailed, err)
	}
	return nil
}

func (service *SymptomService) RestoreSymptomForUser(ctx context.Context, userID uint, symptomID uint) error {
	return service.RestoreSymptomFromPage(ctx, userID, symptomID, nil)
}

// RestoreSymptomFromPage is to RestoreSymptomForUser what ArchiveSymptomFromPage
// is to ArchiveSymptomForUser.
func (service *SymptomService) RestoreSymptomFromPage(ctx context.Context, userID uint, symptomID uint, shownName *string) error {
	return service.withinOwnerSession(ctx, userID, func(txService *SymptomService) error {
		return txService.restoreSymptom(ctx, userID, symptomID, shownName)
	})
}

func (service *SymptomService) restoreSymptom(ctx context.Context, userID uint, symptomID uint, shownName *string) error {
	symptom, err := service.symptoms.FindByIDForUser(ctx, symptomID, userID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSymptomNotFound, err)
	}
	if symptom.IsBuiltin {
		return ErrBuiltinSymptomShowForbidden
	}
	if shownName != nil && *shownName != symptom.Name {
		return ErrSymptomChangedElsewhere
	}
	if symptom.ArchivedAt == nil {
		return nil
	}
	if err := service.ensureSymptomNameAvailable(ctx, userID, symptom.ID, symptom.Name); err != nil {
		if isSymptomValidationError(err) {
			return err
		}
		return fmt.Errorf("%w: %v", ErrRestoreSymptomFailed, err)
	}

	symptom.ArchivedAt = nil
	if err := service.symptoms.Update(ctx, &symptom); err != nil {
		if isSymptomNameConstraintViolation(err) {
			return ErrSymptomNameAlreadyExists
		}
		return fmt.Errorf("%w: %v", ErrRestoreSymptomFailed, err)
	}
	return nil
}

func isSymptomValidationError(err error) bool {
	return errors.Is(err, ErrSymptomNameRequired) ||
		errors.Is(err, ErrSymptomNameTooLong) ||
		errors.Is(err, ErrSymptomNameInvalidCharacters) ||
		errors.Is(err, ErrInvalidSymptomColor) ||
		errors.Is(err, ErrSymptomNameAlreadyExists) ||
		errors.Is(err, ErrBuiltinSymptomEditForbidden)
}

func (service *SymptomService) CalculateFrequencies(ctx context.Context, userID uint, logs []models.DailyLog) ([]SymptomFrequency, error) {
	if len(logs) == 0 {
		return []SymptomFrequency{}, nil
	}
	totalDays := len(logs)

	counts := make(map[uint]int)
	for _, logEntry := range logs {
		for _, id := range uniqueSymptomIDs(logEntry.SymptomIDs) {
			counts[id]++
		}
	}
	if len(counts) == 0 {
		return []SymptomFrequency{}, nil
	}

	symptoms, err := service.FetchSymptoms(ctx, userID)
	if err != nil {
		return nil, err
	}

	symptomByID := make(map[uint]models.SymptomType, len(symptoms))
	for _, symptom := range symptoms {
		symptomByID[symptom.ID] = symptom
	}

	result := make([]SymptomFrequency, 0, len(counts))
	for id, count := range counts {
		if symptom, ok := symptomByID[id]; ok {
			result = append(result, SymptomFrequency{
				Name:      symptom.Name,
				Icon:      symptom.Icon,
				Count:     count,
				TotalDays: totalDays,
			})
		}
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].Count == result[j].Count {
			return result[i].Name < result[j].Name
		}
		return result[i].Count > result[j].Count
	})

	return result, nil
}

// SeedBuiltinSymptoms has no caller in the application: registration seeds the
// catalogue with the account row in one transaction, and every later path goes
// through EnsureBuiltinSymptoms and ensureBuiltinSymptomsListed. It is left
// exactly as it was rather than taught the per-owner name index's refusal
// policy, because unreachable handling is handling nobody can hold to anything
// — a caller wired in later has to adopt ensureBuiltinSymptomsListed's rule
// (swallow a constraint refusal only once a re-read shows the work is done) as
// part of wiring it.
func (service *SymptomService) SeedBuiltinSymptoms(ctx context.Context, userID uint) error {
	count, err := service.symptoms.CountBuiltinByUser(ctx, userID)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	return service.symptoms.CreateBatch(ctx, BuiltinSymptomRecordsForUser(userID))
}

func (service *SymptomService) EnsureBuiltinSymptoms(ctx context.Context, userID uint) error {
	_, err := service.ensureBuiltinSymptomsListed(ctx, userID)
	return err
}

// ensureBuiltinSymptomsListed lists the user's symptoms, creating any missing
// builtins first, and returns the up-to-date list. When nothing was missing,
// it reuses the list already fetched for the check instead of re-querying.
func (service *SymptomService) ensureBuiltinSymptomsListed(ctx context.Context, userID uint) ([]models.SymptomType, error) {
	existing, err := service.symptoms.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}

	missing := MissingBuiltinSymptomsForUser(userID, symptomNameKeySet(existing))
	if len(missing) == 0 {
		return existing, nil
	}
	createErr := service.symptoms.CreateBatch(ctx, missing)
	if createErr != nil && !isSymptomNameConstraintViolation(createErr) {
		return nil, createErr
	}

	refreshed, err := service.symptoms.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if createErr == nil {
		return refreshed, nil
	}

	// This is a READ path — a page load that happens to notice a builtin is
	// absent — and it is the most reachable half of the duplicate-name class:
	// two loads for one account both list, both compute the same missing set
	// and both insert it. The loser is refused by the per-owner name index, and
	// the right answer for it is the catalogue the winner wrote, not an error
	// on a request that only wanted to read.
	//
	// That is the ONLY refusal this path may swallow, and the re-list is what
	// tells the two apart. A collision it cannot explain — a builtin whose name
	// the schema will never accept for this account — is permanent, and
	// discarding it here would repeat on every page load, return a catalogue
	// silently short that builtin, and report nothing at all, where before the
	// index existed the write error surfaced.
	if len(MissingBuiltinSymptomsForUser(userID, symptomNameKeySet(refreshed))) > 0 {
		return nil, createErr
	}
	return refreshed, nil
}

// symptomNameKeySet indexes a stored catalogue by the service's normalized name
// key, which is what decides whether a builtin counts as already present.
func symptomNameKeySet(symptoms []models.SymptomType) map[string]struct{} {
	keys := make(map[string]struct{}, len(symptoms))
	for _, symptom := range symptoms {
		key := normalizeSymptomNameKey(symptom.Name)
		if key != "" {
			keys[key] = struct{}{}
		}
	}
	return keys
}

func (service *SymptomService) FetchSymptoms(ctx context.Context, userID uint) ([]models.SymptomType, error) {
	symptoms, err := service.ensureBuiltinSymptomsListed(ctx, userID)
	if err != nil {
		return nil, err
	}
	SortSymptomsByBuiltinAndName(symptoms)
	return symptoms, nil
}

func (service *SymptomService) FetchPickerSymptoms(ctx context.Context, userID uint, selectedIDs []uint) ([]models.SymptomType, error) {
	symptoms, err := service.FetchSymptoms(ctx, userID)
	if err != nil {
		return nil, err
	}

	selected := make(map[uint]struct{}, len(selectedIDs))
	for _, id := range selectedIDs {
		selected[id] = struct{}{}
	}

	filtered := make([]models.SymptomType, 0, len(symptoms))
	for _, symptom := range symptoms {
		_, isSelected := selected[symptom.ID]
		if shouldHideSymptomFromEntryPicker(symptom) && !isSelected {
			continue
		}
		if symptom.IsActive() {
			filtered = append(filtered, symptom)
			continue
		}
		if isSelected {
			filtered = append(filtered, symptom)
		}
	}
	return filtered, nil
}

func (service *SymptomService) ValidateSymptomIDs(ctx context.Context, userID uint, ids []uint) ([]uint, error) {
	if len(ids) == 0 {
		return []uint{}, nil
	}

	unique := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		unique[id] = struct{}{}
	}
	filtered := make([]uint, 0, len(unique))
	for id := range unique {
		filtered = append(filtered, id)
	}

	matched, err := service.symptoms.CountByUserAndIDs(ctx, userID, filtered)
	if err != nil {
		return nil, err
	}
	if int(matched) != len(filtered) {
		return nil, ErrInvalidSymptomID
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i] < filtered[j] })
	return filtered, nil
}

func (service *SymptomService) normalizeCustomSymptomInput(ctx context.Context, userID uint, excludeID uint, name string, icon string, color string, fallbackColor string) (models.SymptomType, error) {
	normalizedName, err := normalizeSymptomNameInput(name)
	if err != nil {
		return models.SymptomType{}, err
	}
	normalizedColor, err := resolveSymptomColorInput(color, fallbackColor)
	if err != nil {
		return models.SymptomType{}, err
	}
	normalizedIcon, err := normalizeSymptomIconInput(icon)
	if err != nil {
		return models.SymptomType{}, err
	}

	if err := service.ensureSymptomNameAvailable(ctx, userID, excludeID, normalizedName); err != nil {
		return models.SymptomType{}, err
	}

	return models.SymptomType{
		UserID:    userID,
		Name:      normalizedName,
		Icon:      normalizedIcon,
		Color:     normalizedColor,
		IsBuiltin: false,
	}, nil
}

func (service *SymptomService) ensureSymptomNameAvailable(ctx context.Context, userID uint, excludeID uint, name string) error {
	if _, reserved := service.reservedNameKeys[normalizeSymptomNameKey(name)]; reserved {
		return ErrSymptomNameAlreadyExists
	}

	symptoms, err := service.symptoms.ListByUser(ctx, userID)
	if err != nil {
		return err
	}

	targetKey := normalizeSymptomNameKey(name)
	for _, symptom := range symptoms {
		if excludeID != 0 && symptom.ID == excludeID {
			continue
		}
		if normalizeSymptomNameKey(symptom.Name) == targetKey {
			return ErrSymptomNameAlreadyExists
		}
	}

	return nil
}

func builtinSymptomReservedNameKeys(extra []string) map[string]struct{} {
	keys := make(map[string]struct{})
	for _, symptom := range models.DefaultBuiltinSymptoms() {
		keys[normalizeSymptomNameKey(symptom.Name)] = struct{}{}
	}
	for _, name := range extra {
		key := normalizeSymptomNameKey(name)
		if key == "" {
			continue
		}
		keys[key] = struct{}{}
	}
	return keys
}

func shouldHideSymptomFromEntryPicker(symptom models.SymptomType) bool {
	if !symptom.IsBuiltin {
		return false
	}
	builtin, known := builtinSymptomByName(symptom.Name)
	if !known {
		return false
	}
	_, hidden := legacyEntryPickerHiddenSymptoms[builtin.Key]
	return hidden
}

func BuiltinSymptomRecordsForUser(userID uint) []models.SymptomType {
	builtin := models.DefaultBuiltinSymptoms()
	records := make([]models.SymptomType, 0, len(builtin))
	for _, symptom := range builtin {
		records = append(records, models.SymptomType{
			UserID:    userID,
			Name:      symptom.Name,
			Icon:      symptom.Icon,
			Color:     symptom.Color,
			IsBuiltin: true,
		})
	}
	return records
}

func MissingBuiltinSymptomsForUser(userID uint, existingByName map[string]struct{}) []models.SymptomType {
	missing := make([]models.SymptomType, 0)
	for _, symptom := range models.DefaultBuiltinSymptoms() {
		key := normalizeSymptomNameKey(symptom.Name)
		if _, ok := existingByName[key]; ok {
			continue
		}
		missing = append(missing, models.SymptomType{
			UserID:    userID,
			Name:      symptom.Name,
			Icon:      symptom.Icon,
			Color:     symptom.Color,
			IsBuiltin: true,
		})
	}
	return missing
}

func SortSymptomsByBuiltinAndName(symptoms []models.SymptomType) {
	builtinOrder := builtinSymptomOrderMap()

	sort.Slice(symptoms, func(i, j int) bool {
		left := symptoms[i]
		right := symptoms[j]
		if left.IsBuiltin != right.IsBuiltin {
			return left.IsBuiltin
		}
		if left.IsBuiltin && right.IsBuiltin {
			leftIndex, leftHas := builtinOrder[normalizeSymptomNameKey(left.Name)]
			rightIndex, rightHas := builtinOrder[normalizeSymptomNameKey(right.Name)]
			switch {
			case leftHas && rightHas && leftIndex != rightIndex:
				return leftIndex < rightIndex
			case leftHas != rightHas:
				return leftHas
			}
		}
		return normalizeSymptomNameKey(left.Name) < normalizeSymptomNameKey(right.Name)
	})
}

func builtinSymptomOrderMap() map[string]int {
	order := make(map[string]int)
	for index, symptom := range models.DefaultBuiltinSymptoms() {
		order[normalizeSymptomNameKey(symptom.Name)] = index
	}
	return order
}
