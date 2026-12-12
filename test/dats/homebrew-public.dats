# The DOCUMENTED public Homebrew flow, executed verbatim, and what it must
# leave on disk.
#
# The brew commands are not written here. scripts/brew-doc-flows.sh extracts
# them from docs/homebrew.md and substitutes only the host. This suite asserts the
# served /llms.txt agrees with them.
#
# The workflow starts the server and publishes the artifacts; $BUILDHOST_TOKEN,
# $BUILDHOST_BASE_URL and $BREW_HOST come from it.
#
# Runs on the host (--no-sandbox): brew's prefix is outside any sandbox this
# would get, and the point is what brew did to a real file.
#
# see docs/formats/brew-tap.md

shared:
	files:
		start.sh: |
			# Run the documented public flow. Writes $ENV_FILE.
			set -eu
			WORK="$(dirname "$ENV_FILE")"
			"$REPO/scripts/brew-doc-flows.sh" public "$BREW_HOST" > "$WORK/public.sh"
			echo "--- documented public flow, executed verbatim ---"
			cat "$WORK/public.sh"
			TOKEN="$BUILDHOST_TOKEN" bash -euo pipefail "$WORK/public.sh"
			# The APE-shaped fixture installs here rather than in a test. Dats
			# runs tests concurrently, and brew installs at the same time
			# contend for the same prefix.
			brew install pazer/build/ape-fixture
			brew install pazer/build/versioned-fixture
			# dep-app declares depends_on dep-lib. Only dep-app is named here.
			brew install pazer/build/dep-app
			TAP="$(brew --repository pazer/build)"
			# Pull until the tap history holds that release.
			for _ in $(seq 60); do
				git -C "$TAP" fetch -q origin
				[ "$(git -C "$TAP" log --format=%H origin/main -- Formula/versioned-fixture.rb | wc -l)" -ge 2 ] && break
				sleep 1
			done
			# brew update reports what the appended history changed. Its output is
			# what a user sees, so the suite asserts on it below.
			brew update 2>&1 | tee "$WORK/update.txt"
			"$REPO/scripts/brew-doc-flows.sh" version "$BREW_HOST" > "$WORK/version.sh"
			echo "--- documented version flow, executed verbatim ---"
			cat "$WORK/version.sh"
			HOMEBREW_NO_GITHUB_API=1 bash -euo pipefail "$WORK/version.sh"
			HOMEBREW_NO_GITHUB_API=1 brew version-install pazer/build/versioned-fixture@1.0.0
			echo "REPO='$REPO'" > "$ENV_FILE"
			echo "TAP='$TAP'" >> "$ENV_FILE"

setup:
	- cmd: env ENV_FILE={shared.env} REPO="$PWD" sh {shared.start.sh}
	  timeout: 10m

