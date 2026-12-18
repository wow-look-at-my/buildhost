# buildhost

> buildhost is a self-hosted universal package registry. Upload a build
> artifact once, then download it in any packaging format: raw binary,
> tar.gz / tar.xz / tar.zst, zip, an APT (.deb) repository, a Homebrew
> formula, an npm package, or an OCI/Docker image.

buildhost stores a single original binary per project, version, OS, and architecture, and repackages it on demand at download time. Every format is generated from that source artifact, so they always stay in sync. All downloads resolve to one content-addressed, CDN-cacheable endpoint with strong ETags and immutable caching.

This document lives at `__BASE_URL__/llms.txt` and is written for LLMs and automated agents. Every example below uses this server's configured base URL, `__BASE_URL__`.

## Core concepts

- **Project**: a named container for releases (for example, `myapp`). Project names match `[a-z0-9][a-z0-9._-]{0,127}` and may contain `/` for grouping.
- **Release**: one version of a project. Versions auto-increment by default or use semver if the project opts in.
- **Artifact**: an uploaded binary for a specific OS and architecture, such as `linux/amd64`. A release can hold many artifacts.
- **Branch**: the git branch is a first-class field on every release. You can therefore always fetch the latest build of a branch.
- **Visibility**: projects are public or private. Private projects require an auth token on every endpoint, including the package-manager formats. A project follows the GitHub repo that publishes it, unless an operator forces a folder, the project or one build public or private. A build forced private needs a token to download even when its project is public.

## Authentication

buildhost uses bearer tokens. Give one in whichever way your client allows:

- HTTP header: `Authorization: Bearer <token>`
- HTTP Basic auth: send the token as the password (the username is ignored)
- Query parameter: `?token=<token>`, for a client that cannot set a header, such as some APT flows. git cannot use it, and `brew tap` therefore cannot either. See the Homebrew section for the private-tap mechanism.

A token is global or scoped to a single project. It carries a `read` scope, a `write` scope, or both. The default scope is `read`, which is least privilege. GitHub Actions and another OIDC provider can authenticate with a short-lived JWT instead of a static token. See the README for OIDC setup.

## Publishing with the CLI

The CLI is the same binary that runs the server, published here on every build and downloadable without a token:

```
curl -fLo buildhost "__DL_URL__/buildhost?os=linux&arch=amd64"
chmod +x buildhost
```

`arch` is `amd64` or `arm64`.

```
# Create a project once
buildhost project create --server __BASE_URL__ --token $TOKEN --name myapp

# Publish a binary for one OS/arch (auto-creates the next version)
buildhost publish \
  --server __BASE_URL__ --token $TOKEN \
  --project myapp --os linux --arch amd64 \
  --artifact ./myapp-linux-amd64

# Publish ONE binary for several platforms in one request (e.g. a
# Cosmopolitan/APE binary that runs everywhere): --os takes a comma list
# or the alias cosmo/any (= linux,darwin,windows); --arch takes a comma
# list or any (= amd64,arm64)
buildhost publish \
  --server __BASE_URL__ --token $TOKEN \
  --project myapp --os cosmo --arch amd64 \
  --artifact ./myapp.com
```

## Publishing with the REST API

Create a release, upload one or more artifacts, then publish the release:

```
POST __BASE_URL__/api/v1/projects/{project}/releases
PUT  __BASE_URL__/api/v1/projects/{project}/releases/{version}/artifacts/{os}/{arch}
POST __BASE_URL__/api/v1/projects/{project}/releases/{version}/publish
```

The upload's `{os}` segment accepts one OS, a comma-separated list such as `linux,darwin,windows`, or `cosmo` for linux, darwin and windows together. The `{arch}` segment accepts a list, or `any` or `all` for amd64 and arm64.

The body is stored once. One ordinary artifact row is created per os/arch combination. The set is all-or-nothing. A conflicting combination returns 409. Downloads are therefore unchanged. Always request a concrete os/arch.

A single os/arch returns one artifact JSON object. A multi-platform upload returns a JSON array of them.

That per-combination fan-out applies to a file that is NOT an APE. There the combinations are separate builds that happen to share bytes.

The uploaded body can instead carry APE magic while the segments expand to more than one combination. The upload then publishes ONE artifact that covers them all, exactly as the `/artifacts/ape` endpoint below does. It answers with that single artifact JSON object rather than an array. A file that runs on N platforms gets one download link, not N.

