## ADDED Requirements

### Requirement: A dump can be written to a bucket with object lock

Every object the hub's backup uploads SHALL carry `Content-MD5` (`databases` spec), so a bucket with object lock
accepts it. Pruning SHALL stay a DELETE that names no version: on such a bucket, which is versioned, it hides the
object and removes no locked version, and the README SHALL say that expiring old versions is the bucket's own
lifecycle rule.

#### Scenario: A backup to a locked bucket

- **WHEN** `machinator hub backup` runs against a store that refuses a PUT without a digest
- **THEN** every object is uploaded and the command exits zero
