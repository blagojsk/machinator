## Why

The dashboard's CSS and JavaScript are served at fixed URLs (`/static/app.css`, `/static/htmx.min.js`, ...) with
`Cache-Control: public, max-age=86400`. A release that changes `app.css` keeps the URL, so a browser that already
holds the file keeps the old one for up to a day: new markup with old styling. The two-factor browser drive showed
it — the QR code 961 px wide because the cached `app.css` predated its cap.

## What Changes

- Every `/static/` URL a template writes carries the first 12 hex characters of the SHA-256 of the embedded file,
  `/static/app.css?v=<hash>`, through one template function, `static`, computed once at start from the embedded
  files. A name the embed does not hold fails the template's execution, and a test renders every page.
- A request whose `v` matches the file's hash is answered `Cache-Control: public, max-age=31536000, immutable`; a
  request with no `v` or another one is answered `Cache-Control: no-cache`, so a stale page still revalidates.
- No URL path changes; nothing outside the dashboard reads these files.

## Status

Built and archived with its code on `batch/housekeeping` (#163), 2026-12-11. Planned as batch 0 of the
roadmap (owner, 2026-12-11). Driven on a scratch hub: `app.css?v=62fae3baafbe` served immutable for a year, the
bare and an old URL `no-cache`.

## Impact

`internal/hub/web` (templates, the static handler) and the `dashboard` spec. No migration, no dependency, no route.