One binary can run on SEVERAL platforms. An Actually Portable Executable is such a binary. It boots natively on Linux, macOS and Windows from one file. The registry publishes it as ONE artifact with ONE download link, and not as N rows.

```
PUT __BASE_URL__/api/v1/projects/{project}/releases/{version}/artifacts/ape?platforms=linux/amd64,darwin/arm64,windows/amd64
```

`platforms` is a comma-separated `os/arch` list. Each side accepts the same alias spellings as everywhere else, so `macOS/aarch64` is `darwin/arm64`. The first entry is the artifact's canonical slot.

Every listed platform then resolves to that artifact. `/{project}?os=darwin&arch=arm64` and `/{project}?os=linux&arch=amd64` redirect to the SAME download URL, with the same digest and ETag. apt, brew, npm and oci still cover every listed platform.

`kind=docker` and `kind=npm-package` are rejected.

A declaration of MORE THAN ONE platform whose uploaded bytes are not an APE returns 400. Such bytes carry no `MZqFpD` magic. Publish per-platform builds to `/artifacts/{os}/{arch}` instead.

A declared `windows/*` platform is checked against the bytes too. An APE whose PE header is the one-section do-nothing stub maps none of the payload. Such a binary starts on Windows and exits 0 without a run. That upload therefore returns 400, rather than a published download that fails silently.

Every artifact in a release's JSON carries a `platforms` array. An ordinary per-platform artifact has one entry there. Read that array rather than `os` and `arch` alone.

Hash-reference uploads work when `GET __BASE_URL__/api/v1/server-info` advertises `"upload_by_sha256": true`. A file byte-same to one this project already uploaded, in any release, can be registered for more os/arch slots without a re-send. PUT the artifact URL with an EMPTY body and `?upload_sha256=<hex sha256 of the file>`.

The created rows and responses are same to a full upload's. The reference composes with the os/arch list grammar above. A 404 means the blob is not available to this project, because it is unknown, another project's, or garbage-collected. Fall back to a full upload then.

NEVER send an empty-body `upload_sha256` request to a server that does not advertise the capability. Such a server stores the empty body as the artifact. Together with `upload_session=` the parameter keeps its session-integrity meaning, described below.

A proxy in front of the server may cap a single request body. Cloudflare's edge rejects a body over 100 MB. Check `GET __BASE_URL__/api/v1/server-info` for `max_direct_upload_bytes`. Anything larger must go through a chunked upload session instead of one request.

```
POST   __BASE_URL__/api/v1/uploads                 -> {"id": ...}
PATCH  __BASE_URL__/api/v1/uploads/{id}?offset=N   append chunk at offset (repeat)
PUT    __BASE_URL__/api/v1/projects/{project}/releases/{version}/artifacts/{os}/{arch}?upload_session={id}&upload_sha256={hex}
```

The finalize step is the ORIGINAL upload endpoint with an empty body. The assembled bytes become the request body. This works on the site-deploy PUT too. An offset must equal the committed size, and a 409 returns the actual size to resume from. `GET __BASE_URL__/api/v1/uploads/{id}` reads that size, and DELETE aborts the session. The `buildhost publish` CLI does all of this automatically.

## Downloading

Each service has its own subdomain. The versions of the download service resolves and redirects to the static endpoint:

```
# The latest version (version defaults to latest when omitted)
curl -LO __DL_URL__/myapp?os=linux&arch=amd64

# A specific version
curl -LO "__DL_URL__/myapp?v=1&os=linux&arch=amd64"

# The latest build of a git branch
curl -LO "__DL_URL__/myapp?branch=main&os=linux&arch=amd64"
```

The bare download URL carries no `v=` and no `branch=`. It always resolves the newest build of the project's default branch. An upload from another branch never affects it. This is guaranteed, and buildhost's e2e regression tests cover it. Do not re-verify it per project.

Add `&fmt=` to repackage on the fly. Supported values.

```
curl -LO "__DL_URL__/myapp?os=linux&arch=amd64&fmt=tar.gz"
```

Every download request redirects to the unified, cacheable static endpoint `__STATIC_URL__/file?project=&v=&os=&arch=&fmt=`. The static endpoint requires a concrete version: a request with `v=latest` returns HTTP 400, so resolve the version first (use a download URL without `v=`, or the API).

