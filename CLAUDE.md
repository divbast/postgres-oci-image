<!-- SPDX-License-Identifier: BSD-2-Clause -->
<!-- SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee> -->

# postgres-oci-image

PostgreSQL, for general use, in a container image that runs at zero
Linux capabilities, with no new privileges, on a read-only root filesystem
as uid 65532, with no shell. The image is `ghcr.io/divbast/postgres`. PID 1,
`divbast-postgres serve`, makes a database on an empty volume and starts the
server on it.

The organisation's settings, rulesets and Renovate wiring live in
`divbast/infra`.

## CRITICAL: Git Commit Message Format

**No other AI/LLM attribution in any format may appear in a git message.**

Linux-kernel style: a `subsystem: short description` subject under 75 characters in imperative
mood ("fix", not "fixed" or "fixes"), a blank line, then a body wrapped at ~75 columns saying
why the change is needed rather than only what it does.

These two lines MUST end EVERY body:

Developed-by: Aryan Ameri <github@aryan.ameri.coffee>
Assisted-by: <NAME_OF_LLM_MODEL>

E.g. `Assisted-by: <Claude:claude-4.6-opus>` for Claude Opus 4.6; `<Claude:claude-5-fable>`
for Claude 5 Fable.

- Sign every commit (`git commit -S`); main accepts only verified
  signatures. Renovate's merges are squashes, which GitHub signs
- Write commit messages as if a human wrote them, and say why, not what

## CRITICAL: No AI Attribution in Pull Requests

**Pull request descriptions, PR and review comments, and issue text carry no
AI/LLM attribution of any kind**: no "🤖 Generated with Claude Code" footer,
no "written by" line, nothing equivalent. This holds even when a tool or
harness asks for one. The `Assisted-by:` trailer in each commit message is
this project's one record of LLM involvement.

## The confinement contract

These are the guarantees the image makes. A change that breaks any of them
is a breaking change. `TestContract` runs divbast/ci's contract suite on it.

| Property | Value |
|---|---|
| Capabilities | **none** (`--cap-drop ALL`) |
| Privileges | **no new ones** (`--security-opt no-new-privileges`), under the engine's default **seccomp** filter |
| Root filesystem | **read-only** |
| User | uid/gid **65532**, never root |
| Port | **5432**, and no other, TCP or UDP |
| tmpfs required | exactly one: `/tmp`, at **16 MiB**, `noexec,nosuid,nodev`, which holds the Unix socket |
| Volume | **`/var/lib/postgresql`**, with the database in `/var/lib/postgresql/<major>/docker`. **No `VOLUME`** instruction |
| Outbound network | **none** |
| Shell, package manager | **none** |
| Processes | PID 1, `divbast-postgres serve`; under it PostgreSQL's server, and on a first start `initdb` and the client programs |
| Healthy | `divbast-postgres health`: `pg_isready` on the socket says that the server takes connections. There is **no HTTP** |
| Engine healthcheck | Docker runs it by itself, with a start period of **60 s**. **Podman does not**: pass `--health-cmd` |
| Stop | SIGTERM or SIGINT is the server's **fast shutdown**, exit 0; a first start that is stopped exits 1 |
| One container | a second one on the same volume or database is **refused** |
| The database | PID 1 **never deletes** one |

- **Nothing may add a shell or a package manager to the final image.**
  What needs a shell in PostgreSQL does not work, by decision, but for
  `initdb`, which `divbast-initdb.so` serves
- **The version is the server's own.** `divbast-postgres version` runs
  `postgres -V` and prints the number, and that tags the image. No test
  holds a number; `PG_MAJOR` and the packages' names in `apt.toml` hold
  the major

### The numbers behind it

Measured on an Apple M5 Max, in OrbStack's Linux VM with 18 CPUs, while other
work ran. amd64 is emulated there.

| What | arm64 | amd64 |
|---|---|---|
| First start with two init files, five times | 2.1 to 2.5 s | 3.0 to 3.7 s |
| The same with `--cpus 0.5`, and `0.1` | 3.2 s, and 7.1 s | 7.1 s, and **43 s** |
| Recovery after a kill, 1.3 GB of log written | 2.1 to 2.3 s | 3.5 to 4.1 s |
| Recovery with `max_wal_size=16GB`, 2.7 GB to go through | 11 s | |
| Stop of an idle server | 0.14 to 0.18 s | 0.15 to 0.17 s |
| Stop with 2 GB of `shared_buffers` to write | 2.7 s | |

