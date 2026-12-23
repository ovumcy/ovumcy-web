package db

import (
	"context"
	"io"
	"log"
	"os"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"github.com/ovumcy/ovumcy-web/internal/logstamp"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Scan runs its query under gorm's own recorder, which asks this hook and not
// the configured logger, and by default keeps the values: a failed Scan would
// print a symptom name in its SQL text.
func init() {
	gormlogger.RecorderParamsFilter = func(_ context.Context, sql string, _ ...any) (string, []any) {
		return sql, nil
	}
}

func newGORMConfig(output io.Writer) *gorm.Config {
	return &gorm.Config{
		Logger:         newDatabaseLogger(output),
		TranslateError: true,
	}
}

// redactingWriter passes every error value gorm prints (a failed query, a
// failed initialization) through the log redactor. The other arguments are
// gorm's own: the call site, the duration, the row count and the SQL text,
// whose parameters ParameterizedQueries and the recorder hook above withhold.
type redactingWriter struct{ out *log.Logger }

func (w redactingWriter) Printf(format string, args ...any) {
	redacted := make([]any, len(args))
	for index, arg := range args {
		if failure, ok := arg.(error); ok {
			arg = logsafe.Error(failure)
		}
		redacted[index] = arg
	}
	w.out.Printf(format, redacted...)
}

func newDatabaseLogger(output io.Writer) gormlogger.Interface {
	if output == nil {
		output = os.Stdout
	}

	return gormlogger.New(
		redactingWriter{out: log.New(logstamp.Writer{Out: output, Stream: logstamp.StreamDB}, "", 0)},
		gormlogger.Config{
			SlowThreshold:             time.Second,
			LogLevel:                  gormlogger.Warn,
			IgnoreRecordNotFoundError: true,
			Colorful:                  !logstamp.JSON(), // no ANSI codes in a JSON field
			ParameterizedQueries:      true,
		},
	)
}
