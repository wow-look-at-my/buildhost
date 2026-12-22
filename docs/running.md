# Running the server

Extracted verbatim from CLAUDE.md, no wording changed.

## First-time setup

```bash
buildhost bootstrap          # Creates initial admin token (only works when no tokens exist)
buildhost bootstrap --name admin-token
```

## Settings

The admin dashboard's **Settings** page lists every `BUILDHOST_*` variable, with where its value comes from. A value saved there lives in the `server_settings` table and takes precedence over the environment. Saving an empty value stores an empty override. Clear removes the stored value, so the environment and then the default apply again. The GitHub App private key takes PEM text or a `.pem` file. A key that does not parse is refused and the previous value stays.

The page shows the stored key's SHA-256 fingerprint, the same one GitHub lists for the App. `config.Settings` is the list. A test fails when the server reads a variable it does not list.

- A saved setting applies at once. No setting on the page needs a restart. `config.Reload` loads the configuration again. It gives it to each `config.OnChange` function: the auth layer, the Go proxy, the GitHub credential, telemetry, the blob store and the retention sweeper. The janitors read `config.Current` before each sweep.
- The page checks a value while the operator types. `POST /api/settings/{name}/validate` on the admin port runs the same check as a save and stores nothing. An error shows under the field and turns Save off. A warning names a state that saves but does not work yet, such as an App id with no private key.
- The check covers the shape of the value (duration, size, percent, domain, URL, module path, PEM key) and the whole configuration after the change. A change after which `Config.Validate` fails is refused.
- A site domain that changes keeps its old routes registered. They answer 404 while the domain is not the configured one.
- The environment-only settings (the listen addresses, the data directory and the database path) are read before the database opens. The page shows them and cannot change them.
- The server needs them before the database opens, or a bad stored value locks the operator out of the dashboard.
- A secret's value never goes back to the browser. It is stored in plain text in the database. A database backup holds it.

## Listing routes

```bash
buildhost routes   # prints all registered HTTP routes, sorted
```

Routes are printed exactly as registered. A main-domain route is path-only (`/api/v1/projects {GET,POST}`, `/healthz {GET}`). A subdomain route carries its service label and the `{domain}` host token. Nothing is synthesized at listing time. The `{domain}` token is the real host wildcard the router matches.

## Backing up the database

The admin dashboard's Storage page has a "Download database backup" button. It calls `GET /api/backup` on the admin port. That endpoint streams a `VACUUM INTO` snapshot of the live database as `buildhost-<UTC timestamp>.db`. The server keeps serving and writing during the snapshot. The snapshot is written beside `BUILDHOST_DB_PATH` and deleted after the download. The blob store under `BUILDHOST_DATA_DIR/blobs` is NOT included.

Back that directory up separately. To restore, stop the server and put the file at `BUILDHOST_DB_PATH`.

## Serving

```bash
BUILDHOST_LISTEN_ADDR=:8080 buildhost serve
```

Each service is accessed via a subdomain derived from the incoming request's `Host` header. API routes stay on the main domain. Matching the first label of the Host header against known service names require no domain configuration.

Optional domain envs exist for the project-site-subdomain scheme. See `docs/sites.md`. `BUILDHOST_SITE_DOMAIN` serves each DNS-label-valid project's site at `https://<project>.<domain>/`. Unset, it adds no routes at all. `BUILDHOST_PRIMARY_DOMAIN` is the apex that carries the GitHub OAuth callback. It is the sign-in target for a private site-domain resource.

Left unset while SITE_DOMAIN is set, a site-domain browser gets the plain JSON 401. Setting it also scopes the web UI and `/api/v1` to that apex. See `docs/security/github-signin.md`. DNS for the site domain needs the apex plus a wildcard `*.<domain>`, both pointed at the same origin with Host passthrough. The proxy needs a wildcard TLS cert.

## GitHub credential

