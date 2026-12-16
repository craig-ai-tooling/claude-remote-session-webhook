# Data model: Connector settings

No stored data. One new configuration key, and the shapes the connector returns.

## Configuration

| Key | Variable | Default | Rule |
|---|---|---|---|
| `connector_url` | `CRSW_CONNECTOR_URL` | empty | empty, or `http://` + `127.0.0.1`, `localhost` or `[::1]` + `:port`, nothing after the port |

Not a secret. Editable from the settings page. Section: General.

## Connector state (one GET, or the answer to a POST)

| Field | Type | Check |
|---|---|---|
| `name` | string | non-empty, at most 60 printable characters |
| `kill` | bool | |
| `sign_ins` | integer | zero or more |
| `open_sessions` | integer | zero or more |
| `settings` | list | at most 16 entries |

## Setting

| Field | Type | Check |
|---|---|---|
| `key` | string | `^[a-z][a-z0-9_]{0,39}$`, unique in the list |
| `label` | string | non-empty, at most 60 printable characters |
| `value` | integer | `min <= value <= max` |
| `min`, `max` | integer | `min <= max` |

Any other field in the response, or any text after the document, rejects the response.

## Form fields (save)

| Field | Meaning |
|---|---|
| `crsw_page_token` | the page token, as on every action form |
| `value.<key>` | the number typed, exactly once per key |
| `was.<key>` | the number the page rendered |

A `value.<key>` for a key the fresh read did not list refuses the whole form.

## Outcome codes

`connector-killed`, `connector-resumed`, `connector-saved`, `connector-unchanged`, `connector-unreachable`,
`connector-refused`.

## Audit

| Action | Session field |
|---|---|
| `connector.kill` | `kill_on` or `kill_off` |
| `connector.settings` | sorted `key=value` pairs, comma separated |
