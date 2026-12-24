# Homebrew formulas and the generated tap

`internal/brew/`. Extracted verbatim from CLAUDE.md. Paragraph breaks go at the existing topic boundaries. No wording changed.

## Routes

`brew.{domain}/tap.git` is a first-class cloneable tap URL. Its smart-HTTP pair is served directly. The bare `/tap.git` path and the dumb file paths still 301 an ANONYMOUS request to `git.{domain}/brew/tap.git`, which is equally cloneable.

A formula is also fetchable at `brew.{domain}/Formula/{project}.rb`, and at the legacy `brew.{domain}/{project}`. A tap formula FILENAME folds the slash namespace, so `tapFormulaName` turns `gcc/pgo` into `gcc-pgo.rb`. The formula routes therefore resolve a folded name back to its project when no project matches it literally. `Handler.parseRoute` does that.

A literally named project always wins. `auth.TokenCanReadProject` restricts a fold candidate, which is the tap-membership rule. An anonymous probe of a private project's folded name therefore stays a 404, and never a 401 existence leak. `requireProject` still applies its normal auth to the resolved project.

The `{project}.rb` pattern is ONE path segment. A slash-namespaced name therefore also gets `brew.{domain}/Formula/{path...}`. Without that route, `/Formula/gcc/pgo.rb` fell through to the legacy `/{project}` route. That route read the whole path as a project name, and answered "project not found".

The name a user TYPES is the folded one, as in `brew install pazer/build/gcc-pgo`. A Homebrew formula name cannot contain `/`. `repackage.BrewFormulaName` is that fold. The admin dashboard, the web frontend, llms.txt and the README all install through it.

## A sole nested formula takes its root's name

A repo whose only binary has a different name publishes as `<repo>/<binary>`. `tapFormulaNames` gives that formula the folded name of the topmost root that has no formula of its own and holds no other formula. `simple-llm-harness/slh` is therefore `Formula/simple-llm-harness.rb`, class `SimpleLlmHarness`, and still installs `slh`. A root name that another formula already folds to stays with that formula. The tap history writes past releases at the same path, so `brew version-install` finds them under the new name.

The tap writes `formula_renames.json` at its root, mapping each folded name to its new one. Brew reads it to resolve `brew install` of the old name, and `brew update` migrates an installed keg. The formula route `brew.{domain}/Formula/{name}.rb` still serves the folded name only.

## Authenticated tap

`brew.{domain}/private/tap.git` challenges an anonymous request with a 401 and a Basic realm. git does NOT send a URL-embedded credential preemptively, and waits for a challenge. A 200 therefore makes a client with a URL credential silently ingest the public-only tap. The documented flow sends the token as an `http.<url>.extraHeader` instead. A URL credential makes git report a redirect on every fetch, and Homebrew rewrites the tap remote to the redirect target without the credential.

The route then serves a tap scoped to the credential. That tap holds every public project, plus the private projects the token can read. `auth.TokenCanReadProject` decides that, which is the same rule requireProject applies to a single-project read. Tap membership can therefore never leak a name the token cannot read directly.

A credentialed request to plain `/tap.git` is likewise served in place, rather than redirected. A redirect drops the credential mid-flight.

A private formula carries `repackage.BrewPrivateStrategy` inline, guarded by `unless defined?`. `brew extract` copies a formula into a tap that has no `lib/`. The formula cannot require a file from this tap. It downloads `using: BuildhostCurlDownloadStrategy` (`internal/repackage/brew-private-strategy.rb`). That strategy sends `Authorization: Bearer $HOMEBREW_BUILDHOST_TOKEN` when the variable is set. Otherwise it sends the `Authorization` header git sends to the authenticated tap, from `git config --get-urlmatch http.extraHeader <brew URL>/private/tap.git`.

That is the header the documented flow stores, so one credential serves the tap and the downloads. The tap URL is the download URL's host with `dl.` turned to `brew.`. With neither, the fetch fails and names both ways.

Homebrew's `bin/brew` passes a formula only `HOME`, `PATH`, a few terminal and proxy variables, and every `HOMEBREW_` variable. `git config` therefore finds `~/.gitconfig`, but not a git config that `XDG_CONFIG_HOME` or `GIT_CONFIG_GLOBAL` moved elsewhere. A user whose config lives there exports `HOMEBREW_BUILDHOST_TOKEN` instead. The download runs in the main brew process, before the build sandbox, so the sandbox does not hide the config. `TestBrewPrivateStrategy_*` runs the strategy in Ruby against a git config. The `homebrew-private` e2e suite runs the documented flow with no `HOMEBREW_BUILDHOST_TOKEN`.

