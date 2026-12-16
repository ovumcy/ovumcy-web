package cli

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	defaultHealthcheckPort    = "8080"
	defaultHealthcheckTimeout = 5 * time.Second
	healthcheckPath           = "/healthz"
	readycheckPath            = "/readyz"
	// healthcheckResponseHeaderLimit caps the response HEADER block, which Go
	// otherwise lets grow to 10 MiB. Sized like
	// webhookResponseHeaderLimit (internal/services/webhook_delivery.go).
	healthcheckResponseHeaderLimit = 16 * 1024
)

// RunHealthcheckCommand probes the local server's /healthz endpoint and returns
// nil on a successful 2xx response. It is designed for use as a container
// healthcheck in scratch-based runtime images where no external HTTP client
// (curl/wget) is available.
func RunHealthcheckCommand(listenAddress string, port string, timeout time.Duration) error {
	return probeHealthEndpoint(localProbeURL(healthcheckPath, listenAddress, port), probeTimeoutOrDefault(timeout))
}

// RunReadycheckCommand probes the local server's /readyz endpoint the same way,
// so an operator on a shell-free scratch image can ask whether the process can
// actually serve traffic rather than only whether it is alive. It is
// deliberately NOT the container healthcheck: that stays on /healthz so a
// transient storage failure cannot turn into a restart loop.
func RunReadycheckCommand(listenAddress string, port string, timeout time.Duration) error {
	return probeHealthEndpoint(localProbeURL(readycheckPath, listenAddress, port), probeTimeoutOrDefault(timeout))
}

// localProbeURL addresses the probe at the server's listener, falling back to
// the image's default port when PORT is unset.
func localProbeURL(path string, listenAddress string, port string) string {
	port = strings.TrimSpace(port)
	if port == "" {
		port = defaultHealthcheckPort
	}
	return "http://" + net.JoinHostPort(probeHost(listenAddress), port) + path
}

// probeHost probes a wildcard bind on IPv4 loopback: the server binds "::"
// dual-stack, which accepts IPv4 too, while a container whose IPv6 is
// disabled carries no ::1 on its loopback interface.
func probeHost(listenAddress string) string {
	ip := net.ParseIP(listenAddress)
	if ip == nil || ip.IsUnspecified() {
		return "127.0.0.1"
	}
	return ip.String()
}

func probeTimeoutOrDefault(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return defaultHealthcheckTimeout
	}
	return timeout
}

func probeHealthEndpoint(url string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build healthcheck request: %w", err)
	}

	client := &http.Client{
		Timeout: timeout,
		// A redirect would carry the probe off the instance's own listener;
		// the 3xx is answered as a failed probe instead.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: (&net.Dialer{
				Timeout: timeout,
			}).DialContext,
			MaxResponseHeaderBytes: healthcheckResponseHeaderLimit,
		},
	}
	response, err := client.Do(request)
	if err != nil {
		// The message names the probed path, not the command: this function
		// now serves both healthcheck and readycheck, and an operator reading
		// a failure mid-incident needs to know which probe answered.
		return fmt.Errorf("probe %s failed: %w", url, err)
	}
	defer func() {
		_ = response.Body.Close()
	}()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("probe %s returned status %d", url, response.StatusCode)
	}
	return nil
}
