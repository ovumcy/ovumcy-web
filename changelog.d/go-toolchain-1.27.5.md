### Security

- **Go toolchain bumped to 1.27.5.** The module's `go` line (`go.mod`) and the runtime image's builder stage (`golang:1.27.5-alpine3.24` in the `Dockerfile`) both move, which clears GO-2026-7037, GO-2026-7038, GO-2026-7039, GO-2026-7049 and GO-2026-7052 in the standard library (`net/http`, `mime/multipart`, `encoding/json` and others), reported by govulncheck. The final runtime stage is unchanged.
- **`golang.org/x/net` 0.64.0** clears GO-2026-7051. `golang.org/x/crypto` 0.60.0, `golang.org/x/sys` 0.51.0 and `github.com/coreos/go-oidc/v3` 3.22.0 move with it; `github.com/valyala/fasthttp` stays at 1.81.0 until a Fiber release serves static files under 1.82.
