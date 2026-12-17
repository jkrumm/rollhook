package server

import "net/http"

// scalarHTML serves the API reference UI. The script is pinned to an exact
// version and file with Subresource Integrity, so a changed CDN file is refused
// instead of running on the dashboard's origin (where rh_token lives). To bump:
// take dist/browser/standalone.js from the npm tarball of the new version and
// set integrity to "sha384-" + base64(sha384(file)).
const scalarHTML = `<!doctype html>
<html>
<head><title>RollHook API</title><meta charset="utf-8"/></head>
<body>
<script id="api-reference" data-url="/openapi.json"></script>
<script src="https://cdn.jsdelivr.net/npm/@scalar/api-reference@1.75.0/dist/browser/standalone.js" integrity="sha384-xgelKlDcc+BYp0O+ZYzFesLnWCgGpEbXVVZWNQT6WyZYygN01tbEMygnjPXb5OPI" crossorigin="anonymous"></script>
</body>
</html>`

// scalarCSP limits the docs page to the pinned CDN script and same-origin
// requests, so even a misbehaving script cannot send data elsewhere. Verified
// against the pinned standalone.js (1.75.0):
//   - styles are injected inline; fonts.scalar.com is only referenced from
//     @font-face rules in them (woff2), so it needs font-src, not style-src
//   - the bundle starts no Web Workers, so there is no worker-src
//   - response previews use blob: URLs in <img>/<video>/<audio> (img-src,
//     media-src). HTML/PDF previews (<iframe>/<object> on blob:) stay blocked:
//     an unsandboxed blob: frame would run response HTML on this origin.
//   - the API client's default proxy (proxy.scalar.com) is deliberately not
//     in connect-src, so "try it" requests stay same-origin.
//
// The page's only inline <script> is the empty data-url config element, which
// runs no code; TestServeScalar_InlineScriptsAllowedByCSP keeps it that way.
const scalarCSP = "default-src 'none'; " +
	"script-src https://cdn.jsdelivr.net; " +
	"style-src 'self' 'unsafe-inline'; " +
	"font-src 'self' data: https://fonts.scalar.com; " +
	"img-src 'self' data: blob:; " +
	"media-src blob:; " +
	"connect-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func serveScalar(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", scalarCSP)
	_, _ = w.Write([]byte(scalarHTML))
}
