package api

import (
	"encoding/json"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// dayBaseKeyPrefix marks the base a partial write sends beside its values: for
// a field it changes, base_<field> carries the value the edit was based on —
// what the page was rendered with — under the same encoding as the field
// itself (base_is_period, base_mood, base_symptom_ids, …), on either transport.
const dayBaseKeyPrefix = "base_"

// parseDayPayload reads one day write off the wire. A field named in hidden is
// not read at all in the form branch: the account keeps it out of the day form,
// so whatever arrives under that name is not this write's subject.
//
// Only for the temperature does the skip decide the day. Reading that field IS
// a parse, and a parse can refuse: "abc" or 1e400 answers an error right here,
// before the save could replace the field with the value already stored
// (mergePreservedDayEntryInput), and no range check downstream ever sees it.
// For the other four a read could at worst be neutralised one layer later
// (services.dropPreservedDayEntryFields), and they are skipped anyway so that
// "a hidden field is not read" stays one rule instead of a temperature
// exception every reader has to rediscover.
//
// formBody is the transport condition, resolved once by the caller; which
// fields are hidden, and why a JSON body has none: hiddenDayFields. Regression:
// TestParseDayPayloadSkipsEveryFieldTheAccountHides,
// TestUpsertDayDoesNotReadAHiddenTemperatureField.
func parseDayPayload(c fiber.Ctx, user *models.User, formBody bool, hidden preservedDayFields) (dayPayload, error) {
	return parseDayPayloadUnderPrefix(c, user, formBody, hidden, "")
}

// parseDayPayloadBase reads the base of a partial write: every day field again,
// under its key prefixed with dayBaseKeyPrefix, by the same reader as the values
// — so a base is decoded, unit-converted and skipped for a hidden field exactly
// as its value is, and a field added to the payload gains a base with it. The
// fields it reports are the ones the body sends a base for.
func parseDayPayloadBase(c fiber.Ctx, user *models.User, formBody bool, hidden preservedDayFields) (dayPayload, services.DayEntryFields, error) {
	payload, err := parseDayPayloadUnderPrefix(c, user, formBody, hidden, dayBaseKeyPrefix)
	if err != nil {
		return dayPayload{}, services.DayEntryFields{}, err
	}
	fields, err := parseDayPayloadFieldsUnderPrefix(c, formBody, hidden, dayBaseKeyPrefix)
	if err != nil {
		return dayPayload{}, services.DayEntryFields{}, err // codecov:ignore -- the payload read above decoded the same prefixed members with the same decoder; a RawMessage target refuses nothing it accepted
	}
	return payload, fields, nil
}

// carriesDayBase reports whether a partial write sends any base, a hidden
// field's included.
func carriesDayBase(c fiber.Ctx, formBody bool) bool {
	fields, err := parseDayPayloadFieldsUnderPrefix(c, formBody, preservedDayFields{}, dayBaseKeyPrefix)
	return err == nil && fields != (services.DayEntryFields{})
}

// parseHiddenDayWrite reads what a page write states for the fields the account
// hides, which the reads above skip: the page was rendered before they were
// hidden. A hidden temperature takes its details with it, shown or not, since
// none is stored without a reading.
func parseHiddenDayWrite(c fiber.Ctx, user *models.User, formBody bool, hidden preservedDayFields) (services.PageHiddenDay, error) {
	if hidden == (preservedDayFields{}) {
		return services.PageHiddenDay{}, nil
	}
	posted, err := parseDayPayloadFields(c, formBody, preservedDayFields{})
	if err != nil {
		return services.PageHiddenDay{}, err // codecov:ignore -- only a form body hides a field, and its field read cannot fail
	}
	details := hidden.BBT || hidden.BBTDetails
	fields := services.DayEntryFields{
		SexActivity:     hidden.SexActivity && posted.SexActivity,
		BBT:             hidden.BBT && posted.BBT,
		BBTExcluded:     hidden.BBT && posted.BBTExcluded,
		BBTTime:         details && posted.BBTTime,
		BBTSite:         details && posted.BBTSite,
		NewThermometer:  details && posted.NewThermometer,
		CervicalMucus:   hidden.CervicalMucus && posted.CervicalMucus,
		MucusSensation:  hidden.CervicalMucus && posted.MucusSensation,
		MucusAppearance: hidden.CervicalMucus && posted.MucusAppearance,
		LHTest:          hidden.LHTest && posted.LHTest,
		CycleFactorKeys: hidden.CycleFactors && posted.CycleFactorKeys,
		Notes:           hidden.Notes && posted.Notes,
	}
	if fields == (services.DayEntryFields{}) {
		return services.PageHiddenDay{}, nil
	}
	payload, err := parseDayPayload(c, user, formBody, preservedDayFields{})
	if err != nil {
		return services.PageHiddenDay{}, err
	}
	return services.PageHiddenDay{
		Values: buildUpsertDayEntryInput(payload, nil, preservedDayFields{}),
		Fields: fields,
	}, nil
}

func parseDayPayloadUnderPrefix(c fiber.Ctx, user *models.User, formBody bool, hidden preservedDayFields, prefix string) (dayPayload, error) {
	payload := dayPayload{Flow: models.FlowNone, SymptomIDs: []uint{}}
	temperatureUnit := services.DefaultTemperatureUnit
	if user != nil {
		temperatureUnit = user.TemperatureUnit
	}

	if !formBody {
		if err := bindDayJSONUnderPrefix(c, prefix, &payload); err != nil {
			return payload, err
		}
		payload.BBT = services.ConvertDayBBTToStorage(payload.BBT, temperatureUnit)
	} else {
		var err error
		payload.IsPeriod = services.ParseBoolLike(formBodyValue(c, prefix+"is_period"))
		payload.ConfirmCycleStart = services.ParseBoolLike(formBodyValue(c, prefix+"cycle_start"))
		payload.PeriodFromStoredStart = services.ParseBoolLike(formBodyValue(c, prefix+"period_from_stored_start"))
		payload.Flow = strings.ToLower(strings.TrimSpace(formBodyValue(c, prefix+"flow")))
		payload.Mood, err = parseOptionalFormInt(formBodyValue(c, prefix+"mood"))
		if err != nil {
			return payload, err
		}
		if !hidden.SexActivity {
			payload.SexActivity = strings.ToLower(strings.TrimSpace(formBodyValue(c, prefix+"sex_activity")))
		}
		if !hidden.CervicalMucus {
			payload.CervicalMucus = strings.ToLower(strings.TrimSpace(formBodyValue(c, prefix+"cervical_mucus")))
			payload.MucusSensation = formBodyValue(c, prefix+"mucus_sensation")
			payload.MucusAppearance = formBodyValue(c, prefix+"mucus_appearance")
		}
		payload.PregnancyTest = strings.ToLower(strings.TrimSpace(formBodyValue(c, prefix+"pregnancy_test")))
		if !hidden.LHTest {
			payload.LHTest = strings.ToLower(strings.TrimSpace(formBodyValue(c, prefix+"lh_test")))
		}
		if !hidden.Notes {
			payload.Notes = strings.TrimSpace(formBodyValue(c, prefix+"notes"))
		}
		if !hidden.BBT {
			payload.BBT, err = services.ParseDayBBTRawWithUnit(formBodyValue(c, prefix+"bbt"), temperatureUnit)
			if err != nil {
				return payload, err
			}
			// The exclusion checkbox sits in the temperature's fieldset and is
			// hidden with it.
			payload.BBTExcluded = services.ParseBoolLike(formBodyValue(c, prefix+"bbt_excluded"))
		}
		// The measurement details show beside the temperature only when the
		// details setting is on; a form without them does not speak for them.
		if !hidden.BBTDetails {
			payload.BBTTime = formBodyValue(c, prefix+"bbt_time")
			payload.BBTSite = formBodyValue(c, prefix+"bbt_site")
			payload.NewThermometer = services.ParseBoolLike(formBodyValue(c, prefix+"new_thermometer"))
		}

		// symptom_ids stays deliberately lenient: an unparseable member of a
		// multi-value is dropped rather than refused, which is the tolerance a
		// checkbox group is posted with. That is intent, not the oversight
		// mood carried — pinned by
		// TestParseDayPayloadIgnoresOutOfRangeSymptomIDs.
		symptomRaw := c.RequestCtx().PostArgs().PeekMulti(prefix + "symptom_ids")
		for _, value := range symptomRaw {
			parsed, err := parseRequestUint(string(value))
			if err == nil {
				payload.SymptomIDs = append(payload.SymptomIDs, parsed)
			}
		}

		if !hidden.CycleFactors {
			cycleFactorRaw := c.RequestCtx().PostArgs().PeekMulti(prefix + "cycle_factor_keys")
			for _, value := range cycleFactorRaw {
				payload.CycleFactorKeys = append(payload.CycleFactorKeys, string(value))
			}
		}
	}

	payload.Flow = strings.ToLower(strings.TrimSpace(payload.Flow))
	if payload.Flow == "" {
		payload.Flow = models.FlowNone
	}
	// The enum values stay as sent, trimmed and lower-cased, so a value outside
	// the vocabulary is refused by the service with 400 — collapsed to none
	// here, it would erase the stored value (a recorded positive pregnancy test
	// among them, which lifts the prediction pause). An empty value defaults to
	// none, which a hidden, unread field relies on. An absent mucus pair half
	// stays empty, which the service reads as "not stated" (a write naming
	// neither maps cervical_mucus).
	payload.SexActivity = lowerTrimmedOr(payload.SexActivity, models.SexActivityNone)
	payload.CervicalMucus = lowerTrimmedOr(payload.CervicalMucus, models.CervicalMucusNone)
	payload.MucusSensation = strings.ToLower(strings.TrimSpace(payload.MucusSensation))
	payload.MucusAppearance = strings.ToLower(strings.TrimSpace(payload.MucusAppearance))
	payload.PregnancyTest = lowerTrimmedOr(payload.PregnancyTest, models.PregnancyTestNone)
	payload.LHTest = lowerTrimmedOr(payload.LHTest, models.LHTestNone)
	payload.Notes = strings.TrimSpace(payload.Notes)
	// The details are validated strictly: a time that is not HH:MM or a site
	// outside the four is refused, never collapsed to "not recorded".
	bbtTime, err := services.ParseDayBBTTime(payload.BBTTime)
	if err != nil {
		return payload, err
	}
	payload.BBTTimeMinutes = bbtTime
	if !services.IsValidDayBBTSite(payload.BBTSite) {
		return payload, services.ErrInvalidDayBBTSite
	}
	payload.BBTSite = services.NormalizeDayBBTSite(payload.BBTSite)

	return payload, nil
}

func lowerTrimmedOr(value, empty string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return empty
	}
	return value
}

