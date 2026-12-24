## MODIFIED Requirements

### Requirement: The object store client signs its own requests with a Signature Version 4 of machinator's own

The object store SHALL be reached with `net/http` and a Signature Version 4 of machinator's own: three verbs against
one bucket is a smaller thing than the SDK that would do it, exactly as Docker's API is plain HTTP over a socket.
`internal/backup.Client` SHALL put, get and delete; the signer SHALL be pinned by AWS's own published GET-Object and
PUT-Object vectors, because a signature is either exactly right or useless and nothing but a fixed vector says which.

A target SHALL be addressed path-style or virtual-host, and a key SHALL be escaped to S3's rule rather than
`net/url`'s — `$` has to reach the signature as `%24`.

Every PUT SHALL carry `Content-MD5`, the base64 MD5 of the object's bytes, among its signed headers: a bucket with
object lock refuses an upload without a digest. The digest SHALL be taken as the object is spooled, not by reading it
a second time.

#### Scenario: A key containing a dollar sign is signed
- **WHEN** an object key containing `$` is signed for a PUT or GET
- **THEN** it SHALL be escaped as `%24`, per S3's own escaping rule and not `net/url`'s

#### Scenario: An upload carries its digest
- **WHEN** an object is PUT
- **THEN** the request SHALL carry `Content-MD5` of the bytes it sends, named in `SignedHeaders`
