## Status

Built on `chore/website`. Merging it changes nothing a visitor sees: the Worker `machinator-io` builds from another
repository until its owner connects it to this one, in Cloudflare's dashboard.

## Why

The website describes this program, so it belongs beside it, where anyone can read and correct it.

## What Changes

- `site/` holds what https://machinator.io serves today: the coming-soon page, the 404 page, the stylesheet, the icon
  and `robots.txt`, unchanged, with the headers and the redirects.
- A root `wrangler.jsonc` pins the Worker's assets to `site/`.
- The content security policy is written as two headers, to keep a line within 120 characters. It no longer allows
  `data:` images or fonts from the site itself; no page uses either.

## Capabilities

### New Capabilities

- `website`: which files the website is, what the root answers, its headers, and how a change to it is committed.

### Modified Capabilities

None.

## Impact

- `site/`, `wrangler.jsonc`, `README.md`. No Go code, no dependency, and no release.