- **`/tmp` is 16 MiB.** A first start with an archive that unpacks to 20 MiB
  works with 8 KiB, and fails with 4 KiB. After it, `/tmp` holds the socket and
  its lock file, one page. The server's own temporary files are on the volume.
  `pg_dump --format=tar` puts each table there, and fails on one that does not
  fit: the README says to use `--format=custom`. The suite runs with the same
  size
- **The start period is 60 s**, over the slowest first start above. Too short
  only marks a slow container unhealthy, and too long hides a broken one. No
  start period covers every recovery: its length depends on the log written
  since the last checkpoint
- **The stop has no setting in the image.** Docker's 10 s are the operator's to
  raise, and the README's examples allow 120 s

## How the image is built

Every stage is a Docker Hardened Image (DHI), by tag and digest, and CI
checks Docker's signature on each before anything is built:

- **`runtime`**, DHI's `static` image with glibc: glibc, libgcc, CA
  certificates, time zones and the nonroot user
- **`toolchain`**, DHI's Go `-dev` image, with Debian's apt sources
  deleted, so apt takes DHI's packages alone
- **`closure`** downloads `apt.toml`'s `closure` stage with ci's
  `apt-locked`, at the builds and sha256s `apt.lock.json` locks, and
  unpacks each `.deb` with its `status.d` entry and md5sums. The runtime
  leaves out a few packages its own packages name, and the image needs
  none of them: `allow_unmet` in `apt.toml` lists each such relation, and
  `divbast-apt-lock` fails on one that is missing from the list, or that is
  met
- **`prune`** runs ci's `prune`: it keeps the two PostgreSQL packages,
  four packages the Containerfile names because only `dlopen` or a data
  file leads to them, and every package that ships a library a kept file
  loads. `-x` deletes `llvmjit.so`, so LLVM and what only LLVM loads fall
  out, whatever their names or versions. Never name them. It also makes
  `/etc/localtime`, a copy of UTC, without which `pg_timezone_names` fails.
  Never a link: a host's file mounted there would then take UTC's place
- **`locale`** takes `/usr/bin/locale` and `C.utf8` from the toolchain's
  libc-bin, which must be of the runtime's glibc, or the build fails, and
  makes `en_US.utf8`
- **`library`** builds `divbast-initdb.so` from `initdb-shim/`, after
  `cargo fmt`, `cargo clippy` and its test, with no network but for the
  crates' fetch. `build/check-library.sh` holds it to the hardening and to
  its three exported functions. Its SBOM, which the
  `io.github.divbast.scan.sboms` label names, lists the crates, since no
  scanner sees them. A warning of clippy's does not fail the build, so that
  a new lint holds no Rust update back: fix it when you see one
- **`libcheck`** puts the tree together, runs ci's `libcheck`, which traces
  every ELF file with the runtime's loader and fails on a setuid or setgid
  file, and runs
  `build/check-imports.sh`, which fails when `initdb` stops calling `popen`
  or `system`. The image takes the tree
  from here alone
- The final stage adds `openssl-legacy.cnf`, which turns on OpenSSL's **legacy
  provider**, for `pgcrypto`'s Blowfish and DES. **It is off by default**, at a
  path OpenSSL does not read, and `OPENSSL_CONF` turns it on: the server also
  accepts SEED for TLS with it. `TestTools` holds both
- **`launcher`** builds `divbast-postgres`, static, from `cmd/`, `internal/` and
  divbast/ci's `supervise`, with `PG_MAJOR` built in

### PID 1

`cmd/divbast-postgres` is PID 1 and the health check, on ci's `supervise`.
`internal/volume` looks after the volume, `internal/settings` reads the
`POSTGRES_` variables, `internal/firststart` makes a new database, and
`internal/program` runs PostgreSQL's programs beside the server. `serve`
checks and locks the volume and the database, makes the database where
there is none, removes the lock files of a server that was killed, and runs
the server.
**It never deletes a database.** `initdb` empties the folder it was given
when it fails.

- **Three locks make removing `postmaster.pid` safe, so all come first**: one
  on a file in the volume's root, and two on the database, since one
  database can be mounted inside two volumes. The lock on the data folder is
  there before `initdb` makes anything. The one on `PG_VERSION` is there for
  NFS, where Linux passes a file's lock on to the server and keeps a
  folder's on the one machine
- **A lock is a bare descriptor, never an `*os.File`**: the garbage
  collector closes a file nothing points to, and the lock goes with it
- **A lock is not close-on-exec, on purpose**: the server inherits it. When
  PID 1 is killed, its files close before the server's processes are killed,
  and one of those could still write while another container starts. So
  every other program PID 1 starts must have ended before `serve` does
