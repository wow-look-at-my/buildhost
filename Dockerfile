FROM busybox:musl AS dirs
RUN mkdir -p /data && chown 65532:65532 /data
# The APE trampoline is a shell script, and it shells out -- cksum, tr, mkdir,
# cp so far. Installing every applet name against the single static busybox
# costs a directory of symlinks. It stops the next command it needs from being
# another failed container start. The links are relative. This is because this
# directory lands somewhere else in the final image and an absolute link would
# point at a path that is not there.
RUN mkdir -p /shell && cp /bin/busybox /shell/busybox \
    && for a in $(/shell/busybox --list); do ln -sf busybox "/shell/$a"; done
RUN mkdir -p /tmpdir && chmod 1777 /tmpdir

# The binary the final image runs is the ELF the APE's trampoline would have
# staged for THIS target. The trampoline stages into a hardcoded
# /tmp/.ape-run-1-$(id -u) that it picks itself and no variable moves. So a
# deployment's noexec /tmp killed every container at exit 126. Staging here
# means nothing unpacks at run time and /tmp stops mattering.
FROM busybox:musl AS staged
ARG TARGETARCH
COPY build/buildhost build/apestage /in/
# A build container mounts /dev/shm noexec, and busybox as root reads it as
# executable. The APE's own directory list starts there, so name /tmp instead.
RUN APE_LOADERDIR=/tmp sh /in/apestage /in/buildhost /buildhost "$TARGETARCH"

# UPX is its own GPL program. The image ships it as a separate executable and
# the server runs it, so no GPL code is linked into buildhost. The release and
# the tarball digest are pinned.
FROM alpine:3.20 AS upx
ARG TARGETARCH
ARG UPX_VERSION=5.2.1
RUN apk add --no-cache curl xz
# The tarball comes from GitHub's release CDN, which sometimes answers a request
# with a transient error rather than the file (CI saw curl report "error: 618").
# Retry like scripts/fetch-cacerts.sh does, rather than fail on the first answer.
RUN set -eux; \
    case "$TARGETARCH" in \
      amd64) digest=402162aad30af47e60dbd767fb2e64ca394ace9727ba1f40283641f1d1b91657 ;; \
      arm64) digest=a72d112c5970a904a31da0b9c84f919bc16b9a311787c12245508544a78c7d36 ;; \
      *) echo "no UPX build for TARGETARCH=$TARGETARCH" >&2; exit 1 ;; \
    esac; \
    curl -fsSL --proto '=https' --tlsv1.2 \
      --retry 8 --retry-delay 5 --retry-max-time 180 --retry-all-errors \
      -o /tmp/upx.tar.xz \
      "https://github.com/upx/upx/releases/download/v${UPX_VERSION}/upx-${UPX_VERSION}-${TARGETARCH}_linux.tar.xz"; \
    echo "$digest  /tmp/upx.tar.xz" | sha256sum -c -; \
    tar -xJf /tmp/upx.tar.xz -C /opt; \
    install -m 0755 "/opt/upx-${UPX_VERSION}-${TARGETARCH}_linux/upx" /upx; \
    mkdir /upx-licenses; \
    cp "/opt/upx-${UPX_VERSION}-${TARGETARCH}_linux/COPYING" \
       "/opt/upx-${UPX_VERSION}-${TARGETARCH}_linux/LICENSE" /upx-licenses/; \
    chmod 0644 /upx-licenses/*

FROM gcr.io/distroless/static-debian12:nonroot

ARG VERSION=dev

LABEL org.opencontainers.image.source="https://github.com/wow-look-at-my/buildhost"
LABEL org.opencontainers.image.version="${VERSION}"
LABEL org.opencontainers.image.licenses="MIT"
LABEL org.opencontainers.image.description="Universal package registry server"

# An APE starts through its own shell trampoline: the file is a polyglot whose
# header is a shell script. The kernel cannot exec it without either a binfmt
# handler or a shell to interpret that header. distroless ships neither, so the
# image carries the busybox the /data stage already pulls.
COPY --from=dirs /shell /bin
COPY --from=dirs /tmpdir /tmp
# The APE sits under /usr/local/lib and a shebang launcher takes its place on
# PATH, the same shape the deb repackager gives an APE.
COPY --from=staged --chmod=755 /buildhost /usr/local/lib/buildhost/buildhost
COPY --chmod=755 scripts/image-launcher.sh /usr/local/bin/buildhost
COPY --from=upx --chmod=755 /upx /usr/local/lib/buildhost/upx
# The GPL asks that a copy of the license goes with the program.
COPY --from=upx /upx-licenses/ /usr/local/share/licenses/upx/
COPY --from=dirs --chown=65532:65532 /data /var/lib/buildhost

ENV BUILDHOST_DATA_DIR=/var/lib/buildhost
ENV BUILDHOST_DB_PATH=/var/lib/buildhost/buildhost.db

VOLUME /var/lib/buildhost

# Metadata only -- this publishes nothing on the host. It is what lets
# docker-updater find the port serving /.well-known/docker-updater/ without a
# per-deployment label.
EXPOSE 8080

STOPSIGNAL SIGTERM
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["/usr/local/bin/buildhost", "healthcheck"]

USER nonroot
ENTRYPOINT ["/usr/local/bin/buildhost"]
CMD ["serve"]
