vt323.woff2 is the "latin" subset of the VT323 typeface by Peter Hull,
distributed via Google Fonts (https://fonts.google.com/specimen/VT323),
licensed under the SIL Open Font License 1.1 (https://openfontlicense.org).
Downloaded from https://fonts.gstatic.com/s/vt323/v18/pxiKyp0ihIEF2isfFJU.woff2
on 2026-06-24.

It lives in its own package because both the admin UI (served at
static/fonts/vt323.woff2) and the retro upload page (inlined as a data: URI)
use it. Vendored rather than linked from a CDN so neither has a runtime
network dependency.
