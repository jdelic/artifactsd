static/fonts/vt323.woff2 is served from internal/webfont (the VT323 typeface,
SIL Open Font License 1.1); see internal/webfont/NOTICE.md.

static/htmx.min.js is htmx 2.0.10 (https://htmx.org), licensed under the
Zero-Clause BSD license. Downloaded from
https://unpkg.com/htmx.org@2.0.10/dist/htmx.min.js on 2026-06-24.

Both are vendored rather than linked from a CDN so the admin UI has no
runtime network dependency (embedded via Go's embed.FS, per design/09 §1).
