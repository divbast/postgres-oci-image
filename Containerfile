# SPDX-License-Identifier: BSD-2-Clause
# SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

# PostgreSQL's major version, which names its packages' folder, the data
# directory and the image's second tag. It and the package names in
# apt.toml move together. The image's own version is PostgreSQL's, which
# app-publish.yml reads from the built image with divbast-postgres version.
ARG PG_MAJOR=19

# The runtime: DHI's static image with glibc, on Debian 13, with no shell
# and no package manager, its nonroot user 65532, and nothing else but
# glibc, libgcc, CA certificates and time zones, each listed in
# /var/lib/dpkg/status.d. CI verifies every image's signature by Docker
# before anything is built.
FROM dhi.io/static:20250419-glibc-debian13@sha256:d0c4f2aa83bcc606bbad05545c3733ae4f78ce3fada63222df6ccecf08c4fb55 AS runtime

# The tools the build stages below use, from DHI's own repository alone:
# Debian's sources are deleted first, so apt takes nothing DHI does not
# build, and a package DHI does not build fails the build rather than
# coming from Debian.
FROM dhi.io/golang:1.27.5-debian13-dev@sha256:6d6c36cd73b3d39f751174fc4bb75884085d6c69ab8d2f07be4ec571baa4c3eb AS toolchain
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
RUN rm /etc/apt/sources.list.d/debian.sources

