# Feature Specification: Connector settings

**Feature Branch**: `023-connector-settings`

**Created**: 2026-12-16

**Status**: Draft

**Input**: User description: "A Connector section on the dashboard's settings page that manages a local companion service (in practice crswd-mcp, an MCP connector that starts crswd sessions) over loopback."

## Context

crswd-mcp is a separate service on the same host. It lets an MCP client start crswd sessions through the signed API,
and it keeps its own limits: how many sessions it may have open, how many starts and messages an hour and a day. It has
a kill switch that refuses every start and message at once. Today the operator changes those by editing the
connector's own files and restarting it, or by finding a shell.

The connector now serves a small admin surface on its loopback port (contracts/connector-admin.md), signed with the
shared secret the daemon already holds. This feature gives the settings page a section that reads that surface and
presses its two controls, so the kill switch is one click away from the page where the operator already manages the
daemon.

A request that passes the browser door causes unsandboxed code execution on the host, and the connector starts such
sessions on request. This feature adds no way in. It adds a way to turn a way in off, and to lower the limits on one.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Turn the connector off from the dashboard (Priority: P1)

An operator sees an unexpected session started through the connector. They open Settings, choose Connector, and press
the kill switch on. The page says the connector now refuses starts and messages. Later they press it off.

**Why this priority**: It is the one control worth having when something is wrong, and it is the reason the section
exists.

**Independent Test**: With a fake connector behind the configured address, press each button and confirm the connector
received exactly one signed request, the page reports the state the connector returned, and the audit trail has one
record.

**Acceptance Scenarios**:

1. **Given** `connector_url` is set and the connector answers, **When** the operator opens the section, **Then** it
   shows the connector's name, whether the kill switch is on, the live sign-ins and the open sessions.
2. **Given** the section is open, **When** the operator presses the kill switch on, **Then** the connector receives
   `kill_on`, the page returns to the section with a sentence saying the switch is on, and the trail records
   `connector.kill`.
3. **Given** the switch is on, **When** the operator presses it off, **Then** the same happens with `kill_off`.
4. **Given** the connector is not running, **When** the operator opens the section, **Then** the page renders with one
   sentence saying so and no form, and every other section is unaffected.

---

### User Story 2 - Change the connector's limits (Priority: P2)

An operator wants fewer starts an hour. They open the section, change the number, press Save, and see the connector
accept it.

**Why this priority**: Limits are changed rarely and the kill switch covers the urgent case.

**Independent Test**: Submit one changed value and confirm the connector receives only that key with the right number,
and that an out-of-range value reaches nothing.

**Acceptance Scenarios**:

1. **Given** the connector reports settings, **When** the section renders, **Then** it shows one labelled number field
   per setting, with the connector's own label, minimum, maximum and current value, and never a setting the connector
   did not report.
2. **Given** the operator changes one field, **When** they press Save, **Then** only that key and number go to the
   connector, and the trail records `connector.settings` with the key and the number.
3. **Given** a value outside the minimum and maximum the connector reports now, **When** the form is submitted,
   **Then** the connector's POST is never called and the page says the connector was not changed.
4. **Given** the connector refuses a change, **When** the operator presses Save, **Then** the page says it was not
   changed, without repeating the connector's words.

---

### User Story 3 - Edit where the connector lives (Priority: P3)

An operator sets `connector_url` in the configuration file or on the settings page. Empty means there is no
Connector section at all. A value that is not on this host's loopback stops the daemon starting, with a reason.

**Why this priority**: It is configuration for the first two stories.

**Independent Test**: Load configurations with good and bad values and confirm the loader accepts or refuses each.

**Acceptance Scenarios**:

1. **Given** `connector_url` is empty, **When** the settings page renders, **Then** no Connector menu entry, section
   or form exists.
2. **Given** `http://127.0.0.1:8770`, `http://localhost:8770` or `http://[::1]:8770`, **When** the daemon loads,
   **Then** it accepts it.
3. **Given** another host, `https`, a missing port, a path, a query or credentials, **When** the daemon loads,
   **Then** it refuses to start and names the variable.

### Edge Cases