// bindDayJSONUnderPrefix decodes a JSON day body into target. With no prefix it
// is the ordinary bind; with one, only the members whose key carries it are
// decoded, under the key with the prefix removed, so base_mood is read exactly
// as mood is.
func bindDayJSONUnderPrefix(c fiber.Ctx, prefix string, target any) error {
	if prefix == "" {
		return c.Bind().Body(target)
	}
	body, err := dayJSONMembersUnderPrefix(c.Body(), prefix)
	if err != nil {
		return err
	}
	return c.App().Config().JSONDecoder(body, target)
}

// dayJSONMembersUnderPrefix re-encodes the members of a JSON object whose key
// starts with prefix, under the key without it.
func dayJSONMembersUnderPrefix(body []byte, prefix string) ([]byte, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(body, &members); err != nil {
		return nil, err
	}
	selected := make(map[string]json.RawMessage, len(members))
	for key, value := range members {
		if name, found := strings.CutPrefix(key, prefix); found {
			selected[name] = value
		}
	}
	return json.Marshal(selected)
}

// dayPayloadPresence decodes which day fields a JSON body names. It is decoded
// by the same JSON decoder, with the same wire keys, as dayPayload itself, so a
// key the bind reads into a field is the key that marks the field present: a
// RawMessage is set for any value, an explicit null included, and stays nil
// only when the key is absent.
type dayPayloadPresence struct {
	IsPeriod        json.RawMessage `json:"is_period"`
	Flow            json.RawMessage `json:"flow"`
	Mood            json.RawMessage `json:"mood"`
	SexActivity     json.RawMessage `json:"sex_activity"`
	BBT             json.RawMessage `json:"bbt"`
	BBTExcluded     json.RawMessage `json:"bbt_excluded"`
	BBTTime         json.RawMessage `json:"bbt_time"`
	BBTSite         json.RawMessage `json:"bbt_site"`
	NewThermometer  json.RawMessage `json:"new_thermometer"`
	CervicalMucus   json.RawMessage `json:"cervical_mucus"`
	MucusSensation  json.RawMessage `json:"mucus_sensation"`
	MucusAppearance json.RawMessage `json:"mucus_appearance"`
	PregnancyTest   json.RawMessage `json:"pregnancy_test"`
	LHTest          json.RawMessage `json:"lh_test"`
	CycleFactorKeys json.RawMessage `json:"cycle_factor_keys"`
	SymptomIDs      json.RawMessage `json:"symptom_ids"`
	Notes           json.RawMessage `json:"notes"`
}