# PostgreSQL's server and client packages, and every package they need
# that the runtime does not have: apt.toml's closure stage, downloaded by
# ci's apt-locked at exactly the builds and sha256s apt.lock.json locks for
# the architecture. divbast-apt-lock resolved them against this runtime,
# and checked every package's relations then. Each .deb is unpacked into
# /out with its control file in /var/lib/dpkg/status.d and its md5sums
# beside it, so scanners list the package and know its files, which /lists
# names for the prune stage. No maintainer script runs, and none is needed:
# the libraries are found in the loader's default directories.
FROM toolchain AS closure
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
ARG TARGETARCH
# divbast-ci is the named build context ci's builds pass, which hadolint cannot know
# hadolint ignore=DL3022
COPY --from=divbast-ci share/apt-lock/apt-locked /usr/local/bin/
COPY apt.lock.json /tmp/
RUN apt-locked download closure /tmp/debs; \
    install -d /out/var/lib/dpkg/status.d /lists; \
    for deb in /tmp/debs/*.deb; do \
        name=$(dpkg-deb -f "${deb}" Package); \
        dpkg-deb -x "${deb}" /out; \
        dpkg-deb -f "${deb}" >"/out/var/lib/dpkg/status.d/${name}"; \
        rm -rf /tmp/ctl; \
        dpkg-deb -e "${deb}" /tmp/ctl; \
        if [[ -f /tmp/ctl/md5sums ]]; then cp /tmp/ctl/md5sums "/out/var/lib/dpkg/status.d/${name}.md5sums"; fi; \
        dpkg-deb --fsys-tarfile "${deb}" | tar -t \
            | sed -n -e '/\/$/d' -e '/^\.\/usr\/share\/\(man\|lintian\|bug\)\//d' -e 's/^\.//p' >"/lists/${name}"; \
    done; \
    rm -rf /out/usr/share/man /out/usr/share/lintian /out/usr/share/bug /tmp/ctl /tmp/debs /var/lib/apt/lists/*

# Only the packages the image uses ship: prune.sh keeps PostgreSQL's two
# packages, those named below, and every package that ships a library an
# ELF file of a kept package loads, traced by the runtime's own loader in a
# chroot of the image's tree, and deletes the rest, with their status.d
# entries. A library loaded only at run time, with dlopen, is not seen, and
# neither is a data file, so their packages are named: OpenSSL's legacy
# provider, SASL's module for its own password file, readline's key
# bindings and the audit library's settings. readline reads its bindings
# from /etc/inputrc, where the package's maintainer script would copy them,
# so this stage does. The runtime's /usr/share/zoneinfo/localtime leads to
# /etc/localtime, which the runtime lacks, and pg_timezone_names fails on a
# zone it cannot read, so this stage makes that too: a copy of UTC and no
# link, since a host's /etc/localtime mounted there would follow a link and
# take UTC's place. PostgreSQL's just-in-time
# compiler does not ship: with llvmjit.so gone, LLVM and what only LLVM
# loads are dropped by themselves, whatever version they are, and the
# bitcode the compiler reads goes too. PostgreSQL runs every query without
# it. What is kept and dropped goes to the build log. A file the runtime
# has too fails the build, so no package replaces one of the runtime's.
# Every setuid and setgid bit goes: the image runs with no new privileges,
# and none is of use.
FROM closure AS prune
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
ARG PG_MAJOR
COPY --from=runtime / /check/
COPY build/prune.sh /usr/local/bin/prune
RUN find /out ! -type d -printf '%P\n' >/tmp/added; \
    while read -r f; do \
        if [[ -e "/check/${f}" || -L "/check/${f}" ]]; then \
            echo "ERROR: the packages would replace the runtime's own /${f}" >&2; \
            exit 1; \
        fi; \
    done </tmp/added; \
    lib="/usr/lib/postgresql/${PG_MAJOR}/lib"; \
    rm -rf "/out${lib}/bitcode" "/out${lib}/llvmjit_types.bc"; \
    cp -a /out/. /check/; \
    cp /usr/bin/env /check/tmp/env; \
    prune /check /out /lists -x "${lib}/llvmjit.so" \
        "postgresql-${PG_MAJOR}" "postgresql-client-${PG_MAJOR}" \
        openssl-provider-legacy libsasl2-modules-db readline-common libaudit-common; \
    install -D -m 0644 /out/usr/share/readline/inputrc /out/etc/inputrc; \
    install -D -m 0644 /check/usr/share/zoneinfo/Etc/UTC /out/etc/localtime; \
    find /out ! -type l -perm /6000 -exec chmod ug-s {} +; \
    rm -rf /check /tmp/added

# The locales glibc's functions use, which the runtime has none of. initdb
# has the server list them with locale -a, so /usr/bin/locale ships: it and
# C.utf8 are the libc-bin package's, whose other programs do not ship, and
# must be of the runtime's own glibc, since a locale's files are read by
# the glibc they were made for. en_US.utf8 is made here from the locales
# package's sources, as a folder of its own rather than in an archive.
FROM toolchain AS locale
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
ARG TARGETARCH
# divbast-ci is the named build context ci's builds pass, which hadolint cannot know
# hadolint ignore=DL3022
COPY --from=divbast-ci share/apt-lock/apt-locked /usr/local/bin/
COPY apt.lock.json /tmp/
COPY --from=runtime /var/lib/dpkg/status.d/libc6 /tmp/libc6
RUN apt-locked install locale; \
    want=$(sed -n 's/^Version: //p' /tmp/libc6); \
    got=$(dpkg-query -W -f '${Version}' libc-bin); \
    if [[ -z "${want}" || "${got}" != "${want}" ]]; then \
        echo "ERROR: this stage's libc-bin is ${got}, and the runtime's glibc ${want:-unknown}: the two images must hold one glibc" >&2; \
        exit 1; \
    fi; \
    install -D -m 0755 /usr/bin/locale /out/usr/bin/locale; \
    install -d /out/usr/lib/locale; \
    cp -a /usr/lib/locale/C.utf8 /out/usr/lib/locale/; \
    localedef -i en_US -f UTF-8 --no-archive /out/usr/lib/locale/en_US.utf8; \
    rm -rf /var/lib/apt/lists/*

# divbast-initdb.so, which stands in for the shell when initdb runs: the
# image's command preloads it into initdb alone. Its crates are fetched by
# Cargo.lock's hashes, and all else runs with no network: the format and
# lint gates, its test, the build, for the server's path under PG_MAJOR,
# and check-library.sh, which holds it to the hardening and to the three
# functions it exports. Clippy fails the build on what it denies by default
# alone: a lint that is new in a new Rust only warns, and holds no update
# back. No scanner sees what is linked into the library, so an SBOM names
# each crate at Cargo.lock's version, less those only a build runs, and the
# build fails when one of cargo tree's lines is not read. Rust's standard
# library is linked in too, and is not listed, as Cargo.lock has no entry
# for it: its version is this stage's Rust.
FROM dhi.io/rust:1.101.0-debian13-dev@sha256:85605c9b663965d71e4309ac4c31ff84363f3c1f10d6f939cc5757c86692db5d AS library
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
ARG PG_MAJOR
WORKDIR /src
COPY initdb-shim/ ./
RUN cargo fetch --locked
COPY build/check-library.sh /usr/local/bin/check-library
RUN --network=none export PG_MAJOR; \
    cargo fmt --check; \
    cargo clippy --locked --all-targets; \
    cargo test --locked; \
    cargo build --release --locked; \
    install -D -m 0755 target/release/libdivbast_initdb.so /out/usr/lib/divbast-postgres/divbast-initdb.so; \
    check-library /out/usr/lib/divbast-postgres/divbast-initdb.so; \
    cargo tree --locked --edges normal --no-dedupe --prefix none --format '{p}' | sort -u >/tmp/linked; \
    sed -n 's|^\([^ ]*\) v\([^ ]*\)$|{"type": "library", "name": "\1", "version": "\2", "purl": "pkg:cargo/\1@\2"}|p' /tmp/linked >/tmp/crates; \
    linked=$(($(wc -l </tmp/linked) - 1)); \
    listed=$(wc -l </tmp/crates); \
    if ((linked < 1 || listed != linked)); then \
        echo "ERROR: the SBOM would list ${listed} of the ${linked} crates linked into the library:" >&2; \
        cat /tmp/linked >&2; \
        exit 1; \
    fi; \
    install -d /out/usr/local/share/divbast; \
    printf '{"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, "components": [\n%s\n]}\n' \
        "$(sed '$!s/$/,/' /tmp/crates)" >/out/usr/local/share/divbast/sbom.cdx.json; \
    cat /out/usr/local/share/divbast/sbom.cdx.json

# Every ELF file the image adds to the runtime, the contrib extensions'
# libraries among them, traced by the runtime's own loader in a chroot of
# the image's tree, finds every library it needs, so a missing one fails
# the build and not a user's query, as does a trace that found no file to
# check; no file in the tree is setuid or setgid; and initdb still calls the
# functions divbast-initdb.so stands in for. The image takes /out from here, so
# nothing ships unchecked. The two folders for volumes are empty, and
# belong to the image's user, from which a new named volume takes its
# owner.
FROM prune AS libcheck
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
ARG PG_MAJOR
COPY --from=runtime / /check/
COPY --from=locale /out/ /out/
COPY --from=library /out/ /out/
COPY build/check-imports.sh /usr/local/bin/check-imports
RUN bin="/check/usr/lib/postgresql/${PG_MAJOR}/bin"; \
    cp -a /out/. /check/; \
    check-imports "${bin}/initdb"; \
    cp /usr/bin/env /check/tmp/env; \
    interp=$(readelf -lW "${bin}/postgres" | sed -n 's/.*Requesting program interpreter: \(.*\)\]$/\1/p'); \
    printf '\177ELF' >/tmp/elf; \
    files=0; \
    : >/tmp/missing; \
    find /out -type f -printf '%P\0' >/tmp/added; \
    while IFS= read -r -d '' f; do \
        cmp -s -n 4 "/check/${f}" /tmp/elf || continue; \
        dynamic=$(readelf -d "/check/${f}" 2>/dev/null || true); \
        [[ "${dynamic}" == *"(NEEDED)"* ]] || continue; \
        files=$((files + 1)); \
        if ! chroot /check /tmp/env LD_TRACE_LOADED_OBJECTS=1 "${interp}" "/${f}" >/tmp/list 2>&1; then \
            echo "/${f}: the loader failed on it" >>/tmp/missing; \
            sed "s|^|/${f}: |" /tmp/list >>/tmp/missing; \
        fi; \
        grep 'not found' /tmp/list | sed "s|^|/${f}: |" >>/tmp/missing || true; \
    done </tmp/added; \
    if [[ -s /tmp/missing ]]; then \
        sort -u /tmp/missing >&2; \
        echo "ERROR: these files need libraries the image does not ship" >&2; \
        exit 1; \
    fi; \
    if ((files == 0)); then \
        echo "ERROR: no ELF file that names a library was found, so nothing was checked" >&2; \
        exit 1; \
    fi; \
    echo "${files} ELF files find every library they need"; \
    find /check -xdev ! -type l -perm /6000 -printf '/%P\n' >/tmp/setid; \
    if [[ -s /tmp/setid ]]; then \
        sed 's/^/ERROR: setuid or setgid: /' /tmp/setid >&2; \
        exit 1; \
    fi; \
    rm -rf /check /tmp/added /tmp/elf /tmp/list /tmp/missing /tmp/setid; \
    install -d -m 0700 /volumes/postgresql /volumes/postgresql-wal

# divbast-postgres, the image's own command, from this repository's Go
# code, static. The root module takes one package from divbast/ci,
# supervise: go.mod replaces divbast/ci with .ci, so the build needs ci's
# go.mod and that package there, and nothing else of ci. The acceptance
# suite is the test module's, which the build never reads.
FROM toolchain AS launcher
ARG PG_MAJOR
WORKDIR /src
COPY go.mod ./
# divbast-ci is the named build context ci's builds pass, which hadolint cannot know
# hadolint ignore=DL3022
COPY --from=divbast-ci go.mod .ci/go.mod
# hadolint ignore=DL3022
COPY --from=divbast-ci supervise/ .ci/supervise/
COPY cmd/divbast-postgres/ cmd/divbast-postgres/
COPY internal/ internal/
RUN CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local \
    go build -trimpath -ldflags="-s -w -X main.major=${PG_MAJOR}" -o /out/divbast-postgres ./cmd/divbast-postgres

FROM runtime
ARG PG_MAJOR

# Root-owned, and never written. The packages come from the stage that
# checked them, with their entries in /var/lib/dpkg/status.d.
COPY --from=libcheck /out /
COPY --from=launcher /out/divbast-postgres /usr/local/bin/divbast-postgres
# Turns OpenSSL's legacy provider on, which pgcrypto's older ciphers need.
# Only where OPENSSL_CONF names it: it lets outdated ciphers into TLS too
COPY openssl-legacy.cnf /usr/share/divbast-postgres/openssl-legacy.cnf
COPY --from=libcheck --chown=65532:65532 /volumes/ /var/lib/

# PostgreSQL's own programs are on PATH, and find the server's socket in
# /tmp, the one place it can be with a read-only root
ENV PATH=/usr/lib/postgresql/${PG_MAJOR}/bin:/usr/local/bin:/usr/bin \
    LANG=C.UTF-8 \
    PGHOST=/tmp \
    PGDATA=/var/lib/postgresql/${PG_MAJOR}/docker

# The licences of what the image ships beyond its base, by SPDX id: this
# repository's and divbast/ci's supervise's (BSD-2-Clause), with the Go and
# Rust standard libraries and the crates the two binaries are built from;
# and each added package's, as its own copyright file gives them for the
# programs, libraries and data it ships. Terms of its packaging, tests and
# build scripts are not among them. Terms with no SPDX id are left out:
# libselinux1's, whose file says public domain, libxslt1.1's, whose file
# names no licence, and notices for single source files in the krb5
# libraries, libldap2, libsasl2-2 and libgcrypt20.
# Which file carries which licence is in /usr/share/doc/<package>/copyright.
# The SBOM label is what ci's scan reads.
LABEL org.opencontainers.image.source="https://github.com/divbast/postgres-oci-image" \
    org.opencontainers.image.url="https://github.com/divbast/postgres-oci-image" \
    org.opencontainers.image.title="postgres" \
    org.opencontainers.image.description="PostgreSQL, from Docker Hardened Images' packages, with no shell" \
    org.opencontainers.image.licenses="BSD-2-Clause AND PostgreSQL AND 0BSD AND Apache-2.0 AND BSD-3-Clause AND BSD-3-Clause-Attribution AND BSD-4-Clause-UC AND GPL-2.0-only AND GPL-2.0-or-later AND GPL-3.0-or-later AND ISC AND LGPL-2.0-or-later AND LGPL-2.1-only AND LGPL-2.1-or-later AND MIT AND OLDAP-2.8 AND Sleepycat AND X11-distribute-modifications-variant AND Zlib AND (BSD-3-Clause OR GPL-1.0-or-later) AND (BSD-3-Clause OR GPL-2.0-only) AND (BSD-3-Clause WITH PCRE2-exception) AND (GPL-3.0-or-later WITH GCC-exception-3.1) AND (MIT OR Apache-2.0)" \
    io.github.divbast.scan.sboms="/usr/local/share/divbast/sbom.cdx.json"

EXPOSE 5432
# Exec form: the shell form would need /bin/sh, which the image does not
# have. health runs pg_isready within its own 8 s, under the 10 s timeout.
# It passes once the server takes connections: after a kill, not before the
# server has gone through its write-ahead log. The slowest first start
# measured took 43 s, on a tenth of a CPU under emulation, so the start
# period is 60 s: CLAUDE.md has the numbers. Podman reads no HEALTHCHECK from
# an image published as an OCI index: its users pass the same array as
# --health-cmd.
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --retries=3 \
    CMD ["/usr/local/bin/divbast-postgres", "health"]
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/divbast-postgres", "serve"]
