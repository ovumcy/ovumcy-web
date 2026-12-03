package services

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// exportBenchLogs logs a timed BBT reading every day for readings days, with
// a period opening a cycle every cycleLength days and one more closing the
// last, so all readings fall in completed cycles.
func exportBenchLogs(readings int, cycleLength int) ([]models.DailyLog, time.Time) {
	start := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	logs := make([]models.DailyLog, 0, readings+1)
	for day := range readings {
		value := 36.4 + float64(day%7)*0.05
		minutes := 390 + (day*37)%50
		if day%11 == 0 {
			minutes = (minutes + 180) % minutesPerDay
		}
		logs = append(logs, models.DailyLog{
			Date:           start.AddDate(0, 0, day),
			IsPeriod:       day%cycleLength < 4,
			BBT:            &value,
			BBTTimeMinutes: &minutes,
		})
	}
	logs = append(logs, models.DailyLog{Date: start.AddDate(0, 0, readings), IsPeriod: true})
	return logs, start.AddDate(0, 0, readings+30)
}

// go test ./internal/services -run '^$' -bench 'BenchmarkExport(BuildCycles|CSVRowsInCycles)' -benchmem
func BenchmarkExportBuildCycles(b *testing.B) {
	for _, readings := range []int{100, 400, 1600} {
		b.Run(fmt.Sprintf("one_cycle/readings=%d", readings), func(b *testing.B) {
			benchmarkExportBuildCycles(b, readings, readings)
		})
		b.Run(fmt.Sprintf("28_day_cycles/readings=%d", readings), func(b *testing.B) {
			benchmarkExportBuildCycles(b, readings, 28)
		})
	}
}

func benchmarkExportBuildCycles(b *testing.B, readings int, cycleLength int) {
	logs, today := exportBenchLogs(readings, cycleLength)
	service := NewExportService(&stubExportDayReader{logs: logs}, &stubExportSymptomReader{})
	user := &models.User{ID: 42, Role: models.RoleOwner}
	b.ResetTimer()
	for range b.N {
		if _, err := service.BuildCycles(context.Background(), user, nil, nil, today, time.UTC); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkExportCSVRowsInCycles(b *testing.B) {
	for _, readings := range []int{100, 400, 1600} {
		b.Run(fmt.Sprintf("readings=%d", readings), func(b *testing.B) {
			logs, today := exportBenchLogs(readings, 28)
			service := NewExportService(&stubExportDayReader{logs: logs}, &stubExportSymptomReader{})
			user := &models.User{ID: 42, Role: models.RoleOwner}
			b.ResetTimer()
			for range b.N {
				if _, err := service.BuildCSVRowsInCycles(context.Background(), user, nil, nil, today, time.UTC); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
