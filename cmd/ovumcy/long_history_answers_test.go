package main

import (
	"bytes"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// longHistoryApp is the production middleware stack over a socket, with one
// signed-in owner. partRead runs before every read of days with their notes,
// historyRead before every one without.
type longHistoryApp struct {
	address     string
	cookie      string
	database    *gorm.DB
	owner       models.User
	partRead    atomic.Pointer[func(tx *gorm.DB)]
	historyRead atomic.Pointer[func(tx *gorm.DB)]
}

func newLongHistoryApp(t *testing.T, email string) *longHistoryApp {
	t.Helper()
	handler, database := newRateLimitTestHandlerAndDB(t)
	app := newFiberApp(runtimeConfig{Location: time.UTC, DefaultLanguage: "en", RateLimits: uniformRateLimits(t, 1000, time.Minute)}, handler)
	history := &longHistoryApp{database: database, cookie: loginOnProductionStack(t, app, database, email)}
	if err := database.First(&history.owner, "email = ?", email).Error; err != nil {
		t.Fatalf("load owner: %v", err)
	}
	if err := database.Callback().Query().Before("gorm:query").Register("test:part_read", func(tx *gorm.DB) {
		hook := &history.partRead
		if slices.Contains(tx.Statement.Omits, "notes") {
			hook = &history.historyRead
		}
		if run := hook.Load(); run != nil {
			if _, days := tx.Statement.Dest.(*[]models.DailyLog); days {
				(*run)(tx)
			}
		}
	}); err != nil {
		t.Fatalf("register the part read hook: %v", err)
	}
	history.address = listenRawTestApp(t, app)
	return history
}

func (history *longHistoryApp) onPartRead(hook func(tx *gorm.DB)) {
	history.partRead.Store(&hook)
}

func (history *longHistoryApp) seed(t *testing.T, count int, note string) []string {
	t.Helper()
	first := time.Date(2010, time.January, 1, 0, 0, 0, 0, time.UTC)
	dates := make([]string, 0, count)
	for at := 0; at < count; at += 500 {
		batch := make([]models.DailyLog, 0, 500)
		for index := at; index < min(at+500, count); index++ {
			day := first.AddDate(0, 0, index)
			dates = append(dates, day.Format("2006-01-02"))
			batch = append(batch, models.DailyLog{UserID: history.owner.ID, Date: day, IsPeriod: index%28 < 4, Flow: models.FlowLight, Notes: note})
		}
		if err := history.database.Create(&batch).Error; err != nil {
			t.Fatalf("seed days: %v", err)
		}
	}
	return dates
}

// get reads one answer to its end. A body cut short comes back as an error.
func (history *longHistoryApp) get(path string, encoding string) (*http.Response, []byte, error) {
	request, err := http.NewRequest(http.MethodGet, "http://"+history.address+path, nil)
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("Cookie", history.cookie)
	request.Header.Set("Accept-Encoding", encoding)
	client := &http.Client{
		Timeout:       45 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	var reader io.Reader = response.Body
	if response.Header.Get("Content-Encoding") == "gzip" {
		if reader, err = gzip.NewReader(response.Body); err != nil {
			return response, nil, err
		}
	}
	body, err := io.ReadAll(reader)
	return response, body, err
}

func (history *longHistoryApp) mustGet(t *testing.T, path string, encoding string) (*http.Response, []byte) {
	t.Helper()
	response, body, err := history.get(path, encoding)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d", path, response.StatusCode)
	}
	return response, body
}

const daysPath = "/api/v1/days?from=2000-01-01&to=2099-01-01"

// exportFile has the file's keys in the order json.MarshalIndent gives a map.
type exportFile struct {
	Cycles          *[]services.ExportCycleSummary `json:"cycles,omitempty"`
	Entries         []services.ExportJSONEntry     `json:"entries"`
	ExportedAt      string                         `json:"exported_at"`
	LastPeriodStart string                         `json:"last_period_start,omitempty"`
}

// An answer sent in parts is the document it would be in one piece, whether or
// not it is compressed, and an answer that fits keeps its length.
func TestLongAnswersAreWholeDocuments(t *testing.T) {
	history := newLongHistoryApp(t, "long-answers@example.com")

	assertJSON := func(path string, encoding string, wantDates []string) *http.Response {
		t.Helper()
		response, body := history.mustGet(t, path, encoding)
		var file exportFile
		if err := json.Unmarshal(body, &file); err != nil {
			t.Fatalf("GET %s: decode: %v", path, err)
		}
		whole, err := json.MarshalIndent(file, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(body, whole) {
			t.Fatalf("GET %s (%s) is not the file json.MarshalIndent writes", path, encoding)
		}
		dates := make([]string, 0, len(file.Entries))
		for _, entry := range file.Entries {
			dates = append(dates, entry.Date)
			if len(entry.Notes) != 700 {
				t.Fatalf("GET %s: the note of %s has %d bytes, want 700", path, entry.Date, len(entry.Notes))
			}
		}
		if !slices.Equal(dates, wantDates) {
			t.Fatalf("GET %s holds %d days, want the %d stored ones in order", path, len(dates), len(wantDates))
		}
		if strings.Contains(path, "cycles=1") != (file.Cycles != nil) {
			t.Fatalf("GET %s: cycles section present = %v", path, file.Cycles != nil)
		}
		return response
	}

	assertJSON("/api/v1/exports/json?cycles=1", "identity", nil)
	if _, body := history.mustGet(t, daysPath, "identity"); string(body) != "[]" {
		t.Fatalf("the day list of an account without days = %q, want []", body)
	}

	stored := history.seed(t, 750, strings.Repeat("n<", 350))
	for _, encoding := range []string{"identity", "gzip"} {
		response := assertJSON("/api/v1/exports/json?cycles=1", encoding, stored)
		if response.ContentLength >= 0 {
			t.Fatalf("the whole file came with its length (%d), so it was built in memory", response.ContentLength)
		}
		if got := response.Header.Get("Content-Disposition"); !strings.HasPrefix(got, "attachment; filename=ovumcy-export-") {
			t.Fatalf("Content-Disposition = %q", got)
		}

		_, body := history.mustGet(t, "/api/v1/exports/csv", encoding)
		records, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("read the CSV file: %v", err)
		}
		if len(records) != len(stored)+1 || !slices.Equal(records[0], services.ExportCSVHeaders()) || records[len(stored)][0] != stored[len(stored)-1] {
			t.Fatalf("the CSV file has %d records, want the header and %d days", len(records), len(stored))
		}

		response, body = history.mustGet(t, daysPath, encoding)
		var days []struct {
			Date  string `json:"date"`
			Notes string `json:"notes"`
		}
		if err := json.Unmarshal(body, &days); err != nil {
			t.Fatalf("decode the day list: %v", err)
		}
		if len(days) != len(stored) || !strings.HasPrefix(days[749].Date, stored[749]) || len(days[749].Notes) != 700 {
			t.Fatalf("the day list holds %d days, want %d with their notes", len(days), len(stored))
		}
		if got := response.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
			t.Fatalf("the day list's Content-Type = %q", got)
		}
	}
	short := assertJSON("/api/v1/exports/json?from=2010-01-05&to=2010-02-20", "identity", stored[4:51])
	if short.ContentLength < 0 {
		t.Fatal("a file that fits came without its length")
	}
}

