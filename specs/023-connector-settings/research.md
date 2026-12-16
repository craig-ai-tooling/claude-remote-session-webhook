# Research: Connector settings

## R1. Where the signing code lives

- **Decision**: export `auth.Sign(secret, method, path, timestamp, body)` and have `Authenticator.sign` call it.
- **Rationale**: the connector verifies the scheme the daemon verifies. One function for both sides cannot drift.
- **Alternatives considered**: a copy in `internal/connector` (a second copy of a signature scheme is free to be the
  weaker one); a method on `Authenticator` (a client would need a verifier it does not use).

## R2. Never repeat a timestamp

- **Decision**: the client keeps the last timestamp it used and moves it forward by one second when the clock has not.
- **Rationale**: the connector refuses a signature it has already seen for 600 seconds, and two bodiless GETs in the
  same second have the same MAC. `internal/auth/hmac.go` records the same defect in its own history. A page reloaded
  twice in a second would otherwise show the connector as down.
- **Alternatives considered**: a nonce header (not in the contract); a fresh client per request (does not help, the
  clock is the clock); retrying on 401 (hides a real credential mismatch).

## R3. Holding the target to loopback

- **Decision**: `config.ParseConnectorURL` is the one rule. The loader calls it and the client calls it. The host is
  compared as written against three literals, the port must print back as typed and be 1 to 65535, and the returned
  value is rebuilt from the parts that were checked.
- **Rationale**: the secret signs every request, so the target must never be anything but this host. Folding case or
  resolving names would widen what is accepted for no gain.
- **Alternatives considered**: resolve `localhost` and check the address (a lookup is a way to be moved); accept
  `127.0.0.0/8` (not asked for, and `127.0.0.2` is not obviously this service).

## R4. When the connector is asked

- **Decision**: only when `?section=Connector` is the section shown. Other sections cost nothing. The save route reads
  state again before it writes.
- **Rationale**: the page's first job is the daemon's own configuration. A 3 second wait on every settings view for a
  companion service would be the Updates section's mistake the page already corrected with its Check button.
- **Alternatives considered**: a cached state (a stale kill switch is the wrong thing to show); a Check button like
  Updates (a click to learn whether the kill switch is on is a click too many).

## R5. Which values are sent

- **Decision**: every submitted field is validated against the fresh read, then only fields that differ from the
  rendered value are sent, using the `was.` convention the settings edit uses.
- **Rationale**: one Save should not rewrite values the operator did not touch, and a value another operator changed in
  the meantime should not be reverted by an untouched field. Validating all of them keeps a malformed form from
  slipping through behind a valid change.
- **Alternatives considered**: send everything (reverts other changes); validate only the changed ones (lets a hostile
  form carry a bad unchanged value to the next save).

## R6. Strict decoding

- **Decision**: `DisallowUnknownFields`, one document and nothing after it, and a check of every field after decode.
- **Rationale**: the contract is fixed. A connector that adds a field is a connector this client has not been told
  about, and the page is better off saying it is unreachable than guessing.
- **Alternatives considered**: ignore unknown fields (the usual courtesy, and the wrong one when the answer is
  rendered into a page that can change a safety switch).

## R7. Where the redirect goes

- **Decision**: a new `redirectSettings` that sends the operator to `/settings?section=Connector&outcome=<code>`. The
  settings page already renders an outcome banner from that parameter.
- **Rationale**: the existing `redirectOutcome` returns to the fleet, which would leave the operator away from the
  switch they just pressed. The vocabulary stays closed, so the connector chooses no word on the page.

## R8. Kubernetes mode

- **Decision**: no section, no client, and the routes refuse. The Updates section still renders there and only its
  route refuses.
- **Rationale**: a form certain to be refused is not offered. A host-local companion has nothing to talk to in a pod.
