### Dependencies
- Fiber 3.8.0 and fasthttp 1.83.0. Static assets keep their `public, max-age=3600` Cache-Control, which Fiber 3.8 would otherwise send without `public`.
