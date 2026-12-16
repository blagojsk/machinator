# Web terminal

## Purpose

A shell on a host, or inside one of its containers, opened from the dashboard — for people only, with no API route
and no MCP tool, so an AI operator cannot reach it and cannot be reached through it.

## Requirements

### Requirement: A web terminal is for people only

`Service` SHALL refuse a token whatever its scopes — there is no scope that would grant a shell — so there SHALL be
no `/api/*` route and no MCP tool for opening one, and the two routes that open one SHALL sit behind the same
`requireOperator` gate every other dashboard write does, with `Service` checking the role a second time. The event
log SHALL name whoever opened one.

#### Scenario: A token attempts to open a shell
- **WHEN** an API token or an MCP tool call attempts to open a shell on a host or a container
- **THEN** it is refused, since no scope grants one

### Requirement: A terminal is opened from a host's page with a POST

A **Terminal** button under a host's own details, and one beside every container on it, SHALL both be `POST`s
rather than links, because opening a session is an act on the host and a link somebody reloaded would open a
second one. The route SHALL render the page directly for the same reason. A container's button SHALL be drawn
for, and its route SHALL open a session for, only a person who may operate in the container's project; a container
with no project, and the host's own shell, need access to every project, which is an owner or an admin alone: an
operator holding a grant on each project still does not reach every project.

#### Scenario: Reloading the page that opened a terminal
- **WHEN** the Terminal button is a POST rather than a link
- **THEN** reloading the resulting page does not open a second session

### Requirement: The terminal page is line-oriented, with no terminal emulator

The page SHALL be line-oriented, which is what lets it be `html/template` and HTMX with no build step and no
terminal emulator: a scrolling pane fed by the same `event: stream` frames a tail reads, on the one `/ui/stream`
connection the layout already opens (`?stream=<id>`, which subscribes and watches in one request), and a one-line
form posting to `POST /ui/terminals/{id}/input`.

#### Scenario: Sending a line
- **WHEN** an operator submits the one-line form
- **THEN** it posts to `POST /ui/terminals/{id}/input`

### Requirement: Escape sequences and control bytes are stripped on the hub

The escape sequences a pty writes SHALL be stripped on the hub, in one filter that carries its state between
chunks, because a chunk boundary lands inside a sequence often enough to matter and every watcher would otherwise
need the same state machine. A carriage return SHALL go with them, and so SHALL every other control byte but a line
feed and a tab: the pane cannot act on one. A string sequence with no terminator — `printf '\033]0;title'`, or a
shell asked to print something that is not text — SHALL end at the next control character, so at most the line it
started on is lost rather than every line after it. The pty SHALL be told `TERM=dumb` so most escape sequences are
never sent in the first place.

#### Scenario: A chunk boundary lands inside an escape sequence
- **WHEN** an output chunk boundary lands inside an escape sequence
- **THEN** the filter's carried state still strips the sequence correctly across the chunk boundary

#### Scenario: An unterminated string sequence
- **WHEN** a shell writes a string sequence with no terminator
- **THEN** stripping ends at the next control character, losing at most the line it started on

### Requirement: What the first watcher sees is held for it

A terminal's stream SHALL keep what the host writes — up to 8 KiB — until somebody attaches, then publish it: the
shell prints its prompt within a moment of the command reaching the host, which is before the browser has finished
opening the connection it watches on, and a terminal that dropped the prompt would open blank. A followed log SHALL
hold nothing, as it always did.

#### Scenario: A browser attaches after the shell has already printed its prompt
- **WHEN** a browser attaches to a terminal's stream after the shell has already printed its prompt
- **THEN** the held output, up to 8 KiB, is published to it rather than lost

### Requirement: A terminal's output stream is a person's, and only theirs

The output stream SHALL be the same primitive a followed log arrives on, which any token in the organization may
watch given its id, so a terminal's SHALL refuse one: `GET /api/streams/{id}` SHALL answer a token the same 404 a
stream that does not exist would. On the dashboard the feed is the whole organization's, so `/ui/stream` SHALL send
a connection only the stream it asked for — every other page, including one belonging to a viewer who may not open
a terminal at all, SHALL be sent no stream frames rather than being trusted to ignore them. The stream, its input and
its close, by id, SHALL answer a person who may not read the terminal's container the same
404 a stream that does not exist would. What somebody typed
into a shell is not something a credential, or a colleague's idle tab, reads over their shoulder.

#### Scenario: A token requests a terminal's stream by id
- **WHEN** an API token calls `GET /api/streams/{id}` for a stream that belongs to a terminal
- **THEN** it answers the same 404 a nonexistent stream would

