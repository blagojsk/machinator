# Website

## Purpose

The project's website, https://machinator.io: which files it is, what its root answers, the headers every page is
served with, and how a change to it is committed.

## Requirements

### Requirement: The website is the files in `site/`, published as they stand

The website, https://machinator.io, SHALL be the files in `site/`, served by a Cloudflare Worker of static assets with
no build step. The root `wrangler.jsonc` SHALL hold this, and nothing else but blank lines and `//` comment lines:

```wrangler.jsonc
{
  "name": "machinator-io",
  "compatibility_date": "2026-12-16",
  "assets": {
    "directory": "./site",
    "not_found_handling": "404-page"
  }
}
```

There SHALL be no script and no binding, and no file outside `site/` SHALL be published. Every page, style and icon
SHALL be a file a person can edit by hand, and no page SHALL carry an inline style or script: the content security
policy blocks both.

#### Scenario: A file is added outside `site/`

- **WHEN** a file is added anywhere in the repository but `site/`
- **THEN** no path on the website answers with it

#### Scenario: A visitor asks for a path that does not exist

- **WHEN** a visitor requests a path that no file and no rule covers
- **THEN** `404.html` answers, with status 404

### Requirement: The root serves the coming-soon page

`site/_redirects` SHALL hold these two rules, and nothing else but blank lines and `#` comment lines. The first
rewrites the root and leaves the address at `/`:

```site/_redirects
/ /soon 200
/index.html / 302
```

The page SHALL carry no form; its one link is the contact address.

#### Scenario: A visitor opens the website

- **WHEN** a visitor requests `/`
- **THEN** `soon.html` answers with status 200 and no redirect

#### Scenario: A visitor asks for the index file

- **WHEN** a visitor requests `/index.html`
- **THEN** the answer is a 302 to `/`

### Requirement: Every page is served with the security headers

`site/_headers` SHALL hold these headers for every path, and nothing else but blank lines and `#` comment lines:

```site/_headers
/*
  X-Content-Type-Options: nosniff
  Referrer-Policy: strict-origin-when-cross-origin
  Content-Security-Policy: default-src 'self'; style-src 'self' fonts.googleapis.com; font-src fonts.gstatic.com
  Content-Security-Policy: base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'
```

A browser applies both policies. Fonts load from `fonts.gstatic.com` only, not from `site/`, and images from `site/`
only, not from a `data:` address.

#### Scenario: A page tries to load a script from another origin

- **WHEN** a page on the website asks for a script from any other origin
- **THEN** the browser blocks it

#### Scenario: Another site frames a page

- **WHEN** a page of another site puts the website in a frame
- **THEN** the browser refuses to show it

### Requirement: The gate checks what the website publishes

`make site-check`, part of `make quick`, SHALL read the three code blocks above from this file and fail when
`wrangler.jsonc`, `site/_redirects` or `site/_headers` differs from its block, or when `soon.html` or `404.html` is
missing or empty. So a change to one of the three is made there and here, in one commit.

#### Scenario: A policy line is lost

- **WHEN** a branch removes one of the two `Content-Security-Policy` lines
- **THEN** `make check` fails and names `site/_headers`

#### Scenario: The assets directory is changed

- **WHEN** a branch sets the assets directory in `wrangler.jsonc` to the repository's root
- **THEN** `make check` fails and names `wrangler.jsonc`

### Requirement: A change to the website cuts no release

A commit that changes only the website SHALL be of type `chore` or `docs`: any other type that releases would publish
a new version of the program for it.

#### Scenario: Only the website changed

- **WHEN** a merge into `master` holds only `chore(site)` commits
- **THEN** the release workflow makes no release
