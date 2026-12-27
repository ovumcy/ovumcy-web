package api

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// A closing page sends its last save beside earlier ones still unanswered. It
// says what the page showed, as every save does, and which is the oldest open
// one; the server knows which of those landed and what they left.

// closingPage is one account whose day each case writes anew.
type closingPage struct {
	dayShownPage
	symptoms []models.SymptomType
	pages    int
}

func newClosingPage(t *testing.T, postgres bool) *closingPage {
	t.Helper()
	page := &closingPage{dayShownPage: newDayShownPageOn(t, postgres, "closing-page@example.com", models.DailyLog{})}
	page.user.TrackBBT, page.user.TrackBBTDetails = true, true
	if err := page.db.Model(&page.user).Select("track_bbt", "track_bbt_details").Updates(&page.user).Error; err != nil {
		t.Fatalf("enable temperature: %v", err)
	}
	for _, name := range []string{"one", "two", "three"} {
		symptom := models.SymptomType{UserID: page.user.ID, Name: name, Icon: "A", Color: "#FF7755"}
		if err := page.db.Create(&symptom).Error; err != nil {
			t.Fatalf("create symptom: %v", err)
		}
		page.symptoms = append(page.symptoms, symptom)
	}
	return page
}

func (page *closingPage) symptom(index int) string {
	return fmt.Sprint(page.symptoms[index].ID)
}

// reset stores row as the day, or no row at all, and start as the stored start.
func (page *closingPage) reset(t *testing.T, row *models.DailyLog, storedStart bool) {
	t.Helper()
	if err := page.db.Where("user_id = ?", page.user.ID).Delete(&models.DailyLog{}).Error; err != nil {
		t.Fatalf("clear days: %v", err)
	}
	var start any
	if storedStart {
		start = page.day
	}
	if err := page.db.Model(&models.User{}).Where("id = ?", page.user.ID).Update("last_period_start", start).Error; err != nil {
		t.Fatalf("set the stored start: %v", err)
	}
	if row == nil {
		return
	}
	stored := *row
	stored.UserID, stored.Date = page.user.ID, page.day
	if stored.Flow == "" {
		stored.Flow = models.FlowNone
	}
	if err := page.db.Create(&stored).Error; err != nil {
		t.Fatalf("store the day: %v", err)
	}
}

type pageWrite struct {
	method string
	form   url.Values
}

// stamp gives the writes of one page what it showed, the names of the symptoms it
// offered included, and their places among its writes, as the page does while none
// is answered.
func (page *closingPage) stamp(t *testing.T, writes []pageWrite) []pageWrite {
	t.Helper()
	shown := page.shown(t)
	page.pages++
	var names []string
	for _, symptom := range page.symptoms {
		names = append(names, fmt.Sprintf("%d.%s", symptom.ID, services.SymptomNameShown(symptom.Name)))
	}
	var stamped []pageWrite
	for index, write := range writes {
		order := saveOrder(page.pages, 1, index+1, 1)
		if write.method == http.MethodDelete {
			order = saveOrder(page.pages, 0, index+1, 1)
		}
		form := url.Values{"shown_day": {shown}, "save_order": {order}}
		if write.method == http.MethodPatch {
			form["shown_symptom"] = names
		}
		for key, values := range write.form {
			form[key] = values
		}
		stamped = append(stamped, pageWrite{method: write.method, form: form})
	}
	return stamped
}

func patchWrite(pairs ...string) pageWrite {
	form := url.Values{}
	for index := 0; index < len(pairs); index += 2 {
		form.Set(pairs[index], pairs[index+1])
	}
	return pageWrite{method: http.MethodPatch, form: form}
}

func permutations(count int) [][]int {
	if count == 0 {
		return [][]int{nil}
	}
	var all [][]int
	for _, shorter := range permutations(count - 1) {
		for at := range count {
			all = append(all, slices.Insert(slices.Clone(shorter), at, count-1))
		}
	}
	return all
}

func TestAClosingPageNeverOverwritesWhatAnotherPageWrote(t *testing.T) {
	closingPageKeepsForeignWrites(t, newClosingPage(t, false))
}

func TestAClosingPageNeverOverwritesWhatAnotherPageWrotePostgres(t *testing.T) {
	closingPageKeepsForeignWrites(t, newClosingPage(t, true))
}

