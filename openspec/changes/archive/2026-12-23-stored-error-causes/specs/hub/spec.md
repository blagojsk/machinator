## ADDED Requirements

### Requirement: Stored and emitted text carries no internal cause
The deployment log, the backup log, a runbook step's output, an event and a channel test's result SHALL carry an
error's own text only when it is a refusal, a provider outage or a named state such as "not found" or "the host is not
reporting". For any other failure they SHALL say in fixed words what failed, and the hub MUST log the cause.

#### Scenario: A read fails while a deploy is prepared
- **WHEN** the database fails while the hub prepares a deployment
- **THEN** the deployment's log says the deploy failed and that the hub's log has the cause, and nothing of the
  database's error

#### Scenario: A provider cannot be reached
- **WHEN** a tunnel's routes cannot be written because the provider cannot be dialled
- **THEN** the `tunnel_failed` event holds no address, and the hub logs the cause

#### Scenario: A named state
- **WHEN** a runbook step names a host that does not exist
- **THEN** the step's output says it was not found

## MODIFIED Requirements

### Requirement: Each channel kind formats and sends its own notification; a failed delivery is recorded, never retried

Each channel kind SHALL have one Sender: webhook SHALL post the whole payload as JSON, with the same line under
`text`, `content` and `message` so a plain receiver like ntfy renders it without a translator; Slack and
Discord SHALL post `{"text": ...}` and `{"content": ...}` respectively to their own incoming-webhook URL;
Telegram SHALL call the bot API's `sendMessage`; email SHALL go out through the hub's own `MACHINATOR_SMTP_URL`
over `net/smtp` with STARTTLS, or implicit TLS for `smtps://`. A delivery that fails SHALL be logged with the
channel's name and recorded as `notification_failed` (warning, subject the channel's name) — never retried in
v1; the next alert is what proves the channel works again. Neither the event, a test's result nor the log SHALL
hold the channel's URL or token, or the receiver's answer beyond its status. A failure that is no refusal is told
as "the delivery failed; the hub's log has the cause".

#### Scenario: A channel's delivery fails
- **WHEN** a notification delivery to an enabled channel fails
- **THEN** the hub logs it with the channel's name and records `notification_failed` (warning, subject the
  channel's name)
- **AND** the delivery is not retried

#### Scenario: A receiver answers an error and echoes the path
- **WHEN** a webhook answers 404 with the request's path in its body
- **THEN** the event and the test result say the channel answered 404, and neither they nor the log hold the path

#### Scenario: A receiver cannot be reached
- **WHEN** the connection to a channel's URL is refused
- **THEN** neither the event, the test result nor the log holds the URL or the token