The tap itself never embeds a token. The authenticated dl redirect completes the chain with its signed-token Location.

A credentialed tap or formula response carries `Cache-Control: private, no-store` and `Vary: Authorization`. The CDN can therefore never serve one scope's tap to another.

## Versioned formulas

The tap TREE holds ONE formula per project, the latest release. It never holds a `name@version` file. Homebrew lists every file under `Formula/` as a formula of its own (`Tap#formula_files` globs `Formula/**/*.rb`), so a file per release floods `brew update` with "New Formulae". `TestTap_OneFormulaPerProject` guards it.

The tap HISTORY holds every published default-branch release. `brew version-install <tap>/<formula>@<version>` finds no such formula. As a result, it runs `brew extract`, which walks the git log of `Formula/<formula>.rb` back from HEAD to the commit whose `version` matches. It writes that file into the user's `<user>/versions` tap with the class renamed to `<Formula>AT<version>`, then installs it. `brew extract` source: `Library/Homebrew/dev-cmd/extract.rb`.

`refreshTapLineage` therefore appends, before the commit of the current tree, one commit per past release the lineage has not recorded. Each commit sets that project's formula to that release. `buildhost-history-keys` in the lineage directory records each formula state (path plus a sha256 of its bytes) the history already holds. A re-rendered release, from a new digest or a template change, is a new state and is appended again. As a result, `brew extract` finds the current bytes first. The commits only append, so a clone still fast-forwards.

`TestSmartClone_HistoryHoldsEveryVersion` guards it.

A history formula needs the digest of every artifact of every release. A tap request never computes one for a past release: `formulaHistory` mode leaves a release with an uncached digest out and queues it. This is on the handler's one background filler (`queueDigestFill`). When the queue drains the filler drops every live lineage, so the next fetch appends the release. `buildhost serve` queues every missing digest at start (`brew.BackfillHistoryDigests`), which covers the first deploy and every `TransformVersion` bump. Hashing past releases on the request path pinned the CPU on a first clone.

`TestTap_BuildDigestsLatestReleaseOnly` and `TestTapHistory_PendingDigestFillsInBackground` guard it.

`brew.{domain}/Formula/<formula>@<version>.rb` serves one release's formula directly. The version is `release.Version` without a leading `v`, or `version_num` when the version is empty. Its digests are computed on that request.

Every formula declares `keg_only` when its class name is not the base class name, which `Module#name` gives at load time. The tap's own formula keeps the base name, so it links. A formula `brew extract` renamed is keg-only, so it installs beside the latest one. This ships the same binary name, without a link conflict in either order. The reason is a string, not `keg_only :versioned_formula`.

Homebrew 7 auto-links a `:versioned_formula` keg when no sibling version is installed (`FormulaInstaller#auto_link_versioned_keg_only?`). It relies on finding the siblings to unlink them when another version links. Full `user/repo/name` names key in a third-party tap it never finds them: `Tap#prefix_to_versioned_formulae_names`, and `Formula#versioned_formulae_names` looks up the short name. Installing a pin and then the unversioned formula therefore failed with "Can not symlink bin/<name>". A string reason is never auto-linked.

The class name is `repackage.BrewVersionedClassName`, a port of Homebrew's `Formulary.class_s`. Homebrew turns `@<digit>` into `AT`, so `ns-app@1.2.3` is `NsAppAT123`. A version that does not start with a digit keeps its `@` and cannot be a Ruby constant. As a result, it gets no versioned formula. Neither does one whose class name comes out with any other non-constant character, such as `1.0.0--x`.

## Formula codegen must always emit valid, loadable Ruby

The class name comes from `repackage.BrewClassName`. It mirrors Homebrew's own filename-to-class derivation in `Formulary.class_s`. The next character is upcased, so `go1.2.3` becomes `Go123`.

`repackage.BrewEligibleProjectName` excluds a digit-leading project name. A formula endpoint answers 404 for it, and the tap skips it. `class 7zip < Formula` is a Ruby syntax error. No substitute class satisfies brew's loader either, because `Formulary.class_s("7zip")` returns `"7zip"`, which is not a legal constant. Both facts were measured against Homebrew 6.0.9.

