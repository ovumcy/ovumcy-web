package api

import (
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"golang.org/x/net/html"
)

// Generated sequences of what several open pages of one day can do while their
// requests are delayed, overtake each other or lose their answer. The pages here
// follow the browser code's rules (53-dashboard-autosave.js); the server is the
// real one. After every request that reaches it, two things have to hold:
//
//   - a value a page was told is saved is the stored one, until another page or
//     a later write of the same page changes it;
//   - no value leaves the database that the page removing it had not shown, had
//     not written itself and had not named in its question.
//
// Two known limits are left out: nothing here asks whether the last edit of a
// page that is closed for good was stored.
//
//   - Closing save refused whole: a field hidden since, a symptom renamed since, a
//     value whose period or temperature is gone, or an un-tick that reaches more
//     days refuses the other edits of that save too, and the page is not there to
//     say so.
//   - Restart between two saves: no sequence restarts the server, which then
//     forgets the order and refuses the closing save that needs it.
//
// Every sequence is its seed. OVUMCY_DAY_SEQUENCES runs that many instead of the
// short list, OVUMCY_DAY_SEQUENCES_FROM starts at another seed.

const (
	sequenceSteps       = 45
	sequencesOnSQLite   = 60
	sequencesOnPostgres = 12
)

// sequenceFields are the day's fields the pages write, each with its values; the
// first is no value. The symptom's id is filled in per world.
var sequenceFields = map[string][]string{
	"notes":        {"", "one", "two", "three"},
	"mood":         {"", "2", "3", "4"},
	"lh_test":      {"", "negative", "positive"},
	"sex_activity": {"", "protected", "unprotected"},
	"symptom_ids":  {""},
	"is_period":    {"", "true"},
}

// sequenceHides are the settings that take a field off the page, and the kind a
// delete's question names it as.
var sequenceHides = map[string]struct {
	column string
	hides  bool
	kind   string
}{
	"notes":        {"hide_notes_field", true, "notes"},
	"lh_test":      {"track_lh_test", false, "lh_test"},
	"sex_activity": {"hide_sex_chip", true, "sex_activity"},
}

var (
	sequenceFlashKey  = regexp.MustCompile(`data-flash-key="([^"]*)"`)
	sequenceDayCounts = regexp.MustCompile(`removed from (\d+) earlier day`)
)

type sequenceWorld struct {
	t *testing.T
	tickPage
	account string
	fields  map[string][]string
	names   []string
	pageIDs int

	// Per sequence.
	random  *rand.Rand
	pages   []*sequencePage
	wire    []*sequenceWrite
	landed  []*sequenceWrite
	saved   map[string][]savedClaim
	trace   []string
	refused int
}

// savedClaim is a value a page was told is saved, and by which of its writes.
type savedClaim struct {
	write *sequenceWrite
	value string
}

type sequencePage struct {
	id       int
	number   int
	sequence int
	// settled is the sequence of the newest write whose answer is the base.
	settled   int
	form      map[string]string
	base      map[string]string
	offers    map[string]bool
	seen      map[string]map[string]bool
	shown     string
	names     []string
	hidden    string
	question  int
	canDelete bool
	open      []*sequenceWrite
	conflict  bool
}

type sequenceWrite struct {
	page     *sequencePage
	delete   bool
	number   int
	sequence int
	body     url.Values
	named    map[string]string
	form     map[string]string
	question int
	hidden   []string
	landed   bool
	status   int
	key      string
	header   http.Header
}

func (write *sequenceWrite) String() string {
	kind := "save"
	if write.delete {
		kind = "delete"
	}
	return fmt.Sprintf("page %d %s %d", write.page.id, kind, write.number)
}

func TestGeneratedDaySequencesKeepWhatWasSaved(t *testing.T) {
	t.Parallel()
	runDaySequences(t, false, sequencesOnSQLite)
}

func TestGeneratedDaySequencesKeepWhatWasSavedOnPostgres(t *testing.T) {
	t.Parallel()
	runDaySequences(t, true, sequencesOnPostgres)
}