- The connector accepts the connection and never answers: the page waits 3 seconds, then renders as unreachable.
- The connector answers with more than 64 KiB, malformed JSON, unknown fields, more than 16 settings, a bad key, a long
  label or a value outside its own bounds: the response is rejected and the section renders as unreachable.
- The connector answers a redirect: it is not followed.
- Two requests inside one second: the connector refuses a repeated signature, so the client never repeats a timestamp.
- A label or name containing markup: rendered as text.
- Kubernetes execution mode: the section is not offered and the routes refuse.
- The daemon has no configuration file: the section works, and editing the key is the same as for any other key.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: The configuration MUST have a key `connector_url` (environment `CRSW_CONNECTOR_URL`), empty by default,
  registered everywhere a key is: the file keys, the settings page classification, `config check`, the README table,
  `.env.example`, `config.example`, and the redacted `String()`.
- **FR-002**: A non-empty `connector_url` MUST be `http://` with host exactly `127.0.0.1`, `localhost` or `[::1]`, an
  explicit port, and no path, query, fragment or userinfo. Anything else MUST be a startup failure that does not repeat
  the value.
- **FR-003**: `connector_url` MUST be editable from the settings page like any other plain key.
- **FR-004**: A client package MUST sign every request with the shared secret using the daemon's own scheme, send the
  secret never, and never reuse a timestamp.
- **FR-005**: The client MUST time out after 3 seconds, follow no redirect, use no proxy from the environment, read at
  most 64 KiB, decode strictly into typed structs, and reject a response that has more than 16 settings, a key outside
  `^[a-z][a-z0-9_]{0,39}$`, a label over 60 characters, or a value outside its minimum and maximum.
- **FR-006**: No error from the client MAY carry the secret, a signature, the address or any byte of a response.
- **FR-007**: The settings page MUST render a Connector section only when `connector_url` is set and the daemon is not
  in Kubernetes mode.
- **FR-008**: The section MUST show reachability, the kill switch state with a button for each direction, the live
  sign-ins, the open sessions, and one form with a number field per reported setting and one Save button. When the
  connector is unreachable it MUST show one sentence and no form.
- **FR-009**: The connector MUST be asked only when the section is the one being shown, and a slow or down connector
  MUST NOT delay or fail any other part of the page.
- **FR-010**: Two POST routes, one for the kill switch and one for saving settings, MUST sit behind the same door
  authentication, cross-site checks, page token and body cap as the other settings and update routes.
- **FR-011**: Saving MUST read the connector's state afresh and refuse any submitted value that is not a plain whole
  number inside the minimum and maximum of that read, and any field naming a key the connector did not report, before
  the connector's POST is called. Only values that differ from what the page rendered are sent.
- **FR-012**: Each route MUST redirect to the section with one outcome from the existing closed vocabulary, and the
  outcome MUST say what the connector reported, not what was asked.
- **FR-013**: The signed-in identity MUST be sent as `X-CRSW-Actor` when known.
- **FR-014**: Each action MUST be one audit record, `connector.kill` or `connector.settings`, carrying the keys and
  numbers changed and never a secret or a signature.
- **FR-015**: The section MUST add no button style and no input style, and nothing to the `@media (pointer: coarse)`
  block.

### Key Entities

- **Connector**: the local service at `connector_url`. It owns its kill switch, its limits and its counts.
- **Setting**: one integer the connector lets the dashboard edit: a key, a label, a value, a minimum and a maximum.
- **Connector state**: what one GET returns: name, kill switch, sign-ins, open sessions and settings.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: An operator can turn the kill switch on from any settings page in two clicks.
- **SC-002**: With the connector down or hanging, every non-Connector section renders as fast as before and the
  Connector section renders within 4 seconds.
- **SC-003**: No value outside the connector's reported bounds ever reaches the connector's POST.
- **SC-004**: With `connector_url` empty, no page, route or log line mentions a connector.
- **SC-005**: No secret, signature or connector sentence appears on any page, in any error or in the trail.

## Assumptions

- The connector implements contracts/connector-admin.md. Another team builds it in another repository.
- The connector's own sentence for a refused change is not shown. The dashboard's closed vocabulary says it was
  refused, and the connector's log has the reason.
- The connector runs on the same host as the daemon. A connector on another machine is out of scope and refused.
- The same shared secret signs both directions. The connector holds a copy.