// A read that fails after the first bytes went out ends the download with an
// error, never with a file that looks whole, and the account's next one works.
func TestALongAnswerThatFailsMidwayIsBrokenOff(t *testing.T) {
	history := newLongHistoryApp(t, "broken-answer@example.com")
	history.seed(t, 750, strings.Repeat("n", 700))
	for _, path := range []string{"/api/v1/exports/json", "/api/v1/exports/csv", daysPath} {
		for _, encoding := range []string{"identity", "gzip"} {
			for name, fail := range map[string]func(tx *gorm.DB){
				"error": func(tx *gorm.DB) { _ = tx.AddError(errors.New("disk gone")) },
				"panic": func(*gorm.DB) { panic("disk gone") },
			} {
				var reads atomic.Int32
				history.onPartRead(func(tx *gorm.DB) {
					if reads.Add(1) == 7 {
						fail(tx)
					}
				})
				response, _, err := history.get(path, encoding)
				if err == nil {
					t.Fatalf("GET %s (%s, %s): status %d and a clean end after a failed read", path, encoding, name, response.StatusCode)
				}
			}
		}
	}

	history.onPartRead(func(tx *gorm.DB) { _ = tx.AddError(errors.New("disk gone")) })
	for _, path := range []string{"/api/v1/exports/json", "/api/v1/exports/csv", daysPath} {
		response, _, err := history.get(path, "identity")
		if err != nil || response.StatusCode != http.StatusInternalServerError {
			t.Fatalf("GET %s, whose read fails before the first byte: %v, %v, want a 500", path, response, err)
		}
	}
	history.onPartRead(func(*gorm.DB) {})
	history.mustGet(t, "/api/v1/exports/json", "identity")
}

