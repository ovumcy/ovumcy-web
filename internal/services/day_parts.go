package services

import (
	"context"
	"io"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/models"
)

// daysPerPart is how many stored days a long answer reads at a time. A note is
// up to 2000 characters, so a part holds at most about 800 KB of them.
const daysPerPart = 100

// datesPerPart is how many calendar days a part may span. An account has one
// row a date, so a part planned over few days stays bounded when a restore
// fills the gaps between them before it is read.
const datesPerPart = 366

// dayParts cuts an owner's stored days into ranges of at most daysPerPart days
// over at most datesPerPart dates, so an answer that carries the notes of a
// whole history never holds them all.
//
// The parts are separate reads, not one snapshot: a day changed while the
// answer is on its way comes as it is when its part is read.
type dayParts struct {
	bounds [][2]time.Time
	days   int
}

// newDayParts plans the parts over logs, which are in date order. The bounds are
// the stored calendar dates at UTC midnight and are read back in UTC: a date the
// owner's zone skipped does not exist there, so a bound in that zone would name
// the day before.
func newDayParts(logs []models.DailyLog) dayParts {
	parts := dayParts{days: len(logs)}
	for start := 0; start < len(logs); {
		first := dateOnly(logs[start].Date)
		last, end := first, start+1
		for ; end < min(start+daysPerPart, len(logs)); end++ {
			day := dateOnly(logs[end].Date)
			if CalendarDaysBetween(first, day) >= datesPerPart {
				break
			}
			last = day
		}
		parts.bounds = append(parts.bounds, [2]time.Time{first, last})
		start = end
	}
	return parts
}

// next returns the bounds of the next part, or io.EOF after the last one.
func (parts *dayParts) next() (from time.Time, to time.Time, err error) {
	if len(parts.bounds) == 0 {
		return time.Time{}, time.Time{}, io.EOF
	}
	bounds := parts.bounds[0]
	parts.bounds = parts.bounds[1:]
	return bounds[0], bounds[1], nil
}

// ViewerDays is a range of the owner's days, read part by part.
type ViewerDays struct {
	days   ViewerDayReader
	userID uint
	parts  dayParts
}

// Count is how many days the range held when it was opened.
func (viewed *ViewerDays) Count() int {
	return viewed.parts.days
}

// Next returns the next days, oldest first, or io.EOF after the last ones.
func (viewed *ViewerDays) Next(ctx context.Context) ([]models.DailyLog, error) {
	from, to, err := viewed.parts.next()
	if err != nil {
		return nil, err
	}
	return viewed.days.FetchLogsForOptionalRange(ctx, viewed.userID, &from, &to, time.UTC)
}
