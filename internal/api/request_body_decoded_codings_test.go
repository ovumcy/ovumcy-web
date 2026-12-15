package api

import (
	"bytes"
	"strings"
	"testing"

	"github.com/valyala/fasthttp"
)

// TestDecodedBodyExceedsBoundsEveryCodingFiberDecodes: each coding fiber's Body
// undoes is decoded under the cap, an identity stage passes the body through
// unchanged, and a chain longer than any client sends is left to fiber, which
// refuses it itself.
func TestDecodedBodyExceedsBoundsEveryCodingFiberDecodes(t *testing.T) {
	t.Parallel()

	const limit = 1024
	small := bytes.Repeat([]byte("a"), limit/2)
	large := bytes.Repeat([]byte("a"), limit*4)
	encoders := map[string]func(dst, src []byte) []byte{
		"gzip":    fasthttp.AppendGzipBytes,
		"br":      fasthttp.AppendBrotliBytes,
		"deflate": fasthttp.AppendDeflateBytes,
		"zstd":    fasthttp.AppendZstdBytes,
	}
	request := func(contentEncoding string, body []byte) *fasthttp.Request {
		r := &fasthttp.Request{}
		r.Header.Set(fasthttp.HeaderContentEncoding, contentEncoding)
		r.SetBodyRaw(body)
		return r
	}
	for coding, encode := range encoders {
		for _, header := range []string{coding, coding + ", identity"} {
			if decodedBodyExceeds(request(header, encode(nil, small)), limit) {
				t.Errorf("%q: a body inside the cap was reported over it", header)
			}
			if !decodedBodyExceeds(request(header, encode(nil, large)), limit) {
				t.Errorf("%q: a body past the cap was not reported", header)
			}
		}
	}
	tooMany := strings.TrimSuffix(strings.Repeat("identity, ", maxDecodedContentCodings+1), ", ")
	if decodedBodyExceeds(request(tooMany, large), limit) {
		t.Errorf("a chain of %d codings is fiber's to refuse, not this check's", maxDecodedContentCodings+1)
	}
}
