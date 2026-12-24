# The unified download endpoint

`internal/static/`. Extracted verbatim from CLAUDE.md. Paragraph breaks go at the existing topic boundaries. No wording changed.

Unified download endpoint on `static.{domain}/file`. All artifact downloads go through here. The Fmt interface self-registers. It includes the raw and symbols formats plus a bridge for the repackage-based formats.

## Signed temporary download tokens

It also accepts a `token` query param that carries a **signed temporary download token** (`auth.MintDownloadToken`). The static route implements `auth.PublicReadAuthorizer`. A token whose signature matches the exact `(project, v, os, arch, fmt, debug)` tuple therefore authorizes that one artifact under a private project. The rest of the project stays gated. That mirrors a public site under a private project. `token` is a known, canonical query param, so the canonicalization redirect does **not** strip it the way it strips an unknown one.

A token-bearing response is served `Cache-Control: private, no-store`, so a shared CDN never caches private content. `SignedURL` builds the canonical static URL and the token in one call.

## Encoding passthrough and canonicalization

The `raw` format serves the stored zstd blob **as it is**, with `Content-Encoding: zstd` and `Vary: Accept-Encoding`. Conditions gate that. The client's `Accept-Encoding` must list zstd. The upload must be its own payload, which an ELF is not: an ELF is stripped and packed first. The client then does the decompression. Otherwise the format serves the decompressed bytes as before.

`canonicalQuery` also folds an `os` or `arch` platform-name alias to its canonical spelling. Every spelling therefore resolves to one cacheable URL through the canonicalization redirect.

## Transfer coding

The `raw` format negotiates the response coding from `Accept-Encoding` alone (`internal/static/encoding.go`). The order is zstd, then brotli, then gzip, then identity. An encoding the client did not name is never chosen. A `q=0` entry is not an offer.

A `coding` query param pins a URL's coding. The server answers with that coding when the client accepts it and negotiates otherwise. An uncoded fallback for a URL that names a coding carries `Cache-Control: no-store` so no cache keeps it. The CDN keeps one object per URL and cannot recompress it for a client, so a URL that must keep one coding names it. Homebrew formula URLs name `coding=zstd`, which passes the stored zstd stream through for an upload that is its own payload.

**Every coding of one URL decodes to the same bytes.** The CDN in front of the server keeps one object for a URL and serves it to every client, whatever `Vary` says. A coding that decoded to other bytes will let the first client at each edge choose what everyone there receives.

The payload of an ELF is the stripped, packed binary. Each coding wraps that payload, zstd included. The payload of any other upload, an APE included, is the upload itself. Only that one passes the stored zstd stream through `storage.CompressedGetter`, with no work and a known length. A blob the store keeps uncompressed has no stream to pass, so its zstd variant is compressed like a brotli one.

Every `raw` response carries `Vary: Accept-Encoding`. The ETag names the representation that was served: the coding, plus `debug` or the stripped stand-in. Replaying an identity tag on a gzip response will otherwise serve the incorrect bytes.

`debug=1` is the upload byte for byte, at its own URL. It is never transformed or recompressed.

A brotli, gzip. It generated zstd variant streams to the client while it is written to the cache. The first byte does not wait for the whole artifact. That first response has no `Content-Length`. A cached variant has one. The coding header is set only when the coded body starts.

A failure after that aborts the connection, because a chunked body that ends early looks complete.

## The `stripped` format

`fmt=stripped` serves the binary that every package format carries: the bytes of `repackage.OpenArtifactStream`. An ELF of kind binary or library is stripped. It is never packed. Any other upload is the upload itself. The name of the format is `repackage.PayloadFormat`, and `internal/static/fmt_stripped.go` serves it.

The bytes are fixed for the artifact, which the `raw` format cannot promise for an ELF. `raw` answers with the packed binary, or with the stripped one while no pack is ready. A checksum can therefore name a `stripped` download. A Homebrew formula does. See `docs/formats/brew-tap.md`.

The format negotiates its coding from `Accept-Encoding` the way `raw` does, and every coding decodes to the same bytes. An upload that strip leaves alone passes the stored zstd stream through. A stripped ELF is coded on the first request and cached. Its cache entries carry their own transform tag, so they never answer a `raw` request for the same artifact. The ETag names the coding.

## Error answers

A request that names nothing that exists is a 404: no release, no artifact for the platform, no stored blob, no debug symbols. A format reports that case by wrapping `errNotThere`. Every other failure to produce a download, a package that exists and fails to generate among them, is a 500. The handler logs it at error level with the project, the version, the platform, the format and the error. Every error answer carries `Cache-Control: no-store` and none of the artifact's headers, so no cache keeps it for the URL. A repackaged stream that fails before its first byte is a 500 too.

## The cache of packed binaries and compressed responses

