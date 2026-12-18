# Homebrew

buildhost exposes a generated Homebrew tap as a Git repository. Add the tap once, trust it, then install formulas through the tap name. `brew trust` is required since Homebrew 6.0, which refuses to evaluate third-party taps until they are trusted (older brews have no `trust` command and enforce nothing):

```bash
brew trust https://brew.pazer.build/tap.git
brew tap pazer/build https://brew.pazer.build/tap.git
brew install pazer/build/go-toolchain
```

Do not install a formula with a naked remote URL, such as `brew install https://brew.pazer.build/go-toolchain`. Modern Homebrew reads that as a formula name or a tap name. It does not clone it as a formula URL.

On Linux these formulas have no bottle. `brew install` therefore runs Homebrew's build sandbox. That sandbox needs bubblewrap, from `apt install bubblewrap`, and Homebrew also instills its own. It needs an unprivileged user namespace too. A hardened host such as Ubuntu 24.04 may need `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`. In a container or a CI runner with no user namespace, set `HOMEBREW_NO_SANDBOX_LINUX=1` instead.

macOS needs neither.

A slash-namespaced project folds `/` to `-` in its formula name. That is the same rule APT applies to a package name. Project `log-streamer/client` therefore installs as `brew install pazer/build/log-streamer-client`.

A repo whose one binary has a different name publishes it as `<repo>/<binary>`. Such a formula takes the repo's name: `simple-llm-harness/slh` installs as `brew install pazer/build/simple-llm-harness`, and puts `slh` on PATH. The rule applies when the root has no formula of its own and holds no other formula. The old folded name still installs it, through the tap's `formula_renames.json`.

A project whose name starts with a digit cannot be served as a formula at all. Homebrew derives the Ruby class from the formula name. A Ruby class cannot start with a digit. Such a project is therefore omitted from the tap.

## Private projects

A private project never appears in the public tap. Tap the **authenticated tap** instead. It serves every public formula, plus the private projects your token can read. It therefore replaces the public tap under the same name.

`brew tap --custom-remote` taps it fresh, or repoints a public tap you already added. The authenticated tap's history shares no commits with the public tap's, so `brew update-reset` then moves the checkout onto it. Formulae you already installed stay installed. Do not run `brew untap --force pazer/build`: it uninstalls every formula installed from the tap.

The token goes in your git config, as an HTTP Basic `Authorization` header scoped to the authenticated tap's URL. The username is ignored, and `x` is the convention. Do not put the token in the tap URL. git then reports a redirect on every fetch. Homebrew answers that by rewriting the tap's remote without the token.

That header also authenticates the artifact downloads. A private formula's download strategy asks git for the header it sends to the authenticated tap, and sends it with the download. The token is never written into the tap. `HOMEBREW_BUILDHOST_TOKEN`, when you export it, takes precedence over the git config. Homebrew passes only `HOMEBREW_` variables to a formula, which is why a plain `BUILDHOST_TOKEN` cannot reach it.

The example below uses a private project named `myrepo/myapp`, the only project under `myrepo`. Under the rule above it installs as `myrepo`. The installed command keeps the binary's own name, `myapp`:

```bash
brew trust "https://brew.pazer.build/private/tap.git"
git config --global "http.https://brew.pazer.build/private/.extraHeader" "Authorization: Basic $(printf 'x:%s' "$TOKEN" | base64 | tr -d '\n')"
brew tap --custom-remote pazer/build "https://brew.pazer.build/private/tap.git"
brew update-reset "$(brew --repository pazer/build)"
brew install pazer/build/myrepo
```

`brew update` refreshes the tap with the header in your git config. The `?token=` query parameter does not work with `brew tap`. git appends its own path segments after the query string, such as `/info/refs`. The URL then stops resolving as a git repository.

## Specific versions

The tap carries one formula per project, at the latest release on the default branch, so `brew update` lists no versions. Its git history holds every published release. Install one with `brew version-install`, without a leading `v` on the version:

```bash
brew version-install pazer/build/go-toolchain@1.0.0
```

Homebrew copies that release's formula out of the tap history into a personal `<user>/versions` tap, as `<formula>@<version>`, and installs it from there. A pinned version is keg-only, so it installs beside the latest one without a link conflict. Run it from `$(brew --prefix go-toolchain@1.0.0)/bin/go-toolchain`, or `brew link --force` it after `brew unlink go-toolchain`. When the version asked for is the latest one, `brew version-install` installs the ordinary formula instead.

A private project works the same way through the authenticated tap, with the git config header set as above. A release appears in the history once buildhost hashed its download. A background worker does that at start and when a tap refresh finds a release it lacks.

## Dependencies on other buildhost projects (depends)

A project that declares `depends` (see the APT page) gets a `depends_on "pazer/build/<formula>"` line in its formula for each dependency. `brew install pazer/build/api-cli` then installs `pazer/build/ascii-timeline` first. The name carries the tap, because brew resolves a bare name against homebrew-core first. So the formulas assume the tap name `pazer/build` that every install command here uses. A private dependency needs the authenticated tap. The public tap does not list it, so brew stops with "No available formula".

## Background services (create_service)

A project can declare that its binary runs as a background service. Declare it in the publishing repo's CI. That CI is with `create_service: 'true'` on the `buildhost-create-release` or `buildhost-publish` action. go-toolchain's composite spells that as `autorelease_args: create_service=true`. Every publish asserts the declared value. An absent input leaves the stored setting untouched. An operator can also flip it directly, with `PATCH /api/v1/projects/{project}` and a body of `{"create_service": true}`.

The `service_args` input names the arguments the service starts the binary with, one per line, for example `serve`. The formula's `service do` block and the deb's systemd unit both pass them in order. An empty input leaves the stored list untouched. `PATCH /api/v1/projects/{project}` with `{"service_args": []}` clears it.

The `install_args` and `remove_args` settings do nothing for a formula. They run the binary as root from the deb's maintainer scripts, and a brew install never runs as root.

Each install format materializes the setting its own way. A Homebrew formula gains a `service do` block. One command activates it, once. It then starts at login, and it survives an upgrade, because the block runs the `opt` path.

```bash
brew services start pazer/build/competent-search-thing
```

Homebrew cannot run that for you at install. A formula's only install-time hook is `post_install`. That hook runs inside brew's sandbox. That profile denies every file write outside a build path, and `~/Library/LaunchAgents` is one of them. No formula can therefore register a LaunchAgent. `brew uninstall` does not stop a service either.

Run `brew services stop <tap>/<project>` before you remove it.

The service restarts only after a crash, through `keep_alive successful_exit: false`. A clean exit stays exited. It logs to `$(brew --prefix)/var/log/<name>.log`. On Linux prefer the APT install below, because brew's Linux units carry no graphical-session ordering. The APT section describes the deb materialization, which does auto-enable. Every other format, meaning raw, zip, npm and OCI, stores the flag and materializes nothing.
