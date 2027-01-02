## 1. The lock

- [x] 1.1 A user created during a retirement cannot begin a second factor under the old key, at any point after the
      count. Verified by `TestARunningHubSealsNoSecondFactorOnceTheKeyIsGone`, whose cases fail without the lock.
- [x] 1.2 A retirement that fails on what it counted or finds left says to stop the hub. Verified by
      `TestRetireSecretsKeyRefusesAndChangesNothing`.
