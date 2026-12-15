# Contract: `crswd setup`

```
usage: crswd setup    choose the dashboard's door, then enable and start the service
```

Takes no arguments. Any argument is a usage error.

## Exit status

| Code | Meaning |
|---|---|
| 0 | Finished. The operator may have declined every change. |
| 1 | Refused or failed: no terminal, Kubernetes mode, no configuration file, a write failed, a command failed, the service did not come up. |
| 2 | Usage error. |

## Prompts, in order

1. The door already configured, if any. `Replace it? [y/N]`. Not asked when none is set. Not offered for OpenID Connect.
2. `Which door? [1] dashboard password  [2] Cloudflare Access`
3. Password: the cleartext warning, `Passphrase:` and `Again:` without echo, `Listen address [0.0.0.0:8765]:`.
   The offered address is the file's own when it already names one. When the unit pins `CRSW_LISTEN`, the address
   is not asked for and not written. When the answer would move the daemon to a new tmux server and sessions are
   running on the current one, it says how many and asks `Keep listening on <current> for now? [Y/n]`.
   Access: `Team domain:`, `Audience tag:`, `Allowed emails (comma separated):`.
4. The keys to be set and removed, by name only. `Write this to <path>? [y/N]`
5. `Keep crswd running after you log out (loginctl enable-linger)? [Y/n]`. Skipped when already enabled.
6. `Enable and start crswd now? [Y/n]` when it is not running. `Restart it to apply the change? [Y/n]` when it is
   running and this run changed the configuration. `Restart it, to apply a configuration changed earlier? [y/N]`
   when it is running and this run changed nothing.
7. The address to open.

End of input at any prompt is a refusal: the command stops with status 1 and takes no further step.

## Output rules

- Results go to standard output, refusals and failures to standard error, each prefixed `crswd:` like the other
  subcommands.
- No secret value is ever written to either.