**Every formula carries a TOP-LEVEL `url` and `sha256`.** That is the canonical resource, which is linux/intel when present, and otherwise the first in stable (OS, Arch) order. `repackage.brewCanonicalResource` picks it. The per-platform `on_<os>` and `on_<arch>` stanzas come in addition.

Homebrew must find a stable URL on EVERY platform to import a formula at all. It otherwise reports "formula requires at least a URL". One failed import poisons whole-tap evaluation, so a linux-only project used to break the tap for every macOS user.

An `on_*` block still overrides `url` and `sha256` on a platform it matches. A formula whose resources span only ONE os additionally declares `depends_on :linux` or `depends_on :macos`. That is homebrew-core's single-platform pattern. A foreign-platform install therefore fails cleanly, instead of a fetch of a binary that cannot run.

## Dependencies

A project's `depends` list renders one `depends_on "<repackage.BrewTap>/<formula>"` line per dependency, after the platform `depends_on`. `repackage.BrewTap` is `pazer/build`, the tap name every install command uses. The tap names each dependency by its tap formula name from `tapFormulaNames` (`formulaDepends`). That name depends a dependency that takes its root's name. A formula with such a dependency renders a second time once the names are known (`dependsRenamed`). The single-formula route and `fmt=brew` know no tap, so they use the folded name, which `formula_renames.json` still maps.

## Opt-in `service do` block

`projects.create_service` arrives in migration 013. It is the packaging-agnostic background-service setting. The publishing repo's CI DECLARES it, as an optional `create_service` bool on release-create. The `buildhost-create-release` and `buildhost-publish` actions carry that input. It is asserted idempotently on EVERY publish. An absent value leaves the stored setting untouched, so an old CI never clobbers it.

That follows the default_branch reassertion precedent. An operator can also flip it directly, through `PATCH /api/v1/projects/{project}`.

Only a BOOL crosses the wire either way. No publisher-controlled Ruby can therefore enter the template.

A flagged binary-kind project's formula gains a `service do` block. It carries `run [opt_bin/"<InstallName>"]`, and the opt path survives an upgrade. Each of `projects.service_args` follows in the array as a Ruby string literal, escaped, so an argument cannot interpolate. The API refuses a control character. The formula cannot break. It carries `keep_alive successful_exit: false`, which is launchd's `KeepAlive {SuccessfulExit: false}`, and means CRASH-ONLY restart.

A plain `keep_alive true` respawns a deliberately-exiting app about every few seconds, such as a single-instance exit-0 handoff. It carries `log_path` and `error_log_path` under `var/"log/"`, and brew services mkpaths the log parents itself before load, through `Service#path_dirs`. It carries `process_type :interactive`.

ONE `brew services start <tap>/<project>` then manages the binary as a login service. On macOS that is a user LaunchAgent in the gui domain. An upgrade keeps it running, through opt_bin.

Install-time auto-start is STRUCTURALLY impossible in a formula. `post_install` is the only install hook. It runs inside brew's seatbelt sandbox. That profile is a global `(deny file-write*)` plus a build-path allowlist, from `formula_installer.rb` post_install and `extend/os/mac/sandbox.rb` SEATBELT_ERB. `~/Library/LaunchAgents` is therefore unwritable. A nested `brew services start` cannot work there.

A failing `post_install` also sets `Homebrew.failed`, which is a red install. Never ship one.

`brew uninstall` does NOT stop a service, because only `caveats.rb` consumes `Utils::Service`. Document `brew services stop` before removal.

On Linux, brew's systemd user units carry no graphical-session ordering and no environment. That is documented as a poor fit for a GUI app. The deb materialization is the Linux path. See `internal/repackage`.

A non-binary kind never emits the block, because the block references `opt_bin`, which only `bin.install` stages. The flag-off rendering is pinned BYTE-Same to the pre-flag output. Formula bytes feed the tap's content-addressed git objects, so off-state drift mints a spurious tap commit for every project.

A slash-named project calls `bin.install` on the BASENAME. The download's `Content-Disposition` names the project, and brew keeps only the basename of that name. The staged file is therefore just the basename. An install of the slashed path answers ENOENT.

## Installed file modes

