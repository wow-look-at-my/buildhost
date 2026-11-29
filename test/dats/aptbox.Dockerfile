
# The apt client for test/dats/apt-install.dats.
#
# The suite used to install onto the runner itself. That made it depend on
# whatever apt state that host carried and left cleanup to a teardown. A
# container fixes both: exactly a single extra source, an apt state baked at
# build time, and nothing to undo afterwards.
#
# Building it is the workflow's job, in its own untimed step. The suite's
# setup hook never pays for a base-image pull or these installs.
FROM ubuntu:24.04

# curl and gnupg fetch and dearmor the repository key. systemd supplies the
# systemctl a create_service package's postinst calls. The apt lists stay in the
# image so a package's dependencies still resolve.
#
# archive.ubuntu.com is one host, and an outage there must not fail a suite
# that tests buildhost. So the build tries a mirror when the archive does not
# answer. apt checks each index against the Ubuntu keys in the image, so a
# mirror cannot change a package. The sources stay on the host that answered,
# because the suite installs dependencies from them later. Error-Mode=any is
# what makes an index that did not download fail the update: the default is a
# warning and exit 0.
RUN set -eu; \
	base() { \
		apt-get update -o APT::Update::Error-Mode=any -o Acquire::http::Timeout=20 -o Acquire::Retries=0 \
		&& apt-get install -y --no-install-recommends \
			ca-certificates \
			curl \
			gnupg \
			systemd; \
	}; \
	if base; then exit 0; fi; \
	for mirror in azure.archive.ubuntu.com mirrors.edge.kernel.org; do \
		echo "aptbox: the Ubuntu archive did not answer, so the sources move to $mirror" >&2; \
		sed -i -E "/^URIs:/ s#http://[^/]+/ubuntu/#http://$mirror/ubuntu/#" /etc/apt/sources.list.d/ubuntu.sources; \
		if base; then exit 0; fi; \
	done; \
	echo "aptbox: the Ubuntu archive and every mirror failed" >&2; \
	exit 1

# A single test asserts the APE launcher works for a user who cannot write
# /usr/bin, which is the case that was broken. Root cannot exercise it.
RUN useradd --create-home --no-log-init --uid 1001 aptuser