#### Scenario: A viewer's dashboard connection
- **WHEN** a viewer who may not open a terminal has an `/ui/stream` connection open
- **THEN** it is sent no frames from any terminal's stream

### Requirement: Closing the page ends the session

The connection carrying the output SHALL be the stream's only watcher, so letting go of it SHALL end the stream,
and the stream ending SHALL end the terminal and the shell on the host with it. A **Close** button SHALL do the
same deliberately, and a **Ctrl-C** button SHALL send the one byte that stops whatever is running, since without
it a wedged command would leave closing the session as the only way out. A line typed into the form SHALL be sent
with the newline that makes it a line; nothing else about what is typed is interpreted.

#### Scenario: Closing the browser tab
- **WHEN** the browser tab watching a terminal's stream is closed
- **THEN** the stream ends
- **AND** the terminal and the shell on the host end with it

#### Scenario: A wedged command
- **WHEN** a command running in the terminal is wedged
- **THEN** the Ctrl-C button sends the one byte that stops it, without closing the session

### Requirement: The session limits are fixed constants, not configuration

The limits SHALL be the hub's, on the clock it was given, and SHALL be constants rather than configuration: 15
minutes with no keystroke, 2 hours however busy it is, and a host that stops reporting. Output SHALL NOT keep a
session alive — a shell running `top` would otherwise hold one open all week. The stream carrying the output SHALL
be allowed a minute longer than the session, so a session that runs out of time is ended by its own limits and
records one of their words rather than the stream's, and `MACHINATOR_HUB_STREAM_MAX` SHALL NOT apply to it at all:
how long a shell may stay open is not the same question as how long a log may be followed.

#### Scenario: A shell running a long-lived command
- **WHEN** a shell in a terminal is running a command such as `top` that keeps producing output
- **THEN** the session still ends after 15 minutes with no keystroke, since output does not keep it alive

#### Scenario: A session reaches the 2-hour limit
- **WHEN** a terminal session has been open for 2 hours
- **THEN** it ends, however busy it has been

### Requirement: Both terminal events name the person

Both events SHALL name the person: `terminal_opened` (info, subject the container or empty for the host itself) and
`terminal_closed`, whose message SHALL say what ended it — `closed`, `idle`, `max`, `host offline`, the words that
ended the stream carrying the output when the host's own side went first, or what the host said when it refused to
open one at all. The actor on both SHALL be whoever opened it, whoever ended it: the message SHALL name somebody
else's Close where there was one. They are the record of the act, as `cleanup_ran` is for a cleanup somebody asked
for, and neither SHALL be in the alerting vocabulary — see the hub spec: a session is an act that ended, not a state
that resolves itself. Nothing else about a session SHALL be stored, since a shell is meaningful only while somebody
is typing into it and that person does not survive a hub restart either.

#### Scenario: One person closes another's session
- **WHEN** one person closes a terminal session that a different person opened
- **THEN** `terminal_closed`'s message names that other person's Close

#### Scenario: A host goes offline mid-session
- **WHEN** the host underneath an open terminal stops reporting
- **THEN** `terminal_closed` is written with the message `host offline`

#### Scenario: The output stream ends from the host's own side first
- **WHEN** the stream carrying a terminal's output ends for a reason other than its last watcher letting go — the
  host's connection going away, the host finishing what it was streaming, or the stream reaching its own maximum
- **THEN** `terminal_closed`'s message carries that stream's own words for why it ended, rather than one of the
  other fixed reasons

### Requirement: A refusal ends the session at once

A streaming command's result arrives long after whoever asked was answered with a stream id, so nothing waits for
it — but a host that would not open the shell, because it already holds as many streams as it allows, is the one
result somebody is watching for. `CompleteCommand` SHALL end the terminal whose command came back refused and
SHALL quote what the host said, rather than leaving a page saying "open" until the idle limit. Only a keystroke the
host actually took SHALL move the idle limit: a refused one SHALL NOT, or a page hammering a full queue would hold
a shell open to the maximum.

#### Scenario: The host refuses to open the shell
- **WHEN** a host refuses to open the shell because it already holds as many streams as it allows
- **THEN** the terminal ends at once, quoting what the host said, rather than waiting out the idle limit

### Requirement: An SSH host has no terminal

An SSH host SHALL have no terminal: there is no agent there to open the two requests one is made of, so the hub
SHALL refuse it where the page would have been rather than opening a session nothing will answer.

#### Scenario: Opening a terminal on an SSH host
- **WHEN** a Terminal button is submitted for a host in SSH mode
- **THEN** the hub refuses it rather than opening a session