func closingPageKeepsForeignWrites(t *testing.T, page *closingPage) {
	reading, minutes := 36.6, 420
	warm := models.DailyLog{BBT: &reading}
	cases := map[string]struct {
		row           models.DailyLog
		open, closing pageWrite
		foreign       models.DailyLog
		column        string
		sameField     bool
		kept          func(models.DailyLog) bool
	}{
		"note": {
			row:     models.DailyLog{Notes: "A"},
			open:    patchWrite("notes", "B", "base_notes", "A"),
			closing: patchWrite("notes", "C", "base_notes", "A"),
			foreign: models.DailyLog{Notes: "D"}, column: "notes", sameField: true,
			kept: func(row models.DailyLog) bool { return row.Notes == "D" },
		},
		"note put back": {
			row:     models.DailyLog{Notes: "A"},
			open:    patchWrite("notes", "B", "base_notes", "A"),
			closing: patchWrite("notes", "A", "base_notes", "A"),
			foreign: models.DailyLog{Notes: "D"}, column: "notes", sameField: true,
			kept: func(row models.DailyLog) bool { return row.Notes == "D" },
		},
		"symptoms": {
			row:     models.DailyLog{},
			open:    patchWrite("symptom_ids", page.symptom(0), "base_symptom_ids", ""),
			closing: patchWrite("symptom_ids", page.symptom(1), "base_symptom_ids", ""),
			foreign: models.DailyLog{SymptomIDs: []uint{page.symptoms[2].ID}}, column: "symptom_ids", sameField: true,
			kept: func(row models.DailyLog) bool { return slices.Equal(row.SymptomIDs, []uint{page.symptoms[2].ID}) },
		},
		"exclusion": {
			row:     warm,
			open:    patchWrite("bbt", "36.70", "base_bbt", "36.60"),
			closing: patchWrite("bbt", "", "base_bbt", "36.60"),
			foreign: models.DailyLog{BBTExcluded: true}, column: "bbt_excluded",
			kept: func(row models.DailyLog) bool { return row.BBTExcluded },
		},
		"measurement details": {
			row:     warm,
			open:    patchWrite("bbt", "36.70", "base_bbt", "36.60"),
			closing: patchWrite("bbt", "", "base_bbt", "36.60"),
			foreign: models.DailyLog{BBTTimeMinutes: &minutes}, column: "bbt_time_minutes",
			kept: func(row models.DailyLog) bool { return row.BBTTimeMinutes != nil && *row.BBTTimeMinutes == minutes },
		},
		"cycle start": {
			row:     models.DailyLog{IsPeriod: true},
			open:    patchWrite("flow", "light", "base_flow", "none"),
			closing: patchWrite("is_period", "false", "base_is_period", "true", "flow", "", "base_flow", "none"),
			foreign: models.DailyLog{CycleStart: true}, column: "cycle_start",
			kept: func(row models.DailyLog) bool { return row.CycleStart },
		},
	}
	// Of the three arrivals 0 is the open save, 1 the other page, 2 the closing.
	const foreign = 1
	for name, test := range cases {
		for _, order := range permutations(3) {
			t.Run(fmt.Sprintf("%s %v", name, order), func(t *testing.T) {
				page.reset(t, &test.row, false)
				saves := page.stamp(t, []pageWrite{test.open, test.closing})
				written, closed := false, false
				for _, arriving := range order {
					if arriving != foreign {
						// The closing save is refused over the other page's write. The open
						// one is refused once the closing save landed, and over a write to
						// the field it changes itself.
						refused := written
						if arriving == 0 {
							refused = closed || (written && test.sameField)
						} else {
							closed = !refused
						}
						want := http.StatusOK
						if refused {
							want = http.StatusConflict
						}
						assertStatusCode(t, page.send(t, saves[arriving/2].method, saves[arriving/2].form), want)
						continue
					}
					written = true
					if err := page.db.Model(&models.DailyLog{}).Where("user_id = ?", page.user.ID).Select(test.column).Updates(&test.foreign).Error; err != nil {
						t.Fatalf("the other page's write: %v", err)
					}
				}
				if row := page.stored(t); !test.kept(row) {
					t.Fatalf("the other page's value is gone: %+v", row)
				}
			})
		}
	}
}

func TestAClosingPageAloneIsNeverRefused(t *testing.T) {
	closingPageAloneIsSaved(t, newClosingPage(t, false))
}

func TestAClosingPageAloneIsNeverRefusedPostgres(t *testing.T) {
	closingPageAloneIsSaved(t, newClosingPage(t, true))
}