// parseDayPayloadFields reports which day fields a partial write names. A JSON
// body names the keys it carries; null is a stated value and clears the field.
// A form body names the fields it posts, read from the same sources
// parseDayPayload reads each one from; form encoding cannot tell an omitted
// field from an empty one, so a posted empty field clears it, and an unchecked
// checkbox, which posts nothing, changes nothing — which is why the day forms
// post is_period=false explicitly to turn a period off. A field the account
// hides is never named, for the reason parseDayPayload never reads it: the day
// form does not speak for it, so the stored value stands.
func parseDayPayloadFields(c fiber.Ctx, formBody bool, hidden preservedDayFields) (services.DayEntryFields, error) {
	return parseDayPayloadFieldsUnderPrefix(c, formBody, hidden, "")
}

func parseDayPayloadFieldsUnderPrefix(c fiber.Ctx, formBody bool, hidden preservedDayFields, prefix string) (services.DayEntryFields, error) {
	if !formBody {
		var presence dayPayloadPresence
		// The payload read has already decoded these members with the same
		// decoder into a stricter target, and a RawMessage refuses no value
		// that target accepted; the refusal is kept so that a decoder change
		// fails closed instead of reading every field as absent.
		// codecov:ignore:start
		body := c.Body()
		if prefix != "" {
			var err error
			if body, err = dayJSONMembersUnderPrefix(body, prefix); err != nil {
				return services.DayEntryFields{}, err
			}
		}
		if err := c.App().Config().JSONDecoder(body, &presence); err != nil {
			return services.DayEntryFields{}, err
		}
		// codecov:ignore:end
		return services.DayEntryFields{
			IsPeriod:        presence.IsPeriod != nil,
			Flow:            presence.Flow != nil,
			Mood:            presence.Mood != nil,
			SexActivity:     presence.SexActivity != nil,
			BBT:             presence.BBT != nil,
			BBTExcluded:     presence.BBTExcluded != nil,
			BBTTime:         presence.BBTTime != nil,
			BBTSite:         presence.BBTSite != nil,
			NewThermometer:  presence.NewThermometer != nil,
			CervicalMucus:   presence.CervicalMucus != nil,
			MucusSensation:  presence.MucusSensation != nil,
			MucusAppearance: presence.MucusAppearance != nil,
			PregnancyTest:   presence.PregnancyTest != nil,
			LHTest:          presence.LHTest != nil,
			CycleFactorKeys: presence.CycleFactorKeys != nil,
			SymptomIDs:      presence.SymptomIDs != nil,
			Notes:           presence.Notes != nil,
		}, nil
	}

	postArgs := c.RequestCtx().PostArgs()
	return services.DayEntryFields{
		IsPeriod:        formValuePresent(c, prefix+"is_period"),
		Flow:            formValuePresent(c, prefix+"flow"),
		Mood:            formValuePresent(c, prefix+"mood"),
		SexActivity:     !hidden.SexActivity && formValuePresent(c, prefix+"sex_activity"),
		BBT:             !hidden.BBT && formValuePresent(c, prefix+"bbt"),
		BBTExcluded:     !hidden.BBT && formValuePresent(c, prefix+"bbt_excluded"),
		BBTTime:         !hidden.BBTDetails && formValuePresent(c, prefix+"bbt_time"),
		BBTSite:         !hidden.BBTDetails && formValuePresent(c, prefix+"bbt_site"),
		NewThermometer:  !hidden.BBTDetails && formValuePresent(c, prefix+"new_thermometer"),
		CervicalMucus:   !hidden.CervicalMucus && formValuePresent(c, prefix+"cervical_mucus"),
		MucusSensation:  !hidden.CervicalMucus && formValuePresent(c, prefix+"mucus_sensation"),
		MucusAppearance: !hidden.CervicalMucus && formValuePresent(c, prefix+"mucus_appearance"),
		PregnancyTest:   formValuePresent(c, prefix+"pregnancy_test"),
		LHTest:          !hidden.LHTest && formValuePresent(c, prefix+"lh_test"),
		CycleFactorKeys: !hidden.CycleFactors && postArgs.Has(prefix+"cycle_factor_keys"),
		SymptomIDs:      postArgs.Has(prefix + "symptom_ids"),
		Notes:           !hidden.Notes && formValuePresent(c, prefix+"notes"),
	}, nil
}