**A binary-kind formula pairs `chmod 0755, bin/"<InstallName>"` with `skip_clean "bin"`.** Homebrew's Cleaner rewrites the mode of everything under `bin`, whatever the formula installed. `Library/Homebrew/extend/os/{linux,mac}/cleaner.rb` holds it. It writes `0555` for a file it recognizes as executable, which is a `#!` script, an ELF, or a Mach-O. It writes `0444` for anything else.

A Cosmopolitan APE binary such as go-toolchain was therefore installed `0444`. Nothing was able to execute it. `0555` is no better. An APE assimilates itself on first run, which rewrites its own file into a native ELF or Mach-O. Without the write bit it dies with "cannot create <path>: Permission denied".

`skip_clean` prunes the Cleaner for `bin`, through `Formula#skip_clean?` and `Find.prune`. The installed `0755` therefore survives. The mode of the downloaded file is irrelevant to brew either way. A non-binary kind stages nothing under `bin` and keeps the default cleanup. This was verified against Homebrew 6.x on Linux, end to end: `0444` before, and `0755` plus a successful self-assimilating run after.

## The download is the binary, compressed in transit

A formula `url` is `dl.{domain}/{project}?arch=&coding=zstd&fmt=stripped&os=&v=`. It serves the binary itself. No archive wraps it, so brew has nothing to extract. The `sha256` is the checksum of that binary. `coding=zstd` pins the CDN's cached object for the URL to zstd. An upload that is its own payload passes the stored zstd stream through with no recompression work.

A curl without zstd support gets the coding it named in `Accept-Encoding` instead. `docs/http/static-endpoint.md` describes the `stripped` format.

The compression is standard HTTP content coding. The client names what it accepts in `Accept-Encoding`. The server answers with a `Content-Encoding` that the client named, or with the plain bytes. Every answer decodes to the same bytes. Any HTTP client can use the URL:

```bash
curl --compressed -LO "https://dl.pazer.build/go-toolchain?arch=arm64&fmt=stripped&os=darwin"
```

Homebrew's own curl call sends no `Accept-Encoding`, and its formula DSL has no option that adds one. Every formula therefore carries `repackage.BrewDownloadStrategy` inline (`internal/repackage/brew-download-strategy.rb`). `CompressedCurlDownloadStrategy` adds curl's `--compressed` flag to the download and nothing else. curl then sends `Accept-Encoding`. It decodes the response as it writes the file. curl offers the codings it was built with. macOS curl takes gzip. A curl with zstd support takes zstd.

The class holds nothing of buildhost. A formula with the class and its `using:` removed still installs: brew then fetches the same bytes with no compression, and the checksum still matches. `brew extract` copies the class with the formula, which is why it is inline. Homebrew loads each formula file in a module of its own, so the class of one formula never replaces the class of another.

The class drops curl's resume arguments. A byte range of a compressed body cannot be decoded. The header probe that brew makes before a download goes through `curl_output`, which the class leaves alone. The probe therefore reads the length of the plain bytes, which is the length of the cached file.

`BuildhostCurlDownloadStrategy`, the private strategy above, is a subclass, so a private download is compressed the same way. `TestBrewDownloadStrategy_AsksCurlForCompression` runs both classes in Ruby. The `homebrew-public` e2e suite asserts that brew received a compressed response and cached the binary itself.

## Digest cache

Each sha256 is computed from the bytes the download URL decodes to, which are the bytes of `repackage.OpenArtifactStream`. Each one is **cached in `packaged_artifacts` under `format="stripped"`**. `payloadSHA256` in `formula.go` does that. It fills lazily on the first request. Every later request is a DB read, rather than a strip and hash per artifact.

The row is a digest cache only. `storage_key` records the SOURCE artifact blob. No stripped binary is stored, and a download still strips on demand.

That is sound because the bytes are fixed per artifact. The input is content-addressed. The strip adds nothing that changes between runs. `TestStrippedELFIsStrippedAndNeverPacked` pins that the served bytes are the hashed bytes. The row's metadata records `repackage.TransformVersion`, and a row from another version is refilled. The rows ride the existing retention cascade, and `deleteReleaseRows` drops them with their artifacts.

A formula that names a `fmt=tar.gz` URL comes from before this design. A release it names still downloads, because the `tar.gz` format still exists.

## Tap git history