// An answer on its way stops at the next part once its session was signed out or
// its account's sessions were all ended, as a clear-data does.
func TestALongAnswerStopsWhenItsSessionEnds(t *testing.T) {
	for name, end := range map[string]func(history *longHistoryApp) error{
		"this device signed out": func(history *longHistoryApp) error {
			return history.database.Model(&models.AuthSession{}).Where("user_id = ?", history.owner.ID).Update("revoked_at", time.Now().UTC()).Error
		},
		"all sessions ended": func(history *longHistoryApp) error {
			return history.database.Model(&models.User{}).Where("id = ?", history.owner.ID).
				Update("auth_session_version", gorm.Expr("auth_session_version + 1")).Error
		},
	} {
		t.Run(name, func(t *testing.T) {
			history := newLongHistoryApp(t, "ended-session@example.com")
			history.seed(t, 750, strings.Repeat("n", 700))
			for _, path := range []string{"/api/v1/exports/json", "/api/v1/exports/csv", daysPath} {
				var reads atomic.Int32
				var ended error
				endAtPart := func(part int32) func(*gorm.DB) {
					return func(*gorm.DB) {
						if reads.Add(1) == part {
							ended = end(history)
						}
					}
				}
				for _, encoding := range []string{"identity", "gzip"} {
					reads.Store(0)
					history.onPartRead(endAtPart(6))
					_, _, err := history.get(path, encoding)
					if err == nil || ended != nil || reads.Load() != 6 {
						t.Fatalf("GET %s (%s): err %v after %d parts (end the session: %v), want it broken off after the 6th", path, encoding, err, reads.Load(), ended)
					}
					history.restoreSession(t)
				}

				// Ended before the first part: a refusal, not a server fault.
				reads.Store(0)
				history.onPartRead(func(*gorm.DB) { t.Error("a part was read for an ended session") })
				beforeParts := endAtPart(1)
				history.historyRead.Store(&beforeParts)
				response, _, err := history.get(path, "identity")
				history.historyRead.Store(nil)
				if err != nil || ended != nil || response.StatusCode != http.StatusUnauthorized {
					t.Fatalf("GET %s, its session ended before the first part: %v, %v (end the session: %v), want a 401", path, response, err, ended)
				}
				history.restoreSession(t)

				// Ended with a part read but not sent: a refusal without it. One
				// part is less than wholeAnswerBytes here, two may be more.
				reads.Store(0)
				history.onPartRead(endAtPart(1))
				response, body, err := history.get(path, "identity")
				if err != nil || ended != nil || reads.Load() != 1 || response.StatusCode != http.StatusUnauthorized {
					t.Fatalf("GET %s, its session ended after %d unsent parts: %v, %v (end the session: %v), want a 401 after the first", path, reads.Load(), response, err, ended)
				}
				if strings.Contains(string(body), "nnn") || response.Header.Get("Content-Disposition") != "" {
					t.Fatalf("GET %s: the refusal has %d bytes and Content-Disposition %q, want neither days nor a file", path, len(body), response.Header.Get("Content-Disposition"))
				}
				history.restoreSession(t)
			}
		})
	}
}

// restoreSession makes the owner's cookie stand again for the next answer.
func (history *longHistoryApp) restoreSession(t *testing.T) {
	t.Helper()
	if err := history.database.Model(&models.AuthSession{}).Where("user_id = ?", history.owner.ID).Update("revoked_at", nil).Error; err != nil {
		t.Fatalf("restore the session: %v", err)
	}
	if err := history.database.Model(&models.User{}).Where("id = ?", history.owner.ID).
		Update("auth_session_version", history.owner.AuthSessionVersion).Error; err != nil {
		t.Fatalf("restore the session version: %v", err)
	}
}