buildhost's own GitHub calls (run status for run files, default branches, collaborator checks, the Go proxy's GitHub source) go through github-state-mirror, which refuses a call with no token. Without one, no run ever learns that it ended, and the Run Files page shows each such run as unknown. The credential comes from secret-server (`https://secrets.pazer.io`). Set `BUILDHOST_SECRET_SERVER_TOKEN` (on the Settings page or in the environment) to an `sst_` machine token entitled to `BUILDHOST_GITHUB_TOKEN`, or to both `BUILDHOST_GITHUB_APP_ID`. And `BUILDHOST_GITHUB_APP_PRIVATE_KEY`. buildhost fetches them at startup and every few minutes. A rotated secret takes effect without a start.

A failed fetch keeps the credential in use and retries every minute.

The same names set in the environment take precedence, and the machine token is then not used. The admin dashboard's **GitHub** page shows which credential is in use and what the last fetch did. `/healthz` reports it as `github_credential`.

## Go module proxy

`goproxy.{domain}` serves the protocol of the Go module download. It needs no configuration to run: private module prefixes default to `github.com/<org>` for each `BUILDHOST_OIDC_ORGS` entry, and it uses buildhost's existing GitHub credential (`BUILDHOST_GITHUB_APP_ID` + `BUILDHOST_GITHUB_APP_PRIVATE_KEY`, else `BUILDHOST_GITHUB_TOKEN`).

**Set `BUILDHOST_GOPROXY_READINESS_MODULE` to a private module.** Without it the readiness check can confirm only that a credential EXISTS. A credential that authenticates but carries no authorization for the org then looks same to a working one. That is exactly how a proxy that served zero private modules went unnoticed. With it set, the check resolves that module every few minutes. It reports unready when it cannot.

`BUILDHOST_GOPROXY_PRIVATE_PREFIXES` overrides which prefixes count as private.

No third-party module mirror is configured, and buildhost never picks one: a mirror sees the path of every dependency routed through it. Modules this proxy does not serve are answered 404, the module protocol's "try the next entry", so clients use `GOPROXY=https://goproxy.{domain},direct` and fetch everything else from its origin. `BUILDHOST_GOPROXY_UPSTREAM` opts in to a mirror if you want one. Depth: `docs/formats/goproxy.md`.

To disable application-level zstd compression (e.g., on ZFS or Btrfs with filesystem-level compression):

```bash
BUILDHOST_STORAGE_COMPRESS=false buildhost serve
```

## Scratch root and download-time compression

Request-path scratch (binary stripping, packing, repackaging, site archives) and the cache of packed binaries and compressed responses live in the `buildhost` directory under `TMPDIR` by default. The server makes that directory for itself, mode 0700, so no other program's file is ever inside the root the janitor sweeps. A container's durable volume therefore holds only durable data. `BUILDHOST_TEMP_DIR` names another root, and the server then uses that directory as it is.

- `BUILDHOST_TEMP_DIR` -- scratch root. Default: `<TMPDIR>/buildhost`. Read from the environment only, at startup. A root that cannot be created stops the server.
- `BUILDHOST_TEMP_STALE_AGE` -- how old an orphaned scratch file or an unfinished cache entry must be before the janitor reclaims it. Default `1h`.
- `BUILDHOST_RECOMPRESS_CACHE_SIZE` -- size bound of the cache. Default `512M`. The cache never takes more than half of the filesystem that holds the scratch root, whatever this says, and the server logs a warning. This applies when that half is the bound in force. A tmpfs at `/tmp` is that filesystem, and its bytes count against the container's memory limit.
- `BUILDHOST_RECOMPRESS_CACHE_ENTRIES` -- entry-count bound. Default `512`.
- `BUILDHOST_RECOMPRESS_CACHE_KEEP` -- lifetime of a cached packed binary or variant. Default `168h`. An entry that expires costs a new pack.
- `BUILDHOST_RECOMPRESS_PER_IP` -- packs and recompressions one client address may start per window. Default `20`. `0` switches both off.
- `BUILDHOST_RECOMPRESS_WINDOW` -- length of that window. Default `1m`.
- `BUILDHOST_RECOMPRESS_LOAD_CEILING` -- one-minute load average per CPU at which the allowance reaches zero. Default `1`. Zero means system load is not consulted.
- `BUILDHOST_PACK_WAIT` -- how long a download waits for the packer. Default `30s`. After that the stripped binary is served with `Cache-Control: no-store`. The pack goes on. Keep it below the read timeout of the reverse proxy.
- `BUILDHOST_PACK_TIMEOUT` -- how long one pack may run before the server stops it. Default `10m`.
- `BUILDHOST_PACK_CONCURRENCY` -- packs that run at the same time. Default `2`. `0` turns packing off.
- `BUILDHOST_TRUSTED_PROXY_HOPS` -- proxies in front of the server that append to `X-Forwarded-For`. Default `2`, for Cloudflare and the nginx of `deploy/docker-compose.yml`. The client address is that many entries from the right. `0` trusts no header. A value that is too high lets a client choose its own throttle key.

