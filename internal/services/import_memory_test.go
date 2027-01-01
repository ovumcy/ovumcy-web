package services

import (
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/db"
)

// hostileImportBytes is the largest body the restore route accepts.
const hostileImportBytes = 16 << 20

// repeatedImportJSON is a body of hostileImportBytes: open, then element
// repeated with commas, then closing.
func repeatedImportJSON(open, element, closing string) []byte {
	count := (hostileImportBytes - len(open) - len(closing)) / (len(element) + 1)
	return []byte(open + strings.Repeat(element+",", count-1) + element + closing)
}

// peakHeapDuring runs work and returns the most live heap it held above what was
// live before it. The collector runs at every tenth of growth and each of its
// cycles counts what is live, so garbage not yet collected, which depends on the
// machine, is left out. The memory limit makes it work before the machine
// running the test is short of memory.
func peakHeapDuring(work func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(1 << 30))
	live := func() uint64 {
		sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
		metrics.Read(sample)
		return sample[0].Value.Uint64()
	}
	runtime.GC()
	before := live()

	stop, peak := make(chan struct{}), make(chan uint64)
	go func() {
		top := before
		for {
			top = max(top, live())
			select {
			case <-stop:
				peak <- top - before
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	work()
	close(stop)
	return <-peak
}

// ASVS V15.2.2: one restore inside the accepted size may not take memory out of
// proportion to it, whatever its bytes spell. Each body below packs as many
// values as fit where the file format allows a list, or one value that grows
// when it is decoded.
func TestASVS_V15_2_2_ARestoreTakesMemoryInProportionToItsSize(t *testing.T) {
	const day = `{"entries":[{"date":"2026-01-01","period":true,`
	oneLongValue := func(open, element, closing string) func() []byte {
		return func() []byte {
			room := hostileImportBytes - len(day) - len(open) - len(closing)
			return []byte(day + open + strings.Repeat(element, room/len(element)) + closing)
		}
	}
	distinctNames := func(first string) func() []byte {
		return func() []byte {
			var body strings.Builder
			body.WriteString(day + `"other_symptoms":["name"`)
			for i := 0; body.Len() < hostileImportBytes-17; i++ {
				fmt.Fprintf(&body, `,"%s%x"`, first, i)
			}
			body.WriteString(`]}]}`)
			return []byte(body.String())
		}
	}
	notesOfInvalidBytes := func() []byte {
		var body strings.Builder
		body.WriteString(`{"entries":[`)
		note, day := strings.Repeat("\xff", 780), time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
		for range MaxImportEntries {
			fmt.Fprintf(&body, `{"date":"%s","period":true,"notes":"%s"},`, CalendarDayKey(day), note)
			day = day.AddDate(0, 0, 1)
		}
		return []byte(strings.TrimSuffix(body.String(), ",") + `]}`)
	}
	listedSymptomsOfInvalidBytes := func() []byte {
		var body strings.Builder
		body.WriteString(`{"custom_symptoms":[`)
		text := strings.Repeat("\xff", 260)
		for range MaxImportEntries {
			fmt.Fprintf(&body, `{"name":"%s","icon":"%s","color":"%s"},`, text, text, text)
		}
		return []byte(strings.TrimSuffix(body.String(), ",") + `]}`)
	}

	for _, attack := range []struct {
		name string
		body func() []byte
		want error
	}{
		{"numbers for entries", func() []byte { return repeatedImportJSON(`{"entries":[`, `0`, `]}`) }, ErrImportTooLarge},
		{"empty entries", func() []byte { return repeatedImportJSON(`{"entries":[`, `{}`, `]}`) }, ErrImportTooLarge},
		{"blank symptom names", func() []byte { return repeatedImportJSON(day+`"other_symptoms":[`, `""`, `]}]}`) }, nil},
		{"one symptom name over and over", func() []byte { return repeatedImportJSON(day+`"other_symptoms":[`, `"a"`, `]}]}`) }, nil},
		{"distinct symptom names", distinctNames(""), ErrImportTooManyCustomSymptoms},
		{"distinct symptom names of a refused spelling", distinctNames("<"), nil},
		{"blank cycle factors", func() []byte { return repeatedImportJSON(day+`"cycle_factors":[`, `""`, `]}]}`) }, nil},
		{"unknown cycle factors", func() []byte { return repeatedImportJSON(day+`"cycle_factors":[`, `"a"`, `]}]}`) }, nil},
		{"a symptom name of many words", oneLongValue(`"other_symptoms":["é`, " a", `"]}]}`), nil},
		{"a symptom name of invalid bytes", oneLongValue(`"other_symptoms":["`, "\xff", `"]}]}`), nil},
		{"a cycle factor of invalid bytes", oneLongValue(`"cycle_factors":["`, "\xff", `"]}]}`), nil},
		{"a note of invalid bytes", oneLongValue(`"notes":"`, "\xff", `"}]}`), nil},
		{"a note of invalid bytes every day", notesOfInvalidBytes, nil},
		{"empty listed symptoms", func() []byte { return repeatedImportJSON(`{"custom_symptoms":[`, `{}`, `]}`) }, ErrImportTooLarge},
		{"listed symptoms of invalid bytes", listedSymptomsOfInvalidBytes, nil},
		{"a listed symptom of many words", func() []byte { return repeatedImportJSON(`{"custom_symptoms":[{"name":"é`, ` a`, `"}]}`) }, nil},
		{"a list outside the format", func() []byte { return repeatedImportJSON(`{"entries":[],"extra":[`, `0`, `]}`) }, nil},
	} {
		t.Run(attack.name, func(t *testing.T) {
			_, database := newDayServiceIntegration(t)
			user := createDayServiceTestUser(t, database, "import-memory@example.com")
			service := newImportServiceIntegration(t, database, NewSymptomService(db.NewRepositories(database).Symptoms))
			raw := attack.body()
			if len(raw) > hostileImportBytes {
				t.Fatalf("the body is %d bytes, past the accepted %d", len(raw), hostileImportBytes)
			}

			var err error
			started := time.Now()
			held := peakHeapDuring(func() {
				_, err = service.ImportJSON(ownerCtx(user.ID), user.ID, raw, time.UTC)
			})
			t.Logf("%d MiB held at most in %s, answer %v", held>>20, time.Since(started).Round(time.Millisecond), err)
			if !errors.Is(err, attack.want) {
				t.Errorf("answer %v, want %v", err, attack.want)
			}
			// The most a stored value grows is an invalid byte read as the three
			// of U+FFFD.
			const limit = 6 * hostileImportBytes
			if held > limit {
				t.Errorf("the restore held %d MiB for a %d MiB body, want at most %d", held>>20, len(raw)>>20, limit>>20)
			}
		})
	}
}

// A string past maxImportStringBytes is cut before it is decoded; the day must
// come out as it would from the whole string.
func TestARestoreReadsAnOverlongStringAsTooLong(t *testing.T) {
	long := strings.Repeat("a", 2*maxImportStringBytes)
	padding := strings.Repeat(" ", 2*maxImportStringBytes)
	for _, test := range []struct {
		name, fields string
		want         ImportResult
		notes        string
		symptoms     int
	}{
		{"a note", `"notes":"` + long + `"`, ImportResult{Added: 1, Adjusted: 1}, long[:MaxDayNotesLength], 0},
		{"a note of escapes", `"notes":"` + strings.Repeat(`\ud83d\ude00`, maxImportStringBytes/12+9) + `"`, ImportResult{Added: 1, Adjusted: 1}, strings.Repeat("😀", MaxDayNotesLength), 0},
		{"a note of quotes", `"notes":"a` + strings.Repeat(`\"`, maxImportStringBytes) + `"`, ImportResult{Added: 1, Adjusted: 1}, "a" + strings.Repeat(`"`, MaxDayNotesLength-1), 0},
		{"a symptom name beside a good one", `"other_symptoms":["` + long + `","Ache"]`, ImportResult{Added: 1, Adjusted: 1}, "", 1},
		{"a symptom name of two far words", `"other_symptoms":["Ache` + padding + `today"]`, ImportResult{Added: 1, Adjusted: 1}, "", 0},
		{"a cycle factor", `"cycle_factors":["` + long + `"]`, ImportResult{Rejected: 1}, "", 0},
		{"space around words", `"cycle_factors":["` + padding + `stress"],"other_symptoms":["Ache` + padding + `"],"flow":"` + padding + `"`, ImportResult{Added: 1}, "", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, database := newDayServiceIntegration(t)
			user := createDayServiceTestUser(t, database, "import-overlong@example.com")
			repositories := db.NewRepositories(database)
			service := newImportServiceIntegration(t, database, NewSymptomService(repositories.Symptoms))

			got, err := service.ImportJSON(ownerCtx(user.ID), user.ID, []byte(`{"entries":[{"date":"2026-01-01",`+test.fields+`}]}`), time.UTC)
			if err != nil || got != test.want {
				t.Fatalf("restore gave %+v, %v; want %+v", got, err, test.want)
			}
			// The read of one day: a read of the history leaves the notes out.
			date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			day, found, err := repositories.DailyLogs.FindByUserAndDayRange(ownerCtx(user.ID), user.ID, date, date.AddDate(0, 0, 1))
			if err != nil || found != (test.want.Added == 1) {
				t.Fatalf("the day is stored: %t, %v; want %d added", found, err, test.want.Added)
			}
			if day.Notes != test.notes || len(day.SymptomIDs) != test.symptoms {
				t.Errorf("stored a note of %d bytes and %d symptoms, want %d and %d", len(day.Notes), len(day.SymptomIDs), len(test.notes), test.symptoms)
			}
		})
	}
}
