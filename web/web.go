package web

import "embed"

// HTMXVersion records the vendored version of web/static/js/htmx.min.js.
const HTMXVersion = "4.0.2"

// FS embeds HTML templates and static assets (including vendored htmx 4.0.2,
// app.js, and the generated Tailwind stylesheet).
//
//go:embed templates static
var FS embed.FS
