# Quickstart: validating `crswd setup`

## Automated

```bash
go build ./... && go vet ./... && go test ./... && golangci-lint run
go test ./cmd/crswd -run TestSetup -v
go test ./internal/config -run TestUnset -v
```

## By hand, on a scratch configuration

The command reads `$CRSW_CONFIG_FILE` first, so a run against a copy touches nothing real as long as every
lingering and service question is answered `n`.

```bash
dir=$(mktemp -d)
printf 'version = 2\nshared_secret = %s\nallowed_roots = %s\n' "$(openssl rand -hex 32)" "$dir" > "$dir/config"
chmod 600 "$dir/config"
CRSW_CONFIG_FILE="$dir/config" go run ./cmd/crswd setup
```

Expect:

1. Choosing the password door with a 15-character passphrase is refused and asked again.
2. After a valid passphrase and `y` at the write prompt, `$dir/config` holds `dashboard_password` and `listen`,
   is mode `0600`, and `$dir/config.bak` holds the previous file.
3. The passphrase is on screen nowhere.
4. A second run reports `dashboard password` and, answered `N`, leaves the file unchanged (`sha256sum` before and after).
5. `CRSW_CONFIG_FILE="$dir/config" go run ./cmd/crswd setup < /dev/null` refuses and exits 1.
