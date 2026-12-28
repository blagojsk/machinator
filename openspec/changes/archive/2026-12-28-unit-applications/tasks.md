## 1. Discovery

- [x] 1.1 `--app-units` is parsed and a malformed glob refused. Verified by `TestUsageErrors`.
- [x] 1.2 Matching services are discovered applications with a health. Verified by `TestDiscoverUnits` and
      `TestUnitHealth`.
- [x] 1.3 The list, the overview and the counts agree. Verified by `TestOverviewCountsWhatTheHostLists` and
      `TestUnitsOnHosts`.

## 2. Dashboard

- [x] 2.1 One table on the host page and a count on the overview. Verified by `TestServicesAreApplications`.