The tap itself is served from a **persistent, append-only, per-lineage git history**. It lives under `{DataDir}/brew-tap/<sha256(key)>/`, in `taphistory.go`. It is NOT under the swept `{DataDir}/tmp`. That follows the durable-state precedent of `apt-signing.key` and `download-signing.key`.

There is one lineage per **(request-derived base URL, credential scope)** key. The base URL is part of the key because a tap must never be served with another host's URLs baked in. The credential scope is part of it because tap contents depend on what the credential may read. `tapScopeKey` computes that scope, as anon, a DB-token ID, or an OIDC subject plus namespace. One scope's lineage can therefore never be handed to another.

Mmap through an `os.R servs itoot`. That is the storage-layer pattern, with no heap buffering and no path escape.

**A ref only ever fast-forwards.** A rebuild reads the persisted tip. It REUSES that tip when the new content's tree is unchanged. As a result, a periodic rebuild adds no growth. The commit sha is deterministic, from zero timestamps, a fixed identity, and content. A rebuild otherwise appends a commit with `parent <tip>`.

Temp file and rename writes objects. A reader therefore never sees a ref that names a missing object. A crash leaves a consistent store.

This is what keeps Homebrew's updater working. `brew update` runs `git fetch --force` and `git rebase origin/main` per tap. The old throwaway-snapshot design minted an unrelated PARENTLESS root per build. That wedged every client mid-rebase, in add/add conflicts, after every publish. An already-wedged clone recovers once, with `brew update-reset`. Append-only objects also fix the dumb-HTTP consistency race.

The in-memory layer, in `tapcache.go`, is now a rebuild-rate gate plus an open `os.Root` cache. It allows at most one content re-check per `tapCacheTTL`, many seconds, per lineage. It sweeps an expired entry on access. `tapCacheMaxEntries` caps the map, and eviction closes file descriptors only. As a result, the history stays.

A re-check renders every visible project's formula and every past release's history formula. It costs seconds on a busy registry. It runs off the request path. `awaitTapLineage` starts at most one refresh per lineage directory (`Handler.tapRefreshes`), detached from the request's cancellation and outside `tapMu`. A lineage with no tip yet waits for that refresh. A lineage with a tip waits at most `tapRefreshWait`, then serves the tip it already has, and the next request gets the new one.

Only a slow refresh serves the tip.

One project never holds the others back. A project whose latest formula fails to render keeps the formula the lineage's tip already holds for its path (`tipFile`, `tapkeep.go`). A project with none is left out. The failure is logged at error level with the project. The version and the error, and the admin dashboard's banner names it (`internal/pkgfail`) until the project renders again. A past release that fails to render is left out of the history and logged.

`TestTapRefresh_ABrokenProjectHoldsNoOtherBack` guards it.

A refresh never builds a digest. It renders each latest formula from cached digests (`formulaTap`). A project whose latest release has no digest yet gets a latest-digest job (`latest.go`), and the refresh waits at most `tapDigestWait` for those jobs. A digest that lands in that time is in this refresh. A slower one keeps its project's last formula, and every other project advances at once. When the job lands it marks the live lineages stale, so the next request names the new release.

A publish starts that job itself. `repackage.OnPublish` runs `releasePublished` when a release becomes its project's latest. The digest is then built before a tap request asks for it, and the first `brew update` after a publish names the new release. `TestTapRefresh_APublishBuildsTheDigestBeforeAnyTapRequest` guards it.

One project that publishes a large artifact every minute therefore never holds another project back. `TestTapRefresh_ASlowDigestHoldsNoOtherProjectBack` guards it.

There is one job per project. A newer release supersedes the release its job builds: the job cancels the build in progress. The job starts on the newest one. A project that publishes faster than its digest builds still lands on its newest release rather than working through a queue. At most `latestDigestSlots` jobs build at once. A slow project holds one slot and the next project builds in another.

A job that fails is logged and shown on the admin dashboard. The next refresh starts it again. `TestTapRefresh_ANewerReleaseSupersedesAnUnfinishedDigest` guards it. The history never queues a project's latest release on the background filler, because the job owns it.

The download names no platform: an APE is one file, so every platform slot of it has the same bytes. One build serves every slot. It writes the slot's row and the artifact's unsuffixed `stripped` row, and a slot with no row of its own reads the unsuffixed one. `TestTapRefresh_AnAPEIsHashedOnceForAllItsPlatforms` guards it. Concurrent builds of one artifact for the filler and the single-formula route share one generation (`internal/flight`).

