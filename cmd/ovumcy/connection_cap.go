package main

import (
	"log"
	"net"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

const refusedConnectionsLogInterval = time.Minute

// logRefusedConnections reports connections refused at the MAX_OPEN_CONNECTIONS
// cap, at most once per refusedConnectionsLogInterval. fasthttp answers those
// itself, with a bare 503 before any request is read, and fiber discards
// fasthttp's own log line, so without this the refusals leave no trace. The peer
// address is left out: behind a proxy it is the proxy's.
func logRefusedConnections(app *fiber.App) {
	server := app.Server()
	var (
		mu       sync.Mutex
		reported uint32
		lastLine time.Time
	)
	server.ConnState = func(_ net.Conn, state fasthttp.ConnState) {
		if state != fasthttp.StateClosed {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		refused := server.GetRejectedConnectionsCount()
		if refused == reported || time.Since(lastLine) < refusedConnectionsLogInterval {
			return
		}
		log.Printf("connections refused: %d since the last such line — %d were already open, the MAX_OPEN_CONNECTIONS limit", refused-reported, server.Concurrency)
		reported, lastLine = refused, time.Now()
	}
}
