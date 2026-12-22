package main

import (
	"io"
	"log"
	"os"

	fiberlog "github.com/gofiber/fiber/v3/log"
	"github.com/ovumcy/ovumcy-web/internal/logsafe"
	"github.com/ovumcy/ovumcy-web/internal/logstamp"
)

// codecov:ignore:start -- main() composition-root wiring: fatal-exits on a
// refused LOG_FORMAT. configureLogFormat is unit-tested directly; the log.Fatal
// path cannot run under `go test`.
func mustConfigureLogFormat() {
	if err := configureLogFormat(os.Stderr); err != nil {
		log.Fatal(logsafe.BootError(err))
	}
}

// codecov:ignore:end

// configureLogFormat applies LOG_FORMAT before anything logs, the operator CLI
// included. In JSON mode the web framework's own logger, which otherwise
// writes past the process writer, is sent through it to frameworkLogs. In text
// mode nothing is touched.
func configureLogFormat(frameworkLogs io.Writer) error {
	isJSON, err := logstamp.ParseFormat(os.Getenv("LOG_FORMAT"))
	if err != nil {
		return err
	}
	logstamp.SetJSON(isJSON)
	if isJSON {
		fiberlog.SetOutput(logstamp.Writer{Out: frameworkLogs})
	}
	return nil
}