When the filler drains, it marks every live lineage stale rather than dropping it, so the next request refreshes. The entry keeps the error of its last refresh: a lineage whose refresh fails keeps answering that error. This happens while the next refresh runs, and never falls back to its old tip in silence. `TestTapLineage_StaleMarkKeepsTheLastError` guards it.

The tip commit's date is the epoch on purpose. Every commit carries a zero timestamp, so its sha depends only on its content.

A failed refresh is an `errTapBuild` 500 for every request that waits on it. Every later request gets the same 500 until the next refresh succeeds, one `tapCacheTTL` later. `TestTapRefresh_FailureWithTipIsAnError` and `TestTapRefresh_FailureWithoutTipIsAnError` guard it. `TestServeUploadPack_FlushesBeforePackAssembly` guards the early flush. A refresh that once ran inside the request, under the global mutex, took longer than the CDN's origin timeout, and `brew update` failed with a 524.

`TestTapRefresh_SlowRefreshServesPersistedTip` guards it.

`tapHistoryMaxLineages` caps the DISK store. It evicts a whole lineage, LRU by directory mtime. A junk Host header or a deleted token is therefore unable to grow it without bound. `resetTapCache`, which runs from OnReady, deliberately does NOT remove the history root. It sweeps only a crash orphan, meaning a temp file, and the legacy `{TmpDir}/brew-tap` snapshot root. The cost is a handful of new small objects per content-changing publish per lineage.

## Smart-HTTP serving

`smart.go` makes every tap root additionally answer the git smart protocol.

`GET .../info/refs?service=git-upload-pack` is the ref advertisement. It is derived from the SAME persisted lineage tip the dumb path serves. Without the service parameter the literal route falls through to the exact dumb file serving.

Each root keeps its credential semantics. The smart pair is served DIRECTLY on `git.{domain}/brew/tap.git` and on `brew.{domain}/tap.git`, and both are first-class clone URLs. The pair always lives UNDER a tap path, and never at a host root, whose namespace belongs to the formula and project routes. `/private/tap.git` keeps its 401 challenge. Only the bare `/tap.git` path and the dumb file paths keep the anonymous redirect.

`POST .../git-upload-pack` is the fetch. It assembles a version-2 packfile on the fly, by a walk of the parent and tree links through the lineage's loose objects. A plain clone gets FULL history, so a later dumb or smart fetch fast-forwards. The pack is depth-bounded, with shallow and unshallow lines, only when the client sent `deepen`. A plain clone's capability echo was once mistaken for a depth request, which killed git with "expected ACK/NAK, got 'shallow'".

Negotiation is stateless `multi_ack_detailed`, as git's upload-pack answers it. Each flush-terminated batch gets `ACK <sha> common` for every have the lineage holds as a commit. Then `ACK <sha> ready` once one of them is an ancestor of the want, then NAK. It never gets a pack, which corrupts the next round once history makes git batch its haves. A have that is never ACKed makes git walk its whole local history in rounds and then fetch the whole tap again. Each `brew update` grew with the history until the CDN timed it out.

The last request's pack stops at every common have and leaves out its tree closure, so a `brew update` receives only what the new commits add. Its response opens with `ACK <last common>`, or NAK when there is none, and is flushed before the pack is assembled. A deepen request keeps the full walk: a client-shallow have needs the parents a stop will cut off. `TestServeUploadPack_FetchSendsOnlyMissingObjects` and `TestSmartFetch_IncrementalPackFastForwards` guard it.

The last pack is self-contained from the client's WANT, which is the sha the advertisement handed it, down to the haves the client holds. A publish that lands mid-clone can therefore never produce a ref and pack mismatch. The append-only store and the want together pin the tip. While a smart request streams, its lineage directory is pinned against the disk-cap eviction. `acquireTapLineage` does that, and `Handler.tapPins` holds the refcounts.

Real git prefers smart automatically. `brew tap` and `brew update` now transfer one pack, instead of several loose GETs per past publish. A dumb client, which sends no service parameter, is byte-for-byte unchanged.

`ServeFormula` serves a single project. It is uncached. It is cheap once the digests are cached. The package self-registers through init().
