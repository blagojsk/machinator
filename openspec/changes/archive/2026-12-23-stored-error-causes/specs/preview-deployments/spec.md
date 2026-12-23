## ADDED Requirements

### Requirement: A failure that is no refusal is not recorded as a skip
The webhook and the poll SHALL record `preview_skipped` for a preview that cannot be made only when the reason is a
refusal or a named state such as "not found", with that reason's text. Any other failure MUST be logged and tried
again, and MUST NOT be recorded as a skip. A manual request is answered as before.

#### Scenario: A read fails while a preview is named
- **WHEN** the database fails while the webhook or the poll checks a preview's name or host
- **THEN** no `preview_skipped` event is recorded, the hub logs the cause, and a later poll tries again

#### Scenario: One application of several fails
- **WHEN** a pull request is previewed for two applications and the first one's preview fails for no refusal
- **THEN** the second one's preview is still made, and the failure is logged
