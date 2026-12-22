## Status

Built and archived with its code. Fixes blagojsk/machinator#2.

## Why

A bucket with object lock refuses a PUT that carries neither `Content-MD5` nor an `x-amz-checksum-*` header (S3's own
`PutObject` reference), and `internal/backup.Client.Put` sent neither, so no backup could be written to one.

**What already exists that it builds on.** Both writers, the agent's database backups and the hub's own backup, upload
through `internal/backup.Client.Put`, and both already hash the object as they spool it. There is no multipart upload
and no other request that writes an object.

## What Changes

- `Put` sends `Content-MD5`, among the signed headers. The digest is taken in the same pass as the SHA-256.
- `Content-MD5` rather than `x-amz-checksum-sha256`: it is part of `PutObject` on every S3-compatible store, and the
  newer checksum headers are not (some stores refuse them), while the header goes to every bucket, locked or not.
- The README no longer says a bucket with object lock is unsupported.