### GitHub release assets

The mirror service holds public GitHub release assets under GitHub's own path. Put `__MIRROR_URL__/` in front of `github.com`, and send a read-scoped token:

```
curl -fL -H "Authorization: Bearer $TOKEN" -o protoc.zip \
  "__MIRROR_URL__/github.com/protocolbuffers/protobuf/releases/download/v29.3/protoc-29.3-linux-x86_64.zip"
```

The first request fetches the asset from GitHub. Every later request redirects to the cached `__STATIC_URL__/file?mirror=github.com&name=<asset>&sha256=<hex>`, so keep `-L`. A GitHub outage does not stop a build that downloaded the asset before. Only `releases/download/<tag>/<asset>` is served. `releases/latest/download/...` is not, because it names a different asset over time.

## Package managers

APT (Debian / Ubuntu). Each project is its own GPG-signed repository. The generated installer adds the signing key and source, then refreshes the index:

```
curl -fsSL __APT_URL__/myapp/install.sh | sudo sh
sudo apt-get install myapp
```

For a private project, pass a read token:

```
curl -fsSL -H "Authorization: Bearer $TOKEN" __APT_URL__/myapp/install.sh \
  | sudo BUILDHOST_TOKEN=$TOKEN sh
```

With a token, the installer adds the authenticated source `__APT_URL__/private` instead. That is ONE repository that lists every public project plus each private project the token can read. A package and its private dependencies resolve from one source line and one auth entry. It answers an anonymous request with a 401 and a Basic challenge.

To set it up by hand instead, see the README. APT reads the armored key at __APT_URL__/myapp/key.asc directly via signed-by, so no gpg step is needed.

For a slash-namespaced project the repository URL keeps the slash, but the Debian package name folds `/` and `_` to `-` (for example, `myrepo/server` is served at `__APT_URL__/myrepo/server` and installs as `myrepo-server`).

A `create_service` project's generated deb also ships a systemd user unit at `/usr/lib/systemd/user/<pkg>.service`. That unit is crash-only start. It is bound to the graphical session. The package auto-enables it at install. It starts at each user's next graphical login. A removal disables it again.

The unit runs `/usr/bin/<pkg>` with the project's `service_args`, for example `["serve"]`. Each argument is one quoted word on the `ExecStart` line.

A project can also set `install_args` and `remove_args`, for example `["server", "shield", "--system"]`. The generated deb of a binary then runs `/usr/bin/<pkg>` with them as root: `install_args` from its postinst at install, `remove_args` from its prerm at removal. Set them with the `install_args`. And `remove_args` inputs of the publish actions, one argument per line, or in the release-create body. An absent field leaves the stored list untouched, and `[]` clears it. A hook that fails prints one line and does not fail apt.

A brew install never runs as root, so the formula ignores both lists.

A pre-built `.deb` artifact uploaded as `kind=archive` is served byte-same. Nothing is ever injected into it.

A project can declare its runtime prerequisites as `apt_depends`, in Debian relationship syntax, for example `"bubblewrap | docker.io"`. The generated deb and the Packages entry then carry a `Depends:` line, so `apt-get install` pulls them in. Send the string on release-create (`"apt_depends": "..."`), or on `PATCH __BASE_URL__/api/v1/projects/{project}`. An absent field leaves the stored value untouched. An empty string clears it. A value that is not Debian relationship syntax returns 400 and changes nothing.

A project can also depend on other buildhost projects, as a `depends` list of project names, for example `["ascii-timeline"]`. The Depends line then names each one, the project's `install.sh` also adds each dependency's repository (or, with a token, the authenticated source that lists them all), and the brew formula declares `depends_on "pazer/build/<formula>"`. `apt-get install` and `brew install` therefore install the dependencies too. Send the list on release-create or on the project PATCH. An absent field leaves it untouched, and `[]` clears it. A name that does not resolve, or that the token cannot read, returns 400.

The CLI takes `--depends`, and both actions take a `depends` input.

Homebrew: tap the generated Git repository, trust it, then install. The trust step is required from Homebrew 6.0. On Linux the bottle-less install runs Homebrew's build sandbox. That sandbox needs bubblewrap and an unprivileged user namespace. A container or a CI runner without them needs `HOMEBREW_NO_SANDBOX_LINUX=1` instead.

