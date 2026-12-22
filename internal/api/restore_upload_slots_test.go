package api

import (
	"testing"
	"time"

	"github.com/valyala/fasthttp"
)

// A slot whose request was never given back ends by itself, and not before a
// restore that used the whole read limit and the whole request budget is over.
func TestRestoreUploadSlotEndsByItself(t *testing.T) {
	t.Parallel()
	if longest := restoreUploadRetryAfter + RequestBudget; restoreUploadSlotLifetime <= longest {
		t.Fatalf("a slot lasts %s, a restore may take %s", restoreUploadSlotLifetime, longest)
	}

	var slots restoreUploadSlots
	now := time.Now()
	lost, next := &fasthttp.RequestHeader{}, &fasthttp.RequestHeader{}
	if !slots.take(lost, 1, now) {
		t.Fatal("the first restore got no slot")
	}
	if slots.take(next, 1, now.Add(restoreUploadSlotLifetime-time.Second)) {
		t.Fatal("a second restore of the account got a slot while the first held one")
	}
	if !slots.take(next, 1, now.Add(restoreUploadSlotLifetime)) {
		t.Fatal("the slot of a request that never came back is still held")
	}
}

// fasthttp reuses a request head once its request is over. A slot left on it
// counts for nobody, and the next request on it gets a slot of its own, with the
// whole lifetime ahead.
func TestRestoreUploadSlotOnAReusedHeadStartsOver(t *testing.T) {
	t.Parallel()
	var slots restoreUploadSlots
	now := time.Now()
	reused, other := &fasthttp.RequestHeader{}, &fasthttp.RequestHeader{}
	later := now.Add(restoreUploadSlotLifetime - time.Second)
	if !slots.take(reused, 1, now) || !slots.take(reused, 1, later) {
		t.Fatal("a leftover slot kept the head's next request out")
	}
	if slots.take(other, 1, now.Add(restoreUploadSlotLifetime)) {
		t.Fatal("the second request's slot ended with the first one's")
	}
	if !slots.take(reused, 2, now) {
		t.Fatal("the reused head kept another account's slot")
	}
	if slots.take(other, 2, now) {
		t.Fatal("one account holds two slots")
	}
	if !slots.take(other, 1, now) {
		t.Fatal("the first account's old slot still counts")
	}
}
