# Loopback HTTP

Read and advance an installed history from a local client, then check the saved result independently of the HTTP status.

## Start the local service and discover the API

Use the binary and history library from [First run](../start/first-run.md). Keep the service in a separate terminal so the requests below can run while it is listening.

```powershell
& $bin --json serve --root "$history" --port 0
```

The startup row has `type: "listening"`, `address` (the base URL ending in `/v1/`), `origin`, and `url` (the full catalog URL). Use the actual address in that row, not a guessed port. If startup returns a `port` error, choose a free port or use `--port 0`. The listener binds only to `127.0.0.1`. Use that exact host and port, even when `localhost` resolves to the same address. Stop the server with Ctrl+C when finished.

Set `$api` in the client terminal to the startup row's entire `address`, including the trailing slash. These PowerShell examples use `curl.exe` and ordinary public reads:

```powershell
curl.exe --silent --show-error "${api}commands"
curl.exe --silent --show-error "${api}list?world=catchment"
curl.exe --silent --show-error "${api}show?world=catchment&history=main&at=3"
```

Expect `commands`, `catalog`, then a verified `view` row if the first-run history reaches step 3. For reads use query parameters and one value per key. URL-encode values when needed. The read routes are `GET /v1/list`, `GET /v1/show` and `GET /v1/compare`; HTTP accepts canonical names, not CLI aliases. Use `GET /v1/commands` for the shared field names and types. Unlike CLI help, it does not list local-only workflows such as `fork-rules`, `verify-rules`, or the `open --bundle` receipt selectors. Ordinary non-browser reads need no `Origin`; if the startup catalog receipt provides `headers` for selected volumes, use those for the indicated catalog request. The headless service does not serve an interface at `/`. Starting the listener or reading its command table does not test native journal ownership. Use Windows or non-Android Linux on a compatible local filesystem for the history operations below.

## Write with a fresh token

Set the origin by removing the final `/v1/` from the same address. This same origin works with the default configuration and keeps the example independent of an alternate browser origin.

```powershell
$localOrigin = $api.Substring(0, $api.Length - '/v1/'.Length)
$tokenLine = curl.exe --silent --show-error --fail "${api}token" -H "Origin: $localOrigin" -H 'X-Origin-Client: 1'
if ($LASTEXITCODE -ne 0) { throw 'Token request failed.' }
$tokenRow = $tokenLine | ConvertFrom-Json
if (-not $tokenRow.ok -or $tokenRow.type -ne 'token' -or -not $tokenRow.token) { throw 'No token received.' }

$body = @{ world = 'catchment'; history = 'api-example'; to = 7 } | ConvertTo-Json -Compress
$body | curl.exe --silent --show-error --no-buffer "${api}run" -H "Origin: $localOrigin" -H 'Content-Type: application/json' -H "X-Origin-Token: $($tokenRow.token)" --data-binary '@-'
```

Choose a new history name for the write. The JSON object goes in the POST body with `Content-Type: application/json`, not in the query. The size limit is 64 KiB. Send no duplicate keys in the request or its direct object arguments, unknown fields, or `null` arguments. A token expires after one minute and is consumed before body validation, so request a new one even after correcting an invalid body. Do not record tokens as evidence.

For a fresh `api-example`, expect seven `step` rows followed by `end` with `step: 7` and `reason: "reached"`. Verify the persisted head:

```powershell
curl.exe --silent --show-error "${api}show?world=catchment&history=api-example"
```

`POST /v1/stop` and `POST /v1/fork` use the same request pattern with new tokens and their own arguments. The shared `POST /v1/connect` is reserved and does not connect or bill. The API does not accept `--root` in a request; the server uses the library it was started with. See [World CLI](cli.md) for the shared operation semantics. HTTP uses `seen_parent`, `source_digest`, `replace_input`, and `borrow_actions` as body keys, not the CLI spellings.

## Read the whole NDJSON response

Each line is a JSON object. Do not parse it as a JSON array. A rejection before any row can set an HTTP status; after output starts, the stream can still contain an `error` row under HTTP 200. A network failure, an `error` after a `step`, or a missing terminal row means check the committed history before another write. Do not replay a mutation just because the connection closed.

| Result | Response |
| --- | --- |
| `403` with `denied` | Check the exact host, `Origin`, and token; this is not a refusal by the world. For a known token failure on the ordinary shared commands, obtain a fresh token. |
| `400` before streaming | Inspect the `error` row. Check the query encoding or body types, then the world and step range. The generic command handler also uses 400 for application errors before the first row. |
| `404` or `405` | Check the route name, method and service mode. Do not use a CLI alias as a path. |
| `429` on token acquisition | Wait for unused tokens to expire rather than requesting them in a loop. |

`--origin` optionally permits an alternate local page origin (http or https, `localhost` or `127.0.0.1`, no path); it does not change the bind address. It does not grant access to the selected local books. A shared-work session or a carried-bundle view has its own scope: do not treat its catalog or startup URL as a general-purpose write API. The [native bundle receipt check](cli.md#issue-or-match-a-native-bundle-receipt) returns a digest and exits without listening; there is no HTTP form of that check or of local rule-pair replay. Follow its emitted URL and headers and keep ordinary world writes on the `serve` instance you started for that library.
