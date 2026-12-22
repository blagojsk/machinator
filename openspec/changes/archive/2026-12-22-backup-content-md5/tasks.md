## 1. Content-MD5 on every upload

- [x] 1.1 Take SHA-256 and MD5 in one pass in both writers and send `Content-MD5` from `Put`. Verified by
      `TestPutSendsTheContentMD5` and by both packages' object store fakes, which refuse a PUT without it.
- [x] 1.2 Say what object lock means for pruning in the README.
