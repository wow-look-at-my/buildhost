# REST API surface

`internal/api/`. Extracted verbatim from CLAUDE.md. Paragraph breaks go at the existing topic boundaries. No wording changed. The artifact-upload half of this package covers the multi-platform fan-out and the hash-reference uploads. It lives in `docs/uploads.md`.

REST API handlers (projects, releases, artifacts, publish, tokens). Each handler file registers its own routes in init() (see docs/http/routing-and-auth.md).

## Project settings

`PATCH /api/v1/projects/{project}` (`UpdateProjectSettings`) updates the operator-set project settings. A body that names `versioning` gets a 403 and changes nothing. A write token includes a CI job's OIDC token, so versioning changes only from the admin dashboard's project page. A switch to `auto` there keeps the existing releases, and the next number follows the highest one. Request fields are pointer-typed.

An absent one is unchanged. `parseRoute` counts PATCH as a write verb. The centralized requireProject therefore demands a write-scoped token authorized for the project. The release-create body accepts the same optional `create_service` bool, asserted on every publish, and an absent one is untouched. The publishing repo's CI is therefore the declarative surface. No documented flow has a manual API step.

The release-create body takes an optional `apt_depends` string the same way. An empty string clears it. An invalid one is a 400 on either route, before anything is written, and the release-create makes no release.

The optional `depends` list names the buildhost projects the project's packages depend on, for example `["ascii-timeline"]`. It follows the same rules: an absent field is untouched, `[]` clears it, and a refusal is a 400 that writes nothing. A name that does not resolve, or that the token cannot read, is refused as `depends: unknown project "<name>"`. So is the project itself, a dependency cycle, and a list longer than `db.MaxDepends`. The response's `depends` field holds the stored canonical names, joined by commas.

The optional `service_args` list holds the arguments the `create_service` service starts the binary with, for example `["serve", "--config", "/etc/app.xml"]`. It follows the same rules on both routes: an absent field is untouched, and `[]` clears it. An argument that is empty, not UTF-8 or holds a control character is a 400 that writes nothing. So is a list longer than `db.MaxServiceArgs`. The response's `service_args` field is always an array.

The optional `install_args` and `remove_args` lists follow the same rules. A refusal names the field. When a list is set and the artifact is a binary, the generated deb runs `/usr/bin/<pkg>` with it as root. This covers `install_args` from the postinst on `configure`, `remove_args` from the prerm on `remove`. For example, `"install_args": ["server", "shield", "--system"]`. A hook that fails prints one line to stderr and does not fail dpkg.

Homebrew never installs as root, so the formula ignores both lists.

The response's `install_args` and `remove_args` fields are always arrays.

The setting is packaging-format-AGNOSTIC. It says "this project runs as a background service". Each format materializes it in its own way. brew emits a `service do` block. `fmt=deb` emits an auto-enabled systemd user unit. raw, zip, npm and OCI only store it.

## Release lookup

`GET /api/v1/projects/{project}/releases/{version}` resolves `latest`, and the empty spec, to the apex latest published release through `db.GetLatestRelease`. That is the newest published release on the project's default branch. The branch is `projects.default_branch`, which defaults to `master`. buildhost resolves it per project from GitHub with the OIDC token's repo identity. See `docs/apex-latest.md`. No release on that branch means no apex latest. There is deliberately no fallback to newest-overall, which lets a feature branch hijack `latest`.

This mirrors how dl, static and the web frontend already treat `latest`. It does not list every release. Any other `{version}` is still an exact match.

## Publish responses carry their artifacts

Both `PublishRelease` and `GetRelease` return `publishedRelease` (the `db.Release` embedded, so every pre-existing top-level field is unchanged for older clients, plus `artifacts`). Publish already loaded them for its no-artifacts check. As a result, that costs nothing. Pinned by `TestPublishRelease_ReturnsPublishedArtifacts` and `TestGetRelease_ReturnsArtifacts`. The reason it exists is `docs/artifact-storage-records.md`. The low-level publish composite needs the artifact list to post storage records, and there is no artifacts-listing endpoint.

## Size caps

The REST artifact PUT caps an upload at 2 GiB, configurable through `BUILDHOST_MAX_UPLOAD_SIZE`. A JSON endpoint caps at 1 MiB. OCI `docker push` uploads each layer as a separate blob with its own cap (`BUILDHOST_MAX_BLOB_SIZE`, default 10 GiB). A multi-GB image is therefore not bound by the REST cap.