```
brew trust __BREW_URL__/tap.git
brew tap pazer/build __BREW_URL__/tap.git
brew install pazer/build/go-toolchain
```

For a private project, tap the authenticated tap instead. It contains every public formula, plus the private projects the token can read. The token goes in the git config as an HTTP Basic `Authorization` header, scoped to the authenticated tap's URL. Never put it in the tap URL: git then reports a redirect on every fetch, and Homebrew rewrites the tap remote without the token. The authenticated tap replaces the public one under the same name. `brew tap --custom-remote` taps it fresh or repoints an existing public tap, and `brew update-reset` moves the checkout onto its unrelated history.

Installed formulae stay installed. Never run `brew untap --force pazer/build`, which uninstalls every formula from the tap. The same git config header authenticates the artifact downloads: a private formula's download strategy reads it from git. `HOMEBREW_BUILDHOST_TOKEN`, when exported, takes precedence. The `?token=` query parameter does not work with `brew tap`, because git appends its own path segments after the query string. Here is an example for a private project named `myrepo/myapp`:

```
brew trust "__BREW_URL__/private/tap.git"
git config --global "http.__BREW_URL__/private/.extraHeader" "Authorization: Basic $(printf 'x:%s' "$TOKEN" | base64 | tr -d '\n')"
brew tap --custom-remote pazer/build "__BREW_URL__/private/tap.git"
brew update-reset "$(brew --repository pazer/build)"
brew install pazer/build/myrepo
```

The tap carries one formula per project, at the latest default-branch release. Its git history holds every published release. Install an older one with `brew version-install`, without a leading `v` on the version. Homebrew extracts it into a personal `<user>/versions` tap as a keg-only `<formula>@<version>`:

```
brew version-install pazer/build/go-toolchain@1.0.0
```

A slash-namespaced project folds `/` to `-` in its formula name. That is the same rule as the rule of the APT package name. The installed command keeps the binary's own name. A formula that is the only one under a root with no formula of its own takes the root's name. `myrepo/myapp` therefore installs as `brew install pazer/build/myrepo` and puts `myapp` on PATH. The folded name `myrepo-myapp` still installs it, through the tap's `formula_renames.json`.

A project can declare its `create_service` setting. Its CI sends that bool on release-create, or an operator sets it through the API. Such a project is a background service, materialized per format. The optional `service_args` list holds the arguments the service starts the binary with, for example `["serve"]`. Set it with the `service_args` input of the publish actions, one argument per line. An absent field leaves the stored list untouched, and `[]` clears it.

Its formula carries a `service do` block. Activate the service once with `brew services start pazer/build/<project>`. It becomes a user LaunchAgent at login, with crash-only start and logs under `$(brew --prefix)/var/log/`. Homebrew's sandbox makes an install-time auto-start impossible for any formula. `brew uninstall` does not stop a service, so run `brew services stop` first. The project's generated deb ships an auto-enabled systemd user unit.

See the APT section for that.

npm (packages are published under the `@buildhost` scope):

```
npm install @buildhost/myapp --registry __NPM_URL__
```

OCI and Docker: the registry is served at `__OCI_URL__/v2/`. A public image pulls anonymously. For a private project, run `docker login __OCI_HOST__` first, where any valid token works as the password.

```
docker pull __OCI_HOST__/myapp:latest
```

## Go module proxy

buildhost serves the protocol of the Go module download, so `go` can fetch this org's private first-party modules alongside everything on the public mirror. Point the toolchain at it with a read-scoped token in `~/.netrc`:

```
# ~/.netrc
machine __GOPROXY_HOST__ login x password $TOKEN
```

```
export GOPROXY=__GOPROXY_URL__,direct
export GOPRIVATE='github.com/<your-org>/*'
go mod download
```

The trailing `,direct` is load-bearing. This proxy serves its own org's modules. It answers 404 for anything else, which is the module protocol's "try the next entry". Everything else is therefore fetched straight from its origin. Default involvs no third-party mirror. A mirror sees the module path of every dependency routed through it.

A failure of the PROXY's own credential is a 403, not a 404. It therefore does NOT fall through to `direct`. An operator's credential problem halts the fetch and is reported, rather than silently papered over.

