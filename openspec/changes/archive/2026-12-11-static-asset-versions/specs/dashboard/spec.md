## ADDED Requirements

### Requirement: Static asset URLs carry the file's hash
Every URL under `/static/` that the dashboard writes SHALL carry `?v=` and the first 12 hex characters of the
SHA-256 of the file the binary embeds, computed once at start. A request whose `v` equals that value SHALL be
answered `Cache-Control: public, max-age=31536000, immutable`; a request with no `v`, or another value, SHALL be
answered `Cache-Control: no-cache`. A template naming a file the binary does not embed SHALL fail to execute.

#### Scenario: A release changes the stylesheet
- **WHEN** a browser that cached the old `app.css` loads a page from a hub whose `app.css` changed
- **THEN** the page names `app.css` with a new `v`, and the browser fetches it

#### Scenario: An old URL
- **WHEN** `/static/app.css` is requested with no `v` or a `v` of another build
- **THEN** it is served with `Cache-Control: no-cache`
