## 1. The lock

- [x] 1.1 A user created during a retirement cannot begin a second factor under the old key. Verified by
      `TestARunningHubSealsNoSecondFactorOnceTheKeyIsGone`, whose new case fails without the lock.
