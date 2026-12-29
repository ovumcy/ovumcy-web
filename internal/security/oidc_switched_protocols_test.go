package security

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// A provider that answers 101 Switching Protocols and then falls silent hands
// its connection over to the caller, out of reach of the client timeout. The
// answer is refused at once and the connection closed.
func TestOIDCClientRefusesASwitchingProtocolsAnswer(t *testing.T) {
	closed := make(chan struct{}, 1)
	var mu sync.Mutex
	var held []net.Conn
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(writer).Hijack()
		if err != nil {
			return
		}
		mu.Lock()
		held = append(held, conn)
		mu.Unlock()
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: x\r\nConnection: Upgrade\r\n\r\n")
		_, _ = io.Copy(io.Discard, conn)
		closed <- struct{}{}
	}))
	t.Cleanup(func() {
		mu.Lock()
		for _, conn := range held {
			_ = conn.Close()
		}
		mu.Unlock()
		server.Close()
	})

	result := make(chan error, 1)
	go func() {
		response, err := newOIDCHTTPClient(OIDCConfig{IssuerURL: server.URL}).Get(server.URL)
		if err == nil {
			// What the libraries do with every answer.
			_, err = io.ReadAll(response.Body)
			_ = response.Body.Close()
		}
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, errOIDCSwitchedProtocols) {
			t.Errorf("a 101 answer ends with %v, want it refused", err)
		}
	case <-time.After(defaultOIDCHTTPTimeout + 5*time.Second):
		t.Fatal("the request still waits on the connection of a 101 answer")
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("the connection of a 101 answer stays open")
	}
}
