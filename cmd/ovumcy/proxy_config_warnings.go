package main

import (
	"fmt"
	"net"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/ovumcy/ovumcy-web/internal/logsafe"
)

// proxyConfigWarnings names the proxy settings that boot but weaken client-IP
// keying without a word (OVW-023). Warnings, not refusals: each can be a
// deliberate choice an existing deployment already runs on.
func proxyConfigWarnings(proxy proxySettings) []string {
	var warnings []string
	if !proxy.Enabled {
		if err := validateTrustedProxies(proxy.TrustedProxies); err != nil {
			warnings = append(warnings, fmt.Sprintf("WARNING: TRUST_PROXY_ENABLED=false, so TRUSTED_PROXIES is not used, but it would refuse to boot once trust is on: %s.", logsafe.BootError(err)))
		}
		return warnings
	}
	header := strings.TrimSpace(proxy.Header)
	if !strings.EqualFold(header, fiber.HeaderXForwardedFor) && !strings.EqualFold(header, "X-Real-IP") {
		warnings = append(warnings, fmt.Sprintf("WARNING: PROXY_HEADER=%q is neither X-Real-IP nor X-Forwarded-For — unless your proxy overwrites this header on every request, a client can set it and pick the address the rate limiters key on.", header))
	}
	for _, entry := range proxy.TrustedProxies {
		if _, network, err := net.ParseCIDR(entry); err == nil {
			if trustsEveryAddress(network) {
				warnings = append(warnings, fmt.Sprintf("WARNING: TRUSTED_PROXIES includes %s, which trusts every address of its family — any client can supply its own forwarded address or share one rate-limit bucket with every other. List only your proxy's address or network.", entry))
			}
		}
	}
	return warnings
}

// trustsEveryAddress checks containment, not the prefix length: Go reads
// ::ffff:0:0/96 as 0.0.0.0/0, so a /96 can trust every IPv4 peer.
func trustsEveryAddress(network *net.IPNet) bool {
	allV6 := net.IP{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	return (network.Contains(net.IPv4zero) && network.Contains(net.IPv4bcast)) ||
		(network.Contains(net.IPv6zero) && network.Contains(allV6))
}
