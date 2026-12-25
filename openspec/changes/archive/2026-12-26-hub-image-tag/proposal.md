## Status

Built 2026-12-26.

## Why

`install.sh hub` could not start a hub from any release: it wrote the release's tag, `v0.34.2`, into `.env` as the image
tag, while the images are tagged `0.34.2`. `docker compose` then found no image. Giving the version without its `v` did
not help, since the binary's download uses the release's tag. `hub update --version` inside a container printed the same
wrong tag.

`install.sh hub` also ended, with curl's exit code and without its closing instructions, when the hub was still starting
at the first look. Both were found by installing v0.34.2 on a fresh machine.

## What Changes

- `install.sh hub` and `hub update` drop the `v` where they name an image.
- `install.sh hub` waits up to 60 seconds for a hub that refuses or drops the first connections.

## Capabilities

### Modified Capabilities

- `configuration`: what `MACHINATOR_VERSION` holds.
- `release`: `install.sh hub` waits for a hub that is still starting.

## Impact

Running the installer again repairs an install that failed. `latest`, the default without the installer, always worked.