func closingPageAloneIsSaved(t *testing.T, page *closingPage) {
	reading, minutes := 36.6, 420
	light := models.DailyLog{IsPeriod: true, Flow: models.FlowLight}
	tick := patchWrite("is_period", "true", "base_is_period", "false")
	untick := patchWrite("is_period", "false", "base_is_period", "true", "flow", "", "base_flow", "light")
	measured := models.DailyLog{BBT: &reading, BBTTimeMinutes: &minutes, BBTExcluded: true}
	cleared := patchWrite("bbt", "", "base_bbt", "36.60", "bbt_time", "", "base_bbt_time", "07:00", "bbt_excluded", "", "base_bbt_excluded", "true")
	cases := map[string]struct {
		row         *models.DailyLog
		storedStart bool
		writes      []pageWrite
		saved       func(models.DailyLog) bool
	}{
		"note": {
			row:    &models.DailyLog{Notes: "A"},
			writes: []pageWrite{patchWrite("notes", "B", "base_notes", "A"), patchWrite("notes", "C", "base_notes", "A")},
			saved:  func(row models.DailyLog) bool { return row.Notes == "C" },
		},
		"symptoms put back": {
			row:    &models.DailyLog{},
			writes: []pageWrite{patchWrite("symptom_ids", page.symptom(0), "base_symptom_ids", ""), patchWrite("symptom_ids", "", "base_symptom_ids", "")},
			saved:  func(row models.DailyLog) bool { return len(row.SymptomIDs) == 0 },
		},
		"two unanswered saves": {
			row: &models.DailyLog{},
			writes: []pageWrite{
				tick,
				patchWrite("is_period", "true", "base_is_period", "false", "flow", "light", "base_flow", ""),
				patchWrite("is_period", "false", "base_is_period", "false", "flow", "", "base_flow", "", "notes", "C", "base_notes", ""),
			},
			saved: func(row models.DailyLog) bool {
				return !row.IsPeriod && row.Flow == models.FlowNone && row.Notes == "C"
			},
		},
		"a day with no row": {
			writes: []pageWrite{patchWrite("mood", "3", "base_mood", ""), patchWrite("mood", "4", "base_mood", "")},
			saved:  func(row models.DailyLog) bool { return row.Mood == 4 },
		},
		"a day ticked from the stored start": {
			storedStart: true,
			writes: []pageWrite{
				patchWrite("notes", "B", "base_notes", ""),
				patchWrite("notes", "B", "base_notes", "", "is_period", "false", "base_is_period", "true", "period_from_stored_start", "true"),
			},
			saved: func(row models.DailyLog) bool { return row.Notes == "B" && !row.IsPeriod },
		},
		"a stored start un-ticked, ticked and un-ticked again": {
			storedStart: true, row: &light,
			writes: []pageWrite{
				untick,
				patchWrite("is_period", "true", "base_is_period", "true", "flow", "light", "base_flow", "light", "mood", "3", "base_mood", ""),
				patchWrite("is_period", "false", "base_is_period", "true", "flow", "", "base_flow", "light", "mood", "3", "base_mood", ""),
			},
			saved: func(row models.DailyLog) bool { return !row.IsPeriod && row.Mood == 3 },
		},
		"a period un-ticked and ticked again": {
			row:    &light,
			writes: []pageWrite{untick, patchWrite("is_period", "true", "base_is_period", "true", "flow", "light", "base_flow", "light")},
			saved:  func(row models.DailyLog) bool { return row.IsPeriod && row.Flow == models.FlowLight },
		},
		"a flow, then an un-tick": {
			row: &models.DailyLog{IsPeriod: true},
			writes: []pageWrite{
				patchWrite("flow", "light", "base_flow", "none"),
				patchWrite("is_period", "false", "base_is_period", "true", "flow", "", "base_flow", "none"),
			},
			saved: func(row models.DailyLog) bool { return !row.IsPeriod },
		},
		"a temperature cleared and typed again": {
			row: &measured,
			writes: []pageWrite{cleared, patchWrite("bbt", "36.60", "base_bbt", "36.60", "bbt_time", "07:00", "base_bbt_time", "07:00",
				"bbt_excluded", "true", "base_bbt_excluded", "true")},
			saved: func(row models.DailyLog) bool {
				return row.BBT != nil && row.BBTTimeMinutes != nil && *row.BBTTimeMinutes == minutes && row.BBTExcluded
			},
		},
		"an exclusion, then a cleared temperature": {
			row: &models.DailyLog{BBT: &reading},
			writes: []pageWrite{
				patchWrite("bbt_excluded", "true", "base_bbt_excluded", ""),
				patchWrite("bbt", "", "base_bbt", "36.60", "bbt_excluded", "", "base_bbt_excluded", ""),
			},
			saved: func(row models.DailyLog) bool { return row.BBT == nil },
		},
		"a deleted day typed on again": {
			row:    &models.DailyLog{Notes: "A"},
			writes: []pageWrite{{method: http.MethodDelete}, patchWrite("notes", "C", "base_notes", "A")},
			saved:  func(row models.DailyLog) bool { return row.Notes == "C" },
		},
		"a delete beside an open save": {
			row:    &models.DailyLog{Notes: "A"},
			writes: []pageWrite{patchWrite("notes", "B", "base_notes", "A"), {method: http.MethodDelete}},
			saved:  func(row models.DailyLog) bool { return row.ID == 0 },
		},
	}
	for name, test := range cases {
		for _, order := range permutations(len(test.writes)) {
			t.Run(fmt.Sprintf("%s %v", name, order), func(t *testing.T) {
				page.reset(t, test.row, test.storedStart)
				writes := page.stamp(t, test.writes)
				for _, arriving := range order {
					response := page.send(t, writes[arriving].method, writes[arriving].form)
					if arriving == len(writes)-1 && response.StatusCode != http.StatusOK {
						t.Fatalf("the closing write was refused: %d", response.StatusCode)
					}
				}
				if row := page.stored(t); !test.saved(row) {
					t.Fatalf("the closing write is not what is stored: %+v", row)
				}
			})
		}
	}
}

