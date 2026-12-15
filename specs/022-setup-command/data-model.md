# Data model: `crswd setup`

No new stored data. The command edits keys that already exist.

| Door | Keys set | Keys removed when replacing the other door |
|---|---|---|
| Password | `dashboard_password`, `listen` | `access_enabled`, `access_team_domain`, `access_aud`, `access_allowed_emails` |
| Cloudflare Access | `access_enabled = true`, `access_team_domain`, `access_aud`, `access_allowed_emails` | `dashboard_password` |

`listen` is not removed or reset when replacing password with Access. The plan printed before the write says so,
because an Access door on a non-loopback address is the operator's to judge.

## Validation

- Passphrase: at least `config.MinDashboardPasswordLen` characters, both entries equal, no newline.
- Every other value: one line, trimmed. A value containing a newline is refused before it reaches `config.Set`.
- The whole candidate: `config.Validate`.

## States of a run

1. Refused (no terminal, Kubernetes mode, no configuration file). Nothing changes.
2. Door kept. Configuration not written. Continues to lingering and service.
3. Door written. Backup holds the previous file.
4. Lingering enabled, or left.
5. Service started, restarted, or left. Checked when changed.