// formValuePresent reports whether key arrives in the form body: the
// urlencoded body or a multipart field, the two sources formBodyValue reads.
// The query string is never one — a day field the URL names is not part of the
// write, so it neither names a field nor supplies its value. The multipart form
// is fiber's own parse, bounded by the app's BodyLimit and already made by the
// formBodyValue reads before this runs — fasthttp's would parse again under
// its own default limit.
func formValuePresent(c fiber.Ctx, key string) bool {
	if c.RequestCtx().PostArgs().Has(key) {
		return true
	}
	form, err := c.MultipartForm()
	if err != nil {
		return false
	}
	_, present := form.Value[key]
	return present
}

// formBodyValue reads key from the form body only: the urlencoded body, then a
// multipart field. c.FormValue consults the query string before the body, so a
// field the URL names would stand in for one the body leaves out — or override
// one it posts.
func formBodyValue(c fiber.Ctx, key string) string {
	if args := c.RequestCtx().PostArgs(); args.Has(key) {
		return string(args.Peek(key))
	}
	form, err := c.MultipartForm()
	if err != nil {
		return ""
	}
	if values := form.Value[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

// parseOptionalFormInt reads a scalar integer a form may legitimately omit. An
// absent or empty field is the owner recording nothing (an unchecked radio
// posts no field at all), which is what the JSON branch expresses by leaving
// the key out; a value that is present and unparseable is an error, exactly as
// the JSON bind reports it. The name it replaces — clampFormIntValue — claimed
// a third behaviour it never had: it neither clamped nor rejected, it
// substituted zero, and for mood zero means "no mood recorded", so a malformed
// update erased a recorded value. Regression:
// TestParseDayPayloadTreatsAMalformedScalarTheSameInBothBranches.
func parseOptionalFormInt(raw string) (int, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	return parseRequestInt(raw)
}