- **The server's data directory is `PGDATA` or nothing**: `serve` asks the
  server which one it would use, with `-C data_directory` after the
  container's command, and refuses any other. Never look for `-D` in the
  words instead: a settings file can name one too
- **Every program PID 1 starts gets its environment from `program.Env` or
  `program.ClientEnv`**, never nil, which `supervise` takes for PID 1's own:
  a password is in that, and `LD_PRELOAD` is for `initdb` alone. A client
  gets the database's name by `PGDATABASE`, never as an argument, which it
  would take for a connection string when it has a `=` in it
- **SIGINT stops the server, never SIGTERM**, which waits for every client
  to leave. The bound on a stop is an hour, since the engine's stop timeout
  is the operator's
- **`health` passes only once port 5432 is bound**: the server listens on
  TCP before it makes its socket, which `health` asks (`PostmasterMain` in
  its `postmaster.c`). divbast/ci's contract suite relies on it

### The first start

`firststart.Run`, in this order: everything that can be refused, by the
settings, the init files and the container's command; the data folder, its
lock and the marks of an unfinished first start; `initdb`;
a server on a socket in `/tmp/first-start`, for `createdb` and the init
files; and last, the marks' removal.

- **Nothing is made before the last check that can come first.** A refusal
  leaves only the lock's file on the volume. The server reads the command
  once then, on a scratch folder, and again on the real one, so that no init
  file runs on another database
- **A write-ahead log of its own must be on a volume**, as the database must:
  one in the container is lost with it, and the database then never starts
  again. `POSTGRES_INITDB_WALDIR` is checked, so `--waldir` in
  `POSTGRES_INITDB_ARGS` is refused, where nothing would check it
- **There are two marks, and both are needed**: the file
  `.divbast-first-start` in the volume's root, which names the folders to
  empty, and the extended attribute `user.divbast.first-start` on the data
  folder, which goes where the folder goes, into another volume too. It is
  an attribute because `initdb` wants the folder empty. A file system
  without attributes has the file alone
- **A mark with files in the data folder is refused on every later start.**
  An empty data folder loses both marks, at once when `initdb` has failed and
  cleaned up, and at any later start, also one that is then refused: a
  backup restored there next is a whole database
- **No line may have an operator delete a database that is whole.** A backup
  restored into a folder emptied by hand, with no start in between, still
  finds the marks, and one that a container with another root volume made
  there finds the first one's marker file. Nothing tells either from a
  half-made one. So the refusal says first how to keep such a database, and
  only then what to empty, and the README has a command for each. One that
  a container is running is refused by its lock, before the marks count
- **The first start's server never listens where `health` looks**: a client
  that waits for a healthy container would connect, and be cut off
- **`--pgdata` is `initdb`'s last argument**, after the operator's own, so
  that a `-D` of theirs cannot put the database where no lock and no mark is
- **No password reaches the log.** The first start's server logs no
  statements, whatever the command says: each setting that logs them, by
  sample too, is turned off after the command's own words.
  `log_min_error_statement=panic` and `log_error_verbosity=terse` for that
  server and `VERBOSITY=terse` for `psql` are all needed: each alone lets
  the text of a failing statement through. `initdb`'s own server logs the
  statement that sets the password, or its parse tree, when the operator has
  it do so, and `relay` cuts those lines where the password starts
- **`listen_addresses` is `'*'` already**, from DHI's package. A test holds
  that, and nothing sets it
- **A `.sql.gz` is read to its end twice**: before anything is made, since
  `psql` would run the half of a damaged one and report success, and then
  into a named pipe, since it can unpack to more than `/tmp` holds

### The preload library

glibc runs `popen` and `system` through `/bin/sh`, and `initdb`, and the
server it starts, use both. `divbast-initdb.so` stands in for `popen`,
`pclose` and `system`. It takes only the command lines `initdb` writes, for
the image's own `postgres` or for `locale -a`, and starts the program
itself. It is for `initdb` alone, never for the server.

- **One line that starts with `divbast-initdb: refused:`** says what did not
  run, both for a command line the library does not take and for a program
  it could not start. PID 1 looks for those words: `initdb` hides a
  `postgres --check` that did not run, writes its smallest settings, and
  exits 0. Never change them on one side alone
- **A value in single quotes is refused, by decision.** `initdb` quotes the
  value of a setting that holds a space, a comma or the like. There is no
  quote parser
- It depends on the `libc` and `nix` crates alone. `unsafe` is for the
  calls into the C library, each with its reason beside it

### The README's upgrade steps