// What a landed save left excuses the closing save for that value alone.
func TestALandedSaveExcusesOnlyWhatItLeft(t *testing.T) {
	t.Parallel()
	page := newClosingPage(t, false)
	closing := patchWrite("notes", "C", "base_notes", "A", "mood", "4", "base_mood", "")
	for name, change := range map[string]func(row *models.DailyLog){
		"a field it neither named nor changed": func(row *models.DailyLog) { row.Notes = "D" },
		"the same field written since":         func(row *models.DailyLog) { row.Mood = 5 },
	} {
		t.Run(name, func(t *testing.T) {
			page.reset(t, &models.DailyLog{Notes: "A"}, false)
			writes := page.stamp(t, []pageWrite{patchWrite("mood", "3", "base_mood", ""), closing})
			assertStatusCode(t, page.send(t, http.MethodPatch, writes[0].form), http.StatusOK)
			row := page.stored(t)
			change(&row)
			if err := page.db.Save(&row).Error; err != nil {
				t.Fatalf("the other page's write: %v", err)
			}
			assertStatusCode(t, page.send(t, http.MethodPatch, writes[1].form), http.StatusConflict)
		})
	}
	t.Run("the value it left, on another day", func(t *testing.T) {
		page.reset(t, &models.DailyLog{Notes: "A"}, false)
		writes := page.stamp(t, []pageWrite{patchWrite("notes", "B", "base_notes", "A"), patchWrite("notes", "C", "base_notes", "A")})
		assertStatusCode(t, page.send(t, http.MethodPatch, writes[0].form), http.StatusOK)
		next := page.dayShownPage
		next.day = next.day.AddDate(0, 0, 1)
		next.date = next.day.Format("2006-01-02")
		if err := page.db.Create(&models.DailyLog{UserID: page.user.ID, Date: next.day, Flow: models.FlowNone, Notes: "B"}).Error; err != nil {
			t.Fatalf("store the other day: %v", err)
		}
		next.expect(t, http.MethodPatch, writes[1].form, http.StatusConflict, "B")
	})
}

// A record that is gone (a restart, an eviction) leaves the plain check: the
// closing save is refused, never let through.
func TestAClosingSaveIsRefusedWhenTheOpenOneIsNotKnown(t *testing.T) {
	t.Parallel()
	page := newClosingPage(t, false)
	page.reset(t, &models.DailyLog{Notes: "A"}, false)
	writes := page.stamp(t, []pageWrite{patchWrite("notes", "B", "base_notes", "A"), patchWrite("notes", "C", "base_notes", "A")})
	assertStatusCode(t, page.send(t, http.MethodPatch, writes[0].form), http.StatusOK)
	// One account keeps 64 records: these push the open save's out.
	for index := range 64 {
		form := url.Values{"mood": {"3"}, "save_order": {saveOrder(1<<20+index, 1, 1, 1)}}
		assertStatusCode(t, page.send(t, http.MethodPatch, form), http.StatusOK)
	}
	page.expect(t, http.MethodPatch, writes[1].form, http.StatusConflict, "B")
}