`GOPRIVATE` keeps your org's module paths out of the public checksum database. It sets `GONOPROXY` and `GONOSUMDB` for you.

Send a read-scoped token to fetch a module in one of this proxy's private namespaces. Without one, every such module is answered 404. That is the same answer a module that does not exist gets. The match is deliberate. A 401 or confirms that the module exists, which is the fact a private module is keeping. A public module needs no credential.

A fetch that fails is answered with a status that says WHY. A 403 means the proxy's own credential failed to read the module. A 502 means the upstream failed. A 404 means the module is not there, or is not visible to you. A 404 never means the proxy failed to read the module on your behalf. That case is the 403.

`__GOPROXY_URL__/health` reports whether the proxy can currently serve a private module at all. It answers 200 or 503 with no credential. With a read token it also gives the reason and the configured prefixes.

## Static sites

buildhost can also host small static sites, with one independent deployment per git branch:

```
buildhost publish-site --server __BASE_URL__ --token $TOKEN \
  --project myapp --branch main --dir ./dist
# served at __SITES_URL__/myapp/@main/
```

The project's own root path is the canonical URL. It serves the default branch directly. A link into a site therefore need not name a branch at all.

```
__SITES_URL__/myapp/            -> index.html, from the default branch
__SITES_URL__/myapp/runner.html -> that file, from the default branch
```

Any other branch, or a specific commit, is named with the `@` sigil. That character cannot occur in a project name or a branch name. It is also very rare in a file name.

```
__SITES_URL__/myapp/@pr-7/          -> the pr-7 preview
__SITES_URL__/myapp/@pr-7/x.css     -> x.css on that branch
__SITES_URL__/myapp/@0f1e2d3/x.css  -> x.css from that exact commit
```

A commit ref takes the full 40-hex sha, or any abbreviation of several characters or more. It resolves while that commit is still the live deployment of some branch. The URL therefore serves exactly that build, or it answers 404. It never quietly becomes a later build.

A redirect only ever runs toward the shorter URL. `@<default branch>` 302s to the bare path above, and never the reverse. The original `/myapp/branch/main/x.css` spelling is not going away either. It 302s to whichever URL above names the same file. Every published link therefore keeps resolving.

A project name is slash-namespaced. The bare path's split is therefore resolved by longest match. It is not the file `repo` under `org`. The `@` form never needs that lookup, because the sigil marks exactly where the project name ends. __SITE_SECTION__
## REST API reference

API routes are on the main domain. Service-specific routes use subdomains.

```
POST   /api/v1/projects                                                      create project
GET    /api/v1/projects                                                      list projects
GET    /api/v1/projects/{project}                                            get project
POST   /api/v1/projects/{project}/releases                                   create release
GET    /api/v1/projects/{project}/releases                                   list releases
GET    /api/v1/projects/{project}/releases/{version}                         get release
PUT    /api/v1/projects/{project}/releases/{version}/artifacts/{os}/{arch}   upload artifact
PUT    /api/v1/projects/{project}/releases/{version}/artifacts/ape           upload one file covering ?platforms=os/arch,...
POST   /api/v1/projects/{project}/releases/{version}/publish                 publish release
GET    /api/v1/server-info                                                   upload limits (public)
POST   /api/v1/uploads                                                       create chunked upload session
GET    /api/v1/uploads/{id}                                                  session committed size
PATCH  /api/v1/uploads/{id}                                                  append chunk (?offset=N)
DELETE /api/v1/uploads/{id}                                                  abort session
GET    /healthz                                                              health check
```

## Notes for automated agents

- Resolve to a concrete version before you call the static endpoint. It rejects `v=latest` with HTTP 400.
- An upload larger than server-info's `max_direct_upload_bytes` must use a chunked upload session. See "Publishing with the REST API". The proxy in front of the server rejects a single request that big before it reaches buildhost.
- For a private project, send the auth token on every request. The APT, npm and OCI endpoints accept it directly. Homebrew needs the authenticated tap, with the token in the git config header. See "Package managers".
- `GET __BASE_URL__/healthz` returns 200 when the server and its database are reachable. Ask the apex: the service subdomains and the site-domain hosts answer it with 404.
- The human-readable README is the authoritative reference for configuration, OIDC auto-provisioning, and deployment.
