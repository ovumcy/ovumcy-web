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
	const (
		day            = `{"entries":[{"date":"2026-01-01","period":true,`
		ofInvalidBytes = " of invalid bytes"
	)
	oneLongValue := func(open, element, closing string) func() []byte {
		return func() []byte {
			room := hostileImportBytes - len(day) - len(open) - len(closing)
			return []byte(day + open + strings.Repeat(element, room/len(element)) + closing)
		}
	}
	distinctNames := func() []byte {
		var body strings.Builder
		body.WriteString(day + `"other_symptoms":["name"`)
		for i := 0; body.Len() < hostileImportBytes-16; i++ {
			fmt.Fprintf(&body, `,"%x"`, i)
		}
		body.WriteString(`]}]}`)
		return []byte(body.String())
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
		{"distinct symptom names", distinctNames, ErrImportTooManyCustomSymptoms},
		{"blank cycle factors", func() []byte { return repeatedImportJSON(day+`"cycle_factors":[`, `""`, `]}]}`) }, nil},
		{"unknown cycle factors", func() []byte { return repeatedImportJSON(day+`"cycle_factors":[`, `"a"`, `]}]}`) }, nil},
		{"a symptom name of many words", oneLongValue(`"other_symptoms":["é`, " a", `"]}]}`), nil},
		{"a symptom name" + ofInvalidBytes, oneLongValue(`"other_symptoms":["`, "\xff", `"]}]}`), nil},
		{"a cycle factor" + ofInvalidBytes, oneLongValue(`"cycle_factors":["`, "\xff", `"]}]}`), nil},
		{"a note" + ofInvalidBytes, oneLongValue(`"notes":"`, "\xff", `"}]}`), nil},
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
			// Every invalid byte is read as the three of U+FFFD, and the decoder
			// holds the grown copy beside its own buffer.
			limit := uint64(4 * hostileImportBytes)
			if strings.HasSuffix(attack.name, ofInvalidBytes) {
				limit = 11 * hostileImportBytes
			}
			if held > limit {
				t.Errorf("the restore held %d MiB for a %d MiB body, want at most %d", held>>20, len(raw)>>20, limit>>20)
			}
		})
	}
}
