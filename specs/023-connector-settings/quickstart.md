# Quickstart: validating Connector settings

## Automated

```bash
go build ./... && go vet ./... && go vet -tags dev ./... && go vet -tags quickstart ./... && go test ./... && golangci-lint run
go test ./internal/connector ./internal/config -run 'Connector|Request|Answers' -v
go test ./internal/httpapi -run Connector -v
```

## By hand, against a stand-in connector

Do not use the live daemon's port or configuration. Run a scratch daemon on another port with its own configuration
file, and point `connector_url` at the stand-in.

1. Start any HTTP server on `127.0.0.1:8770` that answers `GET /local/admin` with the contract's example body and
   checks `X-CRSW-Signature`. The connector's own test suite has one.
2. Add `connector_url = http://127.0.0.1:8770` to the scratch configuration and open Settings.
3. Expect a Connector entry in the menu. Open it. Expect the name, the kill switch state, the two counts and one
   number field per setting.
4. Press the kill switch on. Expect the stand-in to log one `POST` with `{"action":"kill_on"}` and the page to say the
   switch is on.
5. Change one number, Save. Expect one `POST` carrying only that key.
6. Type a value above the shown maximum with the browser's own check removed. Expect no `POST` and a refusal sentence.
7. Stop the stand-in and reload. Expect one sentence and no form, and every other section unchanged.
8. Set `connector_url` empty. Expect no Connector entry anywhere.