tests:
	# A single flow, documents, empty drift: the blocks the server serves
	# in /llms.txt must be the blocks docs/homebrew.md documents.
	- desc: llms.txt documents the same brew flows as docs/homebrew.md
	  cmd: |
		set -eu
		. {shared.env}
		curl -fsS "$BUILDHOST_BASE_URL/llms.txt" > llms.txt
		# The served blocks are fenced with no language tag; the brew flows are
		# the ones that open with `brew tap`.
		awk '/^```/ { fence = !fence; if (fence) { buf = "" } else if (buf ~ /^brew trust /) { printf "%s", buf }; next }
			fence { buf = buf $0 "\n" }' llms.txt > llms-flows.txt
		test "$(grep -c '^brew trust ' llms-flows.txt)" = "2" || {
			echo "llms.txt: want exactly 2 brew flow blocks (public, private)" >&2; exit 1; }
		# llms.txt names the public host, so compare it after the same
		# substitution the extractor applies to docs/homebrew.md.
		sed -e 's|https://|http://|g' -e "s|brew\.pazer\.build|$BREW_HOST|g" llms-flows.txt > llms-local.txt
		"$REPO/scripts/brew-doc-flows.sh" public "$BREW_HOST" > readme-flows.txt
		"$REPO/scripts/brew-doc-flows.sh" private "$BREW_HOST" >> readme-flows.txt
		diff -u readme-flows.txt llms-local.txt
		echo "docs-agree"
	  outputs:
		stdout:
			- "docs-agree"

	# The tripwire against smuggling CI-only crutches into the executed
	# commands: every line is a plain brew command or a token export. The one
	# exception is the git config header that carries the private tap's token,
	# because brew has no command that stores a git credential. The
	# tap/trust/install skeleton is present.
	- desc: the documented flows are brew commands only, plus the private token header
	  cmd: |
		set -eu
		. {shared.env}
		header="^git config --global \"http\\.http://$BREW_HOST/private/\\.extraHeader\" \"Authorization: Basic "
		for leg in public private; do
			"$REPO/scripts/brew-doc-flows.sh" "$leg" "$BREW_HOST" \
				| grep -v '^[[:space:]]*$' | grep -v '^#' > flow.txt
			if grep -v '^\(brew\|export\) ' flow.txt | grep -qv "$header"; then
				echo "$leg flow has a line that is not brew, export or the token header:" >&2; cat flow.txt >&2; exit 1
			fi
			if [ "$leg" = private ]; then
				grep -q "$header" flow.txt || { echo "private flow lost the token header" >&2; exit 1; }
			fi
			for want in 'brew tap ' 'brew trust ' 'brew install '; do
				grep -q "^$want" flow.txt || { echo "$leg flow lost $want" >&2; exit 1; }
			done
		done
		echo "flow-shape-ok"
	  outputs:
		stdout:
			- "flow-shape-ok"

	# The formula names the binary itself. An archive would be a second file
	# for brew to extract.
	- desc: the formula downloads the binary itself and asks curl for compression
	  cmd: |
		set -eu
		. {shared.env}
		f="$TAP/Formula/go-toolchain.rb"
		grep -q 'fmt=stripped' "$f" || { echo "the formula url is not the binary download" >&2; cat "$f" >&2; exit 1; }
		if grep -q 'fmt=tar' "$f"; then echo "the formula names an archive" >&2; exit 1; fi
		grep -q 'using: CompressedCurlDownloadStrategy' "$f" || { echo "the formula lost its download strategy" >&2; exit 1; }
		echo "binary-url"
	  outputs:
		stdout:
			- "binary-url"

	# The compression is the HTTP content coding of the response. curl decodes
	# it as it writes, so the file brew caches is the file brew installs.
	- desc: brew receives a compressed response and caches the binary itself
	  cmd: |
		set -euo pipefail
		HOMEBREW_CURL_VERBOSE=1 HOMEBREW_DOWNLOAD_CONCURRENCY=1 brew fetch --force pazer/build/dep-lib > fetch.txt 2>&1 \
			|| { cat fetch.txt >&2; exit 1; }
		grep -i '^> accept-encoding: ' fetch.txt >&2 \
			|| { echo "brew sent no Accept-Encoding" >&2; cat fetch.txt >&2; exit 1; }
		grep -iE '^< content-encoding: (zstd|gzip|br)' fetch.txt >&2 \
			|| { echo "the download was not compressed in transit" >&2; cat fetch.txt >&2; exit 1; }
		cached="$(brew --cache pazer/build/dep-lib)"
		cmp "$cached" "$(brew --prefix pazer/build/dep-lib)/bin/dep-lib" \
			|| { echo "the cached download is not the installed binary" >&2; exit 1; }
		echo "compressed-in-transit"
	  outputs:
		stdout:
			- "compressed-in-transit"

	# The generated formula opts out with skip_clean "bin". This is what turns
	# a regression in that codegen red instead of shipping a binary users
	# cannot run.
	- desc: the installed binary keeps both the execute and the write bit
	  cmd: |
		set -euo pipefail
		bin="$(brew --prefix pazer/build/go-toolchain)/bin/go-toolchain"
		ls -l "$bin"
		test -x "$bin" || { echo "not executable -- Homebrew's Cleaner chmods unrecognized files 0444"; exit 1; }
		test -w "$bin" || { echo "not writable -- an APE rewrites itself on first run"; exit 1; }
		echo "mode-ok"
	  outputs:
		stdout:
			- "mode-ok"

	# The user-facing claim is that the installed thing RUNS. On Linux this is
	# also where an APE assimilates itself, which is what makes the write bit
	# load-bearing. The fixture binary is dats, and its `version` needs no network.
	- desc: the publicly installed binary executes
	  cmd: go-toolchain version
	  outputs:
		stdout:
			- "dats v"

	# The same guarantees against the APE-SHAPED fixture, for anyone shipping a
	# Cosmopolitan binary.
	- desc: a project with several releases installs its latest release
	  cmd: versioned-fixture
	  outputs:
		stdout:
			- "versioned-fixture-2.0.0"

	# brew version-install extracts the release from the tap history into the
	# user's versions tap. The pin is keg-only, so the latest one keeps PATH.
	- desc: brew version-install installs an older release beside the latest
	  cmd: |
		set -euo pipefail
		bin="$(brew --prefix versioned-fixture@1.0.0)/bin/versioned-fixture"
		brew info --json=v2 versioned-fixture@1.0.0 | grep -q '"keg_only": *true' \
			|| { echo "versioned-fixture@1.0.0 must be keg-only" >&2; exit 1; }
		"$bin"
		versioned-fixture
	  outputs:
		stdout:
			- "versioned-fixture-1.0.0"
			- "versioned-fixture-2.0.0"

	# That must not surface as a "New Formulae" entry per release.
	- desc: brew update lists no versioned formula
	  cmd: |
		set -eu
		update="$(dirname {shared.env})/update.txt"
		cat "$update"
		if grep -E '^pazer/build/[^ ]*@' "$update"; then
			echo "brew update listed a versioned formula" >&2; exit 1
		fi
		echo "no-versions-listed"
	  outputs:
		stdout:
			- "no-versions-listed"

	# brew lists every formula file in a tap as a formula of its own, so a
	# file per release floods `brew update` with "New Formulae".
	- desc: the tap holds one formula per project and no versions
	  cmd: |
		set -eu
		. {shared.env}
		(cd "$TAP/Formula" && find . -name '*.rb' | sed 's|^\./||' | sort) > formulas.txt
		grep -qx 'versioned-fixture.rb' formulas.txt
		if grep -q '[@/]' formulas.txt; then
			echo "versioned formulas in the tap:" >&2; cat formulas.txt >&2; exit 1
		fi
		echo "one-per-project"
	  outputs:
		stdout:
			- "one-per-project"

	- desc: brew install of a formula installs the buildhost project it depends on
	  cmd: |
		set -euo pipefail
		grep -n 'depends_on "pazer/build/dep-lib"' "$(brew --repository pazer/build)/Formula/dep-app.rb"
		brew list --formula pazer/build/dep-lib >/dev/null
		dep-lib
		dep-app
	  outputs:
		stdout:
			- "buildhost-homebrew-dep-lib-ok"
			- "buildhost-homebrew-dep-app-ok"

	- desc: an APE-shaped formula installs, keeps its mode, and runs
	  cmd: |
		set -euo pipefail
		bin="$(brew --prefix pazer/build/ape-fixture)/bin/ape-fixture"
		ls -l "$bin"
		test -x "$bin" || { echo "not executable (Cleaner chmods unrecognized files 0444)"; exit 1; }
		test -w "$bin" || { echo "not writable (an APE rewrites itself on first run)"; exit 1; }
		ape-fixture
	  outputs:
		stdout:
			- "buildhost-homebrew-ape-ok"