// While an export is on its way the account's pages, its short reads and its
// saves work; a second export waits for the first.
func TestPagesWorkWhileALongExportIsOnItsWay(t *testing.T) {
	history := newLongHistoryApp(t, "export-and-pages@example.com")
	history.seed(t, 750, strings.Repeat("n", 700))

	var reads atomic.Int32
	stopped, resume := make(chan struct{}), make(chan struct{})
	history.onPartRead(func(tx *gorm.DB) {
		if reads.Add(1) == 7 {
			close(stopped)
			<-resume
		}
	})
	exports := make(chan error, 2)
	export := func() {
		_, _, err := history.get("/api/v1/exports/json", "identity")
		exports <- err
	}
	go export()
	<-stopped
	go export()

	var pages sync.WaitGroup
	for _, path := range []string{"/dashboard", "/dashboard", "/stats", "/settings", "/calendar", "/api/v1/days?from=2010-01-01&to=2010-01-31"} {
		pages.Go(func() {
			response, _, err := history.get(path, "gzip")
			if err != nil || response.StatusCode != http.StatusOK {
				t.Errorf("GET %s during an export: %v, %v", path, response, err)
			}
		})
	}
	pages.Wait()
	select {
	case err := <-exports:
		t.Errorf("a second export did not wait for the first (err %v)", err)
	default:
	}
	close(resume)
	for range 2 {
		if err := <-exports; err != nil {
			t.Errorf("export: %v", err)
		}
	}
}

// Pages of one account read its history one after another, and all of them
// answer.
func TestPagesOfOneAccountTakeTurnsReadingItsHistory(t *testing.T) {
	history := newLongHistoryApp(t, "history-turns@example.com")
	history.seed(t, 60, "note")

	var reads atomic.Int32
	reached, resume := make(chan struct{}), make(chan struct{})
	block := func(*gorm.DB) {
		if reads.Add(1) == 1 {
			close(reached)
		}
		<-resume
	}
	history.historyRead.Store(&block)
	var pages sync.WaitGroup
	open := func(path string) {
		pages.Go(func() {
			response, _, err := history.get(path, "gzip")
			if err != nil || response.StatusCode != http.StatusOK {
				t.Errorf("GET %s: %v, %v", path, response, err)
			}
		})
	}
	open("/stats")
	<-reached
	for _, path := range []string{"/stats", "/dashboard", "/settings", "/api/v1/exports/json"} {
		open(path)
	}
	time.Sleep(500 * time.Millisecond)
	if got := reads.Load(); got != 1 {
		t.Errorf("%d requests of one account read its history at once, want 1", got)
	}
	close(resume)
	pages.Wait()
}

// longHistoryMemoryLimit is what one account's parallel requests may add to the
// live heap. They add about 30 MiB, and several times that once a history read
// carries the notes or takes no turn.
const longHistoryMemoryLimit = 80 << 20

// An account full of the longest notes opens every page and export several
// times at once. Before the reads were bounded, six dashboards of 20 000 such
// days took over 1 GiB.
func TestParallelLongHistoryReadsStayInsideTheMemoryLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds a long history")
	}
	history := newLongHistoryApp(t, "history-memory@example.com")
	const days, times = 3000, 2
	history.seed(t, days, strings.Repeat("\U0001F600", services.MaxDayNotesLength))

	// The live heap is what counts, so the collector runs often enough for the
	// sampled value to follow it.
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	debug.FreeOSMemory()
	heap := func() int64 {
		sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		metrics.Read(sample)
		return int64(sample[0].Value.Uint64())
	}
	before := heap()
	var peak atomic.Int64
	stop, sampled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sampled)
		for {
			peak.Store(max(peak.Load(), heap()-before))
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()

	var requests sync.WaitGroup
	paths := []string{"/dashboard", "/stats", "/settings", "/calendar", "/api/v1/exports/json", "/api/v1/exports/csv", daysPath}
	for _, path := range paths {
		for range times {
			requests.Go(func() {
				request, err := http.NewRequest(http.MethodGet, "http://"+history.address+path, nil)
				if err != nil {
					t.Error(err)
					return
				}
				request.Header.Set("Cookie", history.cookie)
				response, err := http.DefaultClient.Do(request)
				if err != nil {
					t.Errorf("GET %s: %v", path, err)
					return
				}
				defer func() { _ = response.Body.Close() }()
				if _, err := io.Copy(io.Discard, response.Body); err != nil || response.StatusCode != http.StatusOK {
					t.Errorf("GET %s: %d, %v", path, response.StatusCode, err)
				}
			})
		}
	}
	requests.Wait()
	close(stop)
	<-sampled
	t.Logf("%d parallel requests over %d days added %d MiB", times*len(paths), days, peak.Load()>>20)
	if peak.Load() > longHistoryMemoryLimit {
		t.Fatalf("the requests added %d MiB to the heap, want at most %d", peak.Load()>>20, longHistoryMemoryLimit>>20)
	}
}
