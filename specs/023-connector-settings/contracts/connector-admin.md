# Contract: connector admin surface

This is the wire contract between the dashboard (the client) and a local connector such as crswd-mcp (the server). The
connector serves it on its loopback HTTP port. It is fixed: the connector's repository implements it, and this
repository only calls it.

## Auth, every request

- Headers `X-CRSW-Timestamp: <unix seconds>` and `X-CRSW-Signature: sha256=<hex>`.
- MAC = HMAC-SHA256(shared secret, `METHOD\nPATH\nTIMESTAMP.` + raw body bytes). This is the scheme `internal/auth`
  verifies for the daemon's own API. `PATH` is exactly `/local/admin`.
- The timestamp must be within 300 seconds of the server clock. A signature already seen in the last 600 seconds is
  refused as a replay. MACs are compared in constant time.
- The server answers 404, with the same body as for any unknown path, when the TCP peer is not loopback or when the
  request carries `CF-Connecting-IP`, `Cf-Ray` or `X-Forwarded-For`.
- A bad or missing signature is 401 `{"error":"unauthorized"}`.

## `GET /local/admin` returns 200

```json
{
  "name": "crswd-mcp",
  "kill": false,
  "sign_ins": 1,
  "open_sessions": 3,
  "settings": [
    {"key": "max_sessions",      "label": "Open sessions at once", "value": 16,   "min": 1, "max": 200},
    {"key": "starts_per_hour",   "label": "Starts an hour",        "value": 60,   "min": 1, "max": 10000},
    {"key": "starts_per_day",    "label": "Starts a day",          "value": 300,  "min": 1, "max": 100000},
    {"key": "messages_per_hour", "label": "Messages an hour",      "value": 600,  "min": 1, "max": 100000},
    {"key": "messages_per_day",  "label": "Messages a day",        "value": 3000, "min": 1, "max": 1000000},
    {"key": "stops_per_hour",    "label": "Stops an hour",         "value": 120,  "min": 1, "max": 10000}
  ]
}
```

- `kill`: the kill switch is on, and starts and messages are refused.
- `sign_ins`: live OAuth grants. `open_sessions`: sessions the connector started that are still open.
- `settings`: integer knobs the dashboard may edit. The client renders whatever list it gets, at most 16 entries, key
  `^[a-z][a-z0-9_]{0,39}$`, label at most 60 characters, and never hardcodes these keys.

## `POST /local/admin` (`Content-Type: application/json`) returns 200 with the same body as GET

- `{"action": "kill_on"}` and `{"action": "kill_off"}`.
- `{"action": "set", "values": {"starts_per_hour": 60, "max_sessions": 16}}`. Every key must be one the GET lists and
  every value an integer inside its `min` to `max`. A per-day value below the matching per-hour value is refused.
  All or nothing.
- Anything else, or a bad value, is 400 `{"error": "<one plain sentence, no secrets>"}` and nothing changes.

Optional request header `X-CRSW-Actor: <who pressed it in the dashboard>`, at most 120 characters, written to the
connector's audit log only.

## What the client does with the answer

| Answer | Client |
|---|---|
| 200, valid body | renders it |
| 200, body over 64 KiB, not JSON, unknown field, text after the document, more than 16 settings, bad key, duplicate key, label over 60 characters, `value` outside `min`..`max`, `min` above `max`, negative count | `ErrBadResponse`, section shows unreachable or the action is refused |
| any other status, including a redirect | `ErrRejected`, the connector's sentence is not shown |
| no answer within 3 seconds, refused connection | `ErrUnreachable` |

The client sends no proxy, follows no redirect, and never repeats a timestamp.