Packed binaries and generated variants live on disk under the scratch root (`<scratch root>/buildhost-recompress`) in `internal/recompress`. Each entry's key covers the artifact's storage key, the payload transform version, the coding and the debug flag. One artifact's bytes can never be served for another. Writes are atomic: a temporary file is renamed into place at mode 0600, so a reader never sees a partial body. A live entry is never rewritten. A repeated download reads the same bytes.

Total bytes and by entry count bounds the cache. Eviction drops the entry touched longest ago, which is not the entry created first. An entry expires after `BUILDHOST_RECOMPRESS_CACHE_KEEP`. Only the cache removes a finished entry: the scratch janitor reclaims unfinished ones. A hit bypasses the throttle, because it performs no work.

## Packing is one shared, bounded job

A pack is much slower than a strip. It holds one CPU for all of that time. `Shaper.executablePayload` in `internal/static/shaper.go` therefore never packs inside a request.

- One pack per artifact runs in the background. Every download that arrives during it waits for that pack.
- `BUILDHOST_PACK_CONCURRENCY` bounds the packs that run at once. `0` turns packing off. The stripped binary is then the payload.
- `BUILDHOST_PACK_TIMEOUT` stops a pack that runs too long.
- A download waits `BUILDHOST_PACK_WAIT` at most. That keeps the first byte inside the reverse proxy's read timeout whatever the size of the binary.
- Only the client that starts a pack spends its allowance (below).

A download that cannot have the packed binary in time gets the stripped one. That is a complete program. It is not the payload of the URL. It goes out with `Cache-Control: no-store` and its own ETag, so no cache keeps it in place of the packed binary. The pack goes on. The next download gets its result.

A refusal is the packer's answer for the input. The stripped binary is then the cached payload. A timeout, a killed packer and a scratch failure are not answers. They cache nothing. A later download starts a new pack.

## The throttle

Starting a pack or a compressed variant costs CPU, so one client cannot start an unbounded number of them. `internal/recompress.Limiter` gives each client address an allowance per window. The allowance falls as the host's one-minute load average per CPU rises. It is zero at or above the configured ceiling, where no pack and no compression starts.

The client address is the entry that the trusted proxies appended to `X-Forwarded-For`: `BUILDHOST_TRUSTED_PROXY_HOPS` entries from the right. The default is 2, for Cloudflare and the nginx of `deploy/docker-compose.yml`. An entry further left is text the client sent. A client must not pick its own throttle key. `0` trusts no header.

A request that is not admitted is still a complete, correct download. A denied compression is answered with the payload, uncoded. A denied pack is answered with the stripped binary, uncached. Throttling never turns a download into an error or a truncated body. The reverse proxy still owns general request rate limiting. This bounds work the origin performs for one client.

## Download attribution

Once a concrete artifact's bytes are served, `recordDownload` in `handler.go` appends a `download_events` row. Migration multiple defines it: artifact_id, fmt, the client address (the same one the throttle uses), the User-Agent, and the authenticated `principal`. That principal is the session user or `token:<name>` on a private pull. It is `""` on an anonymous public pull. `recordDownload` then increments the previously-DEAD `download_counts`. `IncrementDownloadCount` had no caller, so every count read 0.

The bookkeeping is best-effort. It runs after the bytes are on the wire, and its failures are logged and never propagated. It is origin-served only. A public immutable artifact fetched straight from a CDN edge never reaches the origin. This is therefore an audit trail over every private pull, every token pull and every cache miss. It is not a billing-grade counter.

Read it back through the admin `GET /api/projects/{name}/downloads` (`internal/admin/downloads.go`, newest first, `?limit=` default 200 and max 1000). `db.ListDownloadEventsByRelease` reads it too.

## Caching contract for the whole path

All artifact downloads go through `static.{domain}/file?project=&v=&os=&arch=&fmt=`. It is a single CDN-cacheable endpoint with sorted query params, strong ETags and immutable cache headers. A format handler (dl, apt, brew, npm) redirects to static after it resolves the version or branch. `v=latest` returns 400, because the caller must resolve it first. A repackage format self-registers through the `Fmt` interface.

## Mirrored content

`static.{domain}/file?mirror=<source>&name=<file>&sha256=<hex>` serves content a mirror holds, such as a GitHub release asset. A source registers through `static.RegisterMirror`. The project check does not run for it, because no project owns the content and the SHA-256 names it exactly. The release mirror redirects here, so its assets get the same CDN caching as every artifact. Depth: `docs/formats/release-mirror.md`.

## Multi-platform artifacts

Artifact lookup resolves through `artifact_platforms`. A platform covered by a single multi-platform artifact (one APE) therefore resolves to that artifact and serves its blob. The ETag comes from the artifact's storage key, so every covered platform shares one ETag. `/dl` also folds a covered platform to the artifact's canonical os and arch, so they share one URL too. Depth: `docs/multi-platform-artifacts.md`.