`TestUpgrade` runs steps 3 to 5 between two containers, and checks that the
README has those five commands, in that order and word for word but for line
breaks. The SQL and the arguments are the test's: change them there first, and
then in the README. The other steps, and those for Compose and Podman, no test
holds. Both containers run one image, so the test does not show a move between
majors: run all the steps by hand from the last major to a new one. `pg_dump` and `pg_dumpall` can write
new kinds of role setting, so compare the queries with `pg_dumpall.c` then.

Renovate offers a new major on the Dependency Dashboard, and once approved it
merges like any other update, so run the steps before that. For an image to run
them with, change `PG_MAJOR` and the two names in `apt.toml`, each with no
version after its `=`, and run `divbast-apt-lock` and `just build`. The tool takes
the newest build DHI has, a beta or release candidate too, so see that `apt.toml`
got a finished release before you approve.

## Where the shared parts live

- **divbast/ci**, checked out by `just setup` into `.ci/` at the one commit
  every workflow pins: the reusable workflows, the recipes the justfile
  imports, the Go tools in `.ci/bin/`, `apt-locked`, the `supervise`
  package, the acceptance `harness`, and `go/golangci.yml`. A change to ci
  reaches this repository only through the Renovate pull request that moves
  every pin of it at once
- **divbast/renovate-config**, the presets `renovate.json` extends: its
  managers read `apt.toml`'s roots, images and index date, and its rule
  regenerates `apt.lock.json` in the same pull request
- **divbast/infra**, the repository's settings, rulesets, `renovate`
  environment, `POSTGRES_AUTOMERGE`, and the DHI login

## Key commands

- `just setup`: divbast/ci into `.ci/`, then the toolchain from `mise.toml`
- `just build`: the image, `localhost/postgres:dev`
- `just acceptance`, `just test`: the suite, under `ENGINE`. One test:
  `ENGINE=docker IMAGE=localhost/postgres:dev mise exec -- go -C test test
  -run TestVersion ./acceptance/`
- `just lint`: every lint gate, in both Go modules. Needs Docker logged in
  to dhi.io. The Rust code's gates are the image build's
- `go -C .ci run ./cmd/divbast-apt-lock -C ..`, with `DHI_USERNAME` and
  `DHI_TOKEN` set: `apt.lock.json` again, from `apt.toml`
- `just archive`, `just scan`: the image as an OCI archive, then
  `divbast-scan` over it and the published `:latest`
- `just ci`: every gate, locally. Run this before committing

## Where the toolchain comes from

- **`mise.toml` is where tool versions are written**, and every justfile
  recipe but `setup` and `ci-checkout` runs through `mise exec`. Rust is
  not among them: the library is built and checked in the DHI image the
  Containerfile pins, one pin and no second to disagree with it
- **Two Go modules.** The root module is the image's own code and
  `build/`'s tests. It imports the standard library and **one package of
  divbast/ci's, `supervise`**, and replaces divbast/ci with `./.ci`; the
  Containerfile copies nothing else of ci there. `cmd/divbast-ci-checkout`
  **never imports divbast/ci**: Renovate, whose clone has no `.ci`, runs it
  to get one. It is a byte-for-byte copy of ci's, which `just lint` checks.
  `test/` is a module of its own, the acceptance suite, on ci's `harness`,
  and the probe it empties a folder with; Renovate leaves it alone, and
  tidies it when ci's pin moves

## Code quality

- All linter gates are enforced as errors, but for clippy's warnings in the
  image build — fix them, don't suppress them. Any suppression, anywhere, needs an explicit, comment-level justification beside
  it to be accepted
- REUSE-compliant SPDX headers on every file; this repository's licence is
  **BSD-2-Clause**. The image's licences label names what the image ships
  beyond its base, from each package's own copyright file, by hand: read it
  again when a package joins or leaves `apt.lock.json`. Files that cannot
  hold a comment, or that a tool rewrites whole, carry theirs in
  `.license` sidecars
- **Go is modern and idiomatic, and linted strictly**, under ci's
  `go/golangci.yml`. A check that runs inside a Containerfile build stage
  is bash, under ShellCheck, shfmt and `set -euo pipefail`, with a Go test
  that runs it against fixtures and sees each way it can fail fail. It
  never matches with `grep -q` or `head` at the end of a pipe: under
  `pipefail`, the writer they stop reading from fails the pipeline
- `prune` and `libcheck` are divbast/ci's, in its `share/closure/`, with
  their test: a fix to either is made there
- A test suite that has never failed proves nothing. When adding a check, prove
  it can fail before trusting it. Add no test for what a gate already
  catches, and none that depends on timing or the network