func runDaySequences(t *testing.T, postgres bool, count int) {
	from := 1
	if wanted, err := strconv.Atoi(os.Getenv("OVUMCY_DAY_SEQUENCES")); err == nil {
		count = wanted
	}
	if wanted, err := strconv.Atoi(os.Getenv("OVUMCY_DAY_SEQUENCES_FROM")); err == nil {
		from = wanted
	}
	world := newSequenceWorld(t, postgres)
	refused, landed := 0, 0
	for seed := from; seed < from+count; seed++ {
		world.run(uint64(seed))
		refused += world.refused
		landed += len(world.landed)
	}
	t.Logf("%d sequences: %d writes accepted, %d refused", count, landed, refused)
	if landed < count || refused == 0 {
		t.Fatal("the sequences exercise nothing")
	}
}

func newSequenceWorld(t *testing.T, postgres bool) *sequenceWorld {
	t.Helper()
	world := &sequenceWorld{t: t, tickPage: newTickPage(t, postgres, "day-sequences@example.com")}
	symptom := models.SymptomType{UserID: world.user.ID, Name: "sequence", Icon: "A", Color: "#FF7755"}
	if err := world.db.Create(&symptom).Error; err != nil {
		t.Fatalf("create symptom: %v", err)
	}
	world.fields = maps.Clone(sequenceFields)
	world.fields["symptom_ids"] = []string{"", strconv.FormatUint(uint64(symptom.ID), 10)}
	world.names = slices.Sorted(maps.Keys(world.fields))
	world.account = renderedDayFormAccount(t, world.app, world.cookie, "/dashboard")
	return world
}

func (world *sequenceWorld) fail(format string, args ...any) {
	world.t.Helper()
	world.t.Fatalf("%s\n%s", fmt.Sprintf(format, args...), strings.Join(world.trace, "\n"))
}

func (world *sequenceWorld) note(format string, args ...any) {
	world.trace = append(world.trace, "  "+fmt.Sprintf(format, args...))
}

func (world *sequenceWorld) run(seed uint64) {
	world.t.Helper()
	world.random = rand.New(rand.NewPCG(seed, 657))
	world.pages, world.wire, world.landed, world.refused = nil, nil, nil, 0
	world.saved = map[string][]savedClaim{}
	world.trace = []string{fmt.Sprintf("seed %d:", seed)}
	if err := world.db.Where("user_id = ?", world.user.ID).Delete(&models.DailyLog{}).Error; err != nil {
		world.t.Fatalf("clear days: %v", err)
	}
	world.setHidden("notes", false)
	world.setHidden("lh_test", false)
	world.setHidden("sex_activity", false)
	world.seed(world.t, -3, false, -72*time.Hour)

	world.pages = []*sequencePage{world.openPage()}
	for range sequenceSteps {
		world.step()
	}
	for len(world.wire) > 0 {
		world.deliver(world.takeFromWire())
	}
}

func (world *sequenceWorld) step() {
	page := world.pages[world.random.IntN(len(world.pages))]
	switch roll := world.random.IntN(100); {
	case page.conflict && roll < 50:
		world.resolve(page, []string{"mine", "theirs"}[world.random.IntN(2)])
	case roll < 34:
		world.edit(page)
	case roll < 66:
		if len(world.wire) > 0 {
			world.deliver(world.takeFromWire())
		}
	case roll < 82:
		world.answer(page)
	case roll < 88:
		world.sendDelete(page)
	case roll < 91:
		if len(world.wire) > 0 {
			world.note("%s never arrives", world.takeFromWire())
		}
	case roll < 94:
		if len(world.pages) < 3 {
			world.pages = append(world.pages, world.openPage())
		} else {
			world.reload(page)
		}
	case roll < 98:
		name := []string{"notes", "lh_test", "sex_activity"}[world.random.IntN(3)]
		world.setHidden(name, world.random.IntN(2) == 0)
	default:
		world.note("a note on the day before")
		if response := world.request(world.t, http.MethodPatch, -1, url.Values{"notes": {"day before"}}, world.account); response == nil || response.StatusCode >= http.StatusBadRequest {
			world.fail("the note on the day before was refused")
		}
	}
}

