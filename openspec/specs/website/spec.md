# Website

## Purpose

The project's website, https://machinator.io: which files it is, what its root answers, the headers every page is
served with, and how a change to it is committed.

## Requirements

### Requirement: The website is the files in `site/`, published as they stand

The website, https://machinator.io, SHALL be the files in `site/`, served by a Cloudflare Worker of static assets with
no build step. The root `wrangler.jsonc` SHALL name the Worker, a compatibility date, `./site` as the assets directory
and `404-page` as the answer to an unknown path, and nothing else: no script and no binding. No file outside `site/`
SHALL be published. Every page, style and icon SHALL be a file a person can edit by hand, and no page SHALL carry an
inline style or script, which the content security policy blocks.

#### Scenario: A file is added outside `site/`

- **WHEN** a file is added anywhere in the repository but `site/`
- **THEN** no path on the website answers with it

#### Scenario: A visitor asks for a path that does not exist

- **WHEN** a visitor requests a path that no file and no rule covers
- **THEN** `404.html` answers, with status 404

### Requirement: The root serves the coming-soon page

`site/_redirects` SHALL rewrite `/` to `/soon` with status 200, so the address stays `/`. The page SHALL carry no
form; its one link is the contact address.

#### Scenario: A visitor opens the website

- **WHEN** a visitor requests `/`
- **THEN** `soon.html` answers with status 200 and no redirect

### Requirement: Every page is served with the security headers

`site/_headers` SHALL set, on every path, `X-Content-Type-Options: nosniff`, `Referrer-Policy:
strict-origin-when-cross-origin` and content security policies that together allow the site's own files, styles from
`fonts.googleapis.com` and fonts from `fonts.gstatic.com`, and forbid plugins, a `<base>` element, form submission and
framing by any page.

#### Scenario: A page tries to load a script from another origin

- **WHEN** a page on the website asks for a script from any other origin
- **THEN** the browser blocks it

#### Scenario: Another site frames a page

- **WHEN** a page of another site puts the website in a frame
- **THEN** the browser refuses to show it

### Requirement: A change to the website cuts no release

A commit that changes only the website SHALL be of type `chore` or `docs`: any other type that releases would publish
a new version of the program for it.

#### Scenario: Only the website changed

- **WHEN** a merge into `master` holds only `chore(site)` commits
- **THEN** the release workflow makes no release