A value that does not parse stops the server at startup instead of reverting to a default. Every setting above but `BUILDHOST_TEMP_DIR` and `BUILDHOST_UPX` can be saved on the dashboard's Settings page, and a save applies with no restart.

Packing the raw download of an ELF runs UPX as a separate program. The image ships it at `/usr/local/lib/buildhost/upx`. `BUILDHOST_UPX` names another packer, and `upx` on `PATH` is the last resort. With none of them the download is served stripped, and the server warns once at startup.

The load figure behind the ceiling is the host's one-minute load average per CPU. It is read from procfs, or from the host's own `sysctl` program where procfs is absent (a Cosmopolitan build runs on macOS too, and reports `cosmo` as its OS there).

Starting `buildhost serve` sweeps the active root and the `{BUILDHOST_DATA_DIR}/tmp` an earlier version wrote. A backlog of stripped binaries left there is reclaimed without operator action. Upload session spools in that directory are preserved.

A container with a read-only root filesystem needs `BUILDHOST_TEMP_DIR` pointed at a writable mount.

The admin dashboard starts automatically on a separate port (default `:9090`). Set `BUILDHOST_ADMIN_LISTEN_ADDR` to change the address, or set it to empty to disable.

```bash
BUILDHOST_ADMIN_LISTEN_ADDR=:9090 buildhost serve   # listen on all interfaces (default)
BUILDHOST_ADMIN_LISTEN_ADDR= buildhost serve         # disable admin dashboard
BUILDHOST_ADMIN_LISTEN_ADDR=unix:/run/buildhost/admin.sock buildhost serve   # a socket only its owner opens
```

The admin API takes no token, so whoever reaches its address is an admin. A TCP address is for a network nobody else is on, behind a reverse proxy that authenticates. On a machine other users or jobs share, use the `unix:` form: the socket has mode 0600, and `curl --unix-socket` reaches it. Never publish the admin port of a container on its host. `docker-compose.ci.yml` does not, and a CI suite that needs the admin API speaks to it inside the container or through such a socket.

## Telemetry (OpenTelemetry)

Set `BUILDHOST_OTEL_ENDPOINT` to enable distributed tracing and log export via OTLP/HTTP:

```bash
BUILDHOST_OTEL_ENDPOINT=https://otel.example.com buildhost serve
```

When set, the server exports:

- **Traces** to `{endpoint}/v1/traces`. Every HTTP request gets a root span. Child spans cover DB queries, storage operations, auth (OIDC verification), repackaging (`repackage.generate`), and download resolution (`dl.serve_artifact`).
- **Logs** to `{endpoint}/v1/logs` -- all slog output is bridged to OTEL with trace/span correlation.

When `BUILDHOST_OTEL_ENDPOINT` is unset (default), tracing is fully disabled with zero overhead (noop tracer).

## OIDC for GitHub Actions

Configure an OIDC policy so GHA workflows can authenticate without static tokens:

```bash
# Create a policy that grants read,write to project ID 1 for any workflow in myorg/myrepo
curl -X POST https://buildhost.example.com/api/v1/oidc/policies \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"issuer":"https://token.actions.githubusercontent.com","subject_pattern":"repo:myorg/myrepo:*","project_id":1,"scopes":"read,write"}'
```

In the GHA workflow, request an OIDC token and use it as a Bearer token:

```yaml
permissions:
  id-token: write
steps:
  - uses: actions/github-script@v7
    id: token
    with:
      script: return await core.getIDToken('https://buildhost.example.com')
  - run: |
      curl -H "Authorization: Bearer ${{ steps.token.outputs.result }}" \
        https://buildhost.example.com/api/v1/projects
```