func (world *sequenceWorld) setHidden(name string, hidden bool) {
	setting := sequenceHides[name]
	world.note("settings: %s hidden %t", name, hidden)
	if err := world.db.Model(&models.User{}).Where("id = ?", world.user.ID).Update(setting.column, hidden == setting.hides).Error; err != nil {
		world.t.Fatalf("change the settings: %v", err)
	}
}

func (world *sequenceWorld) takeFromWire() *sequenceWrite {
	at := world.random.IntN(len(world.wire))
	write := world.wire[at]
	world.wire = slices.Delete(world.wire, at, at+1)
	return write
}

// read is the day's editor as the server renders it now, as a page would hold it.
func (world *sequenceWorld) read() *sequencePage {
	world.t.Helper()
	request, _ := http.NewRequest(http.MethodGet, "/calendar/day/"+world.today.Format("2006-01-02")+"?mode=edit", nil)
	request.Header.Set("Cookie", world.cookie)
	request.Header.Set("HX-Request", "true")
	request.Header.Set(dayFormAccountHeader, world.account)
	response, err := world.app.Test(request, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		world.t.Fatalf("render the editor: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	document := mustParseHTMLDocument(world.t, mustReadBodyString(world.t, response.Body))
	form := htmlFindElement(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-day-editor-form") })
	if form == nil {
		world.fail("the editor has no form (status %d)", response.StatusCode)
	}
	page := &sequencePage{form: map[string]string{}, offers: map[string]bool{}, seen: map[string]map[string]bool{}}
	for _, control := range htmlFindElements(form, func(node *html.Node) bool { return htmlHasAttr(node, "name") }) {
		name, value := htmlAttr(control, "name"), htmlAttr(control, "value")
		switch {
		case name == "shown_day":
			page.shown = value
		case name == "shown_symptom":
			page.names = append(page.names, value)
		case world.fields[name] == nil:
		case control.Data == "textarea":
			page.offers[name] = true
			if control.FirstChild != nil {
				page.form[name] = control.FirstChild.Data
			}
		default:
			page.offers[name] = true
			if htmlHasAttr(control, "checked") {
				page.form[name] = sequenceValue(value)
			}
		}
	}
	page.base = maps.Clone(page.form)
	if remove := htmlFindElement(document, func(node *html.Node) bool { return htmlHasAttr(node, "data-day-delete-form") }); remove != nil {
		page.canDelete = true
		page.question = askedDays(htmlAttr(remove, "hx-confirm"))
		for _, input := range htmlFindElements(remove, func(node *html.Node) bool { return htmlAttr(node, "name") == "delete_hidden" }) {
			page.hidden = htmlAttr(input, "value")
		}
	}
	return page
}

// sequenceValue spells every way to say "no value" the same.
func sequenceValue(value string) string {
	if value == "none" || value == "0" || value == "false" {
		return ""
	}
	return value
}

func askedDays(question string) int {
	found := sequenceDayCounts.FindStringSubmatch(question)
	if found == nil {
		return 0
	}
	count, _ := strconv.Atoi(found[1])
	return count
}

func (page *sequencePage) sees(values map[string]string) {
	for name, value := range values {
		if page.seen[name] == nil {
			page.seen[name] = map[string]bool{}
		}
		page.seen[name][value] = true
	}
}

func (world *sequenceWorld) openPage() *sequencePage {
	world.t.Helper()
	page := world.read()
	world.pageIDs++
	page.id = world.pageIDs
	page.sees(page.base)
	world.note("page %d opens and shows %v", page.id, page.base)
	return page
}

func (world *sequenceWorld) reload(page *sequencePage) {
	world.t.Helper()
	world.pages[slices.Index(world.pages, page)] = world.openPage()
}

func (world *sequenceWorld) edit(page *sequencePage) {
	var offered []string
	for _, name := range world.names {
		if page.offers[name] {
			offered = append(offered, name)
		}
	}
	name := offered[world.random.IntN(len(offered))]
	value := world.fields[name][world.random.IntN(len(world.fields[name]))]
	page.form[name] = value
	page.sees(map[string]string{name: value})
	world.sendSave(page)
}

// sendSave sends what the form changed, and what its open saves are writing even
// when it was put back since.
func (world *sequenceWorld) sendSave(page *sequencePage) {
	named := map[string]string{}
	for _, name := range world.names {
		if page.form[name] != page.base[name] {
			named[name] = page.form[name]
		}
	}
	for _, open := range page.open {
		for name := range open.named {
			named[name] = page.form[name]
		}
	}
	if len(named) == 0 {
		return
	}
	explicit := func(name string, value string) string {
		if name == "is_period" && value == "" {
			return "false"
		}
		return value
	}
	body := url.Values{"shown_day": {page.shown}}
	for name, value := range named {
		body.Set(name, explicit(name, value))
		body.Set("base_"+name, explicit(name, page.base[name]))
	}
	if _, ok := named["symptom_ids"]; ok {
		body["shown_symptom"] = page.names
	}
	page.sequence++
	write := &sequenceWrite{page: page, body: body, named: named, form: maps.Clone(page.form), sequence: page.sequence}
	world.send(write)
	world.note("%s: %v (base %v)", write, named, page.base)
}

func (world *sequenceWorld) sendDelete(page *sequencePage) {
	if !page.canDelete {
		return
	}
	write := &sequenceWrite{
		page: page, delete: true, question: page.question,
		body: url.Values{"shown_day": {page.shown}, "delete_hidden": {page.hidden}},
	}
	write.hidden = strings.FieldsFunc(page.hidden, func(char rune) bool { return char == ',' || char == ' ' })
	world.send(write)
	world.note("%s: naming %q and %d other days", write, page.hidden, page.question)
}

// send gives the write its place among the page's and puts it on the wire.
func (world *sequenceWorld) send(write *sequenceWrite) {
	page := write.page
	page.number++
	write.number = page.number
	stampSequenceWrite(write)
	page.open = append(page.open, write)
	world.wire = append(world.wire, write)
}

func stampSequenceWrite(write *sequenceWrite) {
	oldest := write.number
	for _, open := range write.page.open {
		if open.number < oldest {
			oldest = open.number
		}
	}
	form := 1
	if write.delete {
		form = 0
	}
	write.body.Set("save_order", saveOrder(write.page.id, form, write.number, oldest))
}

// day is one stored day as the checks compare it.
type sequenceDay struct {
	filled bool
	values map[string]string
}

func (world *sequenceWorld) days() map[int]sequenceDay {
	world.t.Helper()
	var logs []models.DailyLog
	if err := world.db.Where("user_id = ?", world.user.ID).Find(&logs).Error; err != nil {
		world.t.Fatalf("read days: %v", err)
	}
	days := map[int]sequenceDay{}
	for _, row := range logs {
		var symptom string
		if len(row.SymptomIDs) > 0 {
			symptom = strconv.FormatUint(uint64(row.SymptomIDs[0]), 10)
		}
		days[int(row.Date.UTC().Truncate(24*time.Hour).Sub(world.today)/(24*time.Hour))] = sequenceDay{
			filled: row.AutoFilled != nil && *row.AutoFilled,
			values: map[string]string{
				"notes": row.Notes, "mood": sequenceValue(strconv.Itoa(row.Mood)), "lh_test": sequenceValue(row.LHTest),
				"sex_activity": sequenceValue(row.SexActivity), "symptom_ids": symptom, "is_period": sequenceValue(strconv.FormatBool(row.IsPeriod)),
			},
		}
	}
	return days
}

func (world *sequenceWorld) deliver(write *sequenceWrite) {
	world.t.Helper()
	before := world.days()
	method := http.MethodPatch
	if write.delete {
		method = http.MethodDelete
	}
	write.body.Set(dayFormAccountField, world.account)
	request, _ := http.NewRequest(method, "/api/v1/days/"+world.today.Format("2006-01-02"), strings.NewReader(write.body.Encode()))
	request.Header.Set("Cookie", world.cookie)
	request.Header.Set("HX-Request", "true")
	request.Header.Set("Accept-Language", "en")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := world.app.Test(request, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		world.t.Fatalf("%s: %v", write, err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	repeated := write.landed && write.status < http.StatusBadRequest
	write.landed, write.status, write.header, write.key = true, response.StatusCode, response.Header, ""
	if found := sequenceFlashKey.FindSubmatch(body); found != nil {
		write.key = string(found[1])
	}
	world.note("%s arrives: %d %s", write, write.status, write.key)
	after := world.days()

	if write.status >= http.StatusBadRequest || repeated {
		if write.status >= http.StatusInternalServerError || write.status == http.StatusBadRequest {
			world.fail("%s was answered %d", write, write.status)
		}
		if fmt.Sprint(before) != fmt.Sprint(after) {
			world.fail("%s wrote nothing it was told of, yet the days went from %v to %v", write, before, after)
		}
		world.refused++
		return
	}
	for _, other := range world.landed {
		if other.page == write.page && other.number > write.number {
			world.fail("%s was accepted after %s, which replaces it", write, other)
		}
	}
	world.landed = append(world.landed, write)
	world.checkDay(write, before[0], after[0])
	world.checkOtherDays(write, before, after)
	world.checkClaims(write, before[0], after[0])

	// The browser may send a delete again when its connection breaks.
	if write.delete && world.random.IntN(3) == 0 {
		world.wire = append(world.wire, write)
	}
}

func (world *sequenceWorld) checkDay(write *sequenceWrite, before sequenceDay, after sequenceDay) {
	world.t.Helper()
	for _, name := range world.names {
		was, is := before.values[name], after.values[name]
		if sent, named := write.named[name]; named && is != sent {
			world.fail("%s stored %s as %q, not as %q", write, name, is, sent)
		} else if !named && !write.delete && was != is {
			world.fail("%s changed %s from %q to %q without naming it", write, name, was, is)
		}
		if was == is || was == "" || write.page.seen[name][was] {
			continue
		}
		if write.delete && slices.Contains(write.hidden, sequenceHides[name].kind) {
			continue
		}
		world.fail("%s removed %s %q, which its page never showed", write, name, was)
	}
}

func (world *sequenceWorld) checkOtherDays(write *sequenceWrite, before map[int]sequenceDay, after map[int]sequenceDay) {
	world.t.Helper()
	gone := 0
	for offset, was := range before {
		if offset == 0 {
			continue
		}
		is, kept := after[offset]
		if kept {
			if fmt.Sprint(was.values) != fmt.Sprint(is.values) {
				world.fail("%s changed day %d from %v to %v", write, offset, was, is)
			}
			continue
		}
		gone++
		if !was.filled || was.values["notes"] != "" {
			world.fail("%s removed day %d, which holds what its owner wrote: %v", write, offset, was)
		}
	}
	if write.delete && gone != write.question {
		world.fail("%s asked about %d other days and removed %d", write, write.question, gone)
	}
	if !write.delete && gone > 0 && write.body.Get("is_period") != "false" {
		world.fail("%s removed %d other days", write, gone)
	}
}

// checkClaims ends the claims this write is entitled to end, then holds the
// stored day against the rest.
func (world *sequenceWorld) checkClaims(write *sequenceWrite, before sequenceDay, after sequenceDay) {
	world.t.Helper()
	for name, claims := range world.saved {
		_, named := write.named[name]
		world.saved[name] = slices.DeleteFunc(claims, func(claim savedClaim) bool {
			changed := named || write.delete || before.values[name] != after.values[name]
			return changed && (claim.write.page != write.page || claim.write.number < write.number)
		})
		for _, claim := range world.saved[name] {
			if after.values[name] != claim.value {
				world.fail("page %d was told that %s %q is saved, and %s left %q", claim.write.page.id, name, claim.value, write, after.values[name])
			}
		}
	}
}

// answer gives the page the answer of one of its writes that reached the server.
// One never picked is a lost answer: the write stays open for its page.
func (world *sequenceWorld) answer(page *sequencePage) {
	world.t.Helper()
	var ready []*sequenceWrite
	for _, open := range page.open {
		if open.landed {
			ready = append(ready, open)
		}
	}
	if len(ready) == 0 {
		return
	}
	write := ready[world.random.IntN(len(ready))]
	accepted := write.status < http.StatusBadRequest
	world.note("%s is answered", write)
	page.open = slices.DeleteFunc(page.open, func(open *sequenceWrite) bool {
		return open == write || (accepted && open.number < write.number)
	})
	switch {
	case write.key == "daylog.save_replaced":
	case write.delete:
		// The page asks for the day anew, whatever the answer.
		world.reload(page)
	case write.sequence < page.settled:
	case accepted:
		page.settled = write.sequence
		page.base = write.form
		if shown := write.header.Get("X-Ovumcy-Day-Shown"); shown != "" {
			page.shown = shown
		}
		if question, _ := url.QueryUnescape(write.header.Get(deleteDayConfirmHeader)); question != "" {
			page.question = askedDays(question)
			page.hidden = write.header.Get("X-Ovumcy-Delete-Hidden")
		}
		world.claim(write)
	case write.key == "daylog.save_conflict":
		page.conflict = true
	case write.header.Get("X-Ovumcy-Day-Shown") != "":
		page.form["is_period"] = "true"
		page.shown = write.header.Get("X-Ovumcy-Day-Shown")
		if question, _ := url.QueryUnescape(write.header.Get(deleteDayConfirmHeader)); question != "" {
			page.question = askedDays(question)
			page.hidden = write.header.Get("X-Ovumcy-Delete-Hidden")
		}
	default:
		world.reload(page)
	}
}

// claim notes what the page now shows as saved: the fields of the write, except
// those another write has changed between the write and its answer.
func (world *sequenceWorld) claim(write *sequenceWrite) {
	later := world.landed[slices.Index(world.landed, write)+1:]
	for name, value := range write.named {
		if !slices.ContainsFunc(later, func(other *sequenceWrite) bool {
			_, named := other.named[name]
			return named || other.delete
		}) {
			world.saved[name] = append(world.saved[name], savedClaim{write: write, value: value})
		}
	}
}

// resolve is the owner's answer to a conflict (applyDaySaveConflictChoice).
func (world *sequenceWorld) resolve(page *sequencePage, choice string) {
	world.t.Helper()
	fresh := world.read()
	merged := maps.Clone(fresh.form)
	for name := range fresh.offers {
		mine := page.form[name] != page.base[name]
		theirs := fresh.form[name] != page.base[name]
		if !page.offers[name] || !mine || (theirs && choice == "theirs") {
			continue
		}
		if name == "is_period" && page.form[name] == "" && strings.Split(page.shown, ".")[1] != strings.Split(fresh.shown, ".")[1] {
			continue
		}
		merged[name] = page.form[name]
	}
	page.sees(fresh.base)
	page.form, page.base, page.offers = merged, fresh.base, fresh.offers
	page.shown, page.names, page.hidden, page.question, page.canDelete = fresh.shown, fresh.names, fresh.hidden, fresh.question, page.canDelete && fresh.canDelete
	page.sequence++
	page.settled = page.sequence
	page.conflict = false
	world.note("page %d takes %q and shows %v over %v", page.id, choice, page.form, page.base)
	world.sendSave(page)
}
