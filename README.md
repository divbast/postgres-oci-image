<!-- SPDX-License-Identifier: BSD-2-Clause -->
<!-- SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee> -->

# postgres-oci-image

[PostgreSQL](https://www.postgresql.org) 19 in an image that runs at zero
Linux capabilities, with no new privileges, on a read-only root filesystem
as a non-root user, with no shell in it.

**The image is not finished, and is not published.** It holds the server,
its client programs and the contrib extensions. It makes a database on an
empty volume, and runs the server on it.

## Container Features

| Property | Value |
|---|---|
| User | uid/gid 65532 (`nonroot`) |
| Port | 5432 |
| Volume | `/var/lib/postgresql`, with the database in `/var/lib/postgresql/19/docker` |
| Unix socket | in `/tmp`, where `PGHOST` points PostgreSQL's own programs |
| Locales | `C.UTF-8`, `en_US.UTF-8`, and ICU's |
| Shell in image | none |
| Package manager | none |

`/var/lib/postgresql-wal` is an empty folder for a second volume, for a
write-ahead log kept apart from the database.

## Running

- **The volume is required.** The container does not start without one at
  `/var/lib/postgresql`. The volume must belong to uid 65532.
- **A password is required** the first time: see [The first
  start](#the-first-start).
- **One database, one container.** The container locks the volume and the
  database while it runs, and a second one on either does not start. This
  holds between containers on one machine. Between machines it holds only
  where the file system they share passes locks on. It does not hold on a
  network drive mounted with local locks, or between containers that each
  run in a virtual machine of their own. There, two servers on one database
  destroy it, so make sure yourself that only one runs. Between machines,
  let one container finish its first start before you start another.
- **The command is the server's own arguments**, such as
  `-c max_connections=42`, with or without the word `postgres` in front.
  They cannot name another data directory, and neither can a settings file:
  set `PGDATA`, to a folder inside the volume.
- **To stop**, the container sends the server its fast shutdown, which ends
  every client's session, and waits for it. Give a large database a long
  stop timeout (`docker stop -t`): the engine kills a container that is not
  done in 10 seconds unless you say otherwise.
- **To reload the settings files**, send the container a SIGHUP:
  `docker kill --signal HUP <container>`.
- **The health check** passes once the server takes connections. With
  Podman, pass it yourself:
  `--health-cmd '["/usr/local/bin/divbast-postgres","health"]'`.

## The first start

On a volume with no database the container makes one, from these settings.
Later starts read `PGDATA`, and the two names, which the health check uses.

| Variable | Meaning |
|---|---|
| `POSTGRES_PASSWORD_FILE` or `POSTGRES_PASSWORD` | The first role's password. Required. It cannot hold a line break |
| `POSTGRES_USER`, `POSTGRES_USER_FILE` | The first role, a superuser. `postgres` if not set |
| `POSTGRES_DB`, `POSTGRES_DB_FILE` | The first database. The role's name if not set |
| `POSTGRES_INITDB_ARGS`, `POSTGRES_INITDB_ARGS_FILE` | More arguments for `initdb`. Single and double quotes keep spaces in a word, and nothing is expanded |
| `POSTGRES_INITDB_WALDIR` | A folder for the write-ahead log, such as `/var/lib/postgresql-wal` with a volume of its own |
| `POSTGRES_HOST_AUTH_METHOD` | Only `scram-sha-256`, which is also the default. For any other, edit `pg_hba.conf` |
| `PGDATA` | The database's folder, inside the volume |

A `_FILE` variable names a file that holds the value, and line breaks at the
file's end are left out. A variable and its `_FILE` form cannot both be set.

- **Every connection needs the password**, over the network and over the
  Unix socket alike. `--auth-local=trust` in `POSTGRES_INITDB_ARGS` opens
  the socket.
- **The default locale is PostgreSQL's own `C.UTF-8`**, so the order of text
  never changes with an update of the image. Any option about locales in
  `POSTGRES_INITDB_ARGS` replaces it, such as `--locale=en_US.UTF-8`, or
  `--locale-provider=icu --icu-locale=en-US`.
- **A setting with a space, a comma or a quote in its value** cannot be given
  in `POSTGRES_INITDB_ARGS`, and the start fails if it is. Give it on the
  container's command line, or put it in `postgresql.conf` afterwards.
- **Init files**: each `.sql` and `.sql.gz` file in
  `/docker-entrypoint-initdb.d` is applied to the first database, in the
  order of the names, as the first role. The order is by byte, so capital
  letters come before small ones: start each name with a number. The first
  error in the SQL ends the start. `.sh`, `.sql.xz` and `.sql.zst` files
  are refused, and any other is ignored. The log has the message of a
  statement that failed and never its text, since that can hold a password.
- **`\connect` to another role fails** in an init file, since the socket asks
  for that role's password. Use `SET ROLE`.
- **The health check fails until the first start is done**, so nothing that
  waits for it connects too early.
- **A first start that is stopped or fails** can leave a database that is
  not whole, and the container then
  [refuses to start](#a-first-start-that-did-not-finish). Most mistakes in
  the settings, the init files' names and the command are found before
  anything is made.

**Shell commands in an init file do not work**, since there is no shell. `\!`
and a command in backticks do nothing, **and the start does not stop**: a role
whose password comes from `` \set pw `cat /run/secrets/app_password` `` is made
with no password. `\o |…` and `\copy … program` end the start. To read a
password from a file, use the server's own function:

    DO $$ BEGIN EXECUTE format('CREATE ROLE app LOGIN PASSWORD %L', rtrim(pg_read_file('/run/secrets/app_password'), E'\r\n')); END $$;

### A first start that did not finish

The container refuses the database such a start has left, and names its
folder. It refuses a good one too, if you emptied the folder by hand and
restored a backup there before the next start, or if a container with another
volume made a database there since: it cannot tell them apart. **So do not
empty the folder if you have restored or made a database in it.**

The image has no shell, so both ways take another container. Stop the
database's container first. These lines are for the default `PGDATA`; put your
volume's name in.

- **You have restored or made a database there:** move it to a new folder, and set
  `PGDATA` to that, here `/var/lib/postgresql/19/restored`:

      docker run --rm --user 65532:65532 --volume <volume>:/v docker.io/library/busybox sh -c 'umask 077 && mkdir /v/19/restored && mv /v/19/docker/* /v/19/restored && rmdir /v/19/docker'

- **You have not:** delete the folder and the mark in the volume's root. If the
  line in the log names a second folder, for the write-ahead log, empty that
  too. Then start the container, or restore your backup first:

      docker run --rm --user 65532:65532 --volume <volume>:/v docker.io/library/busybox rm -rf /v/19/docker /v/.divbast-first-start

## Upgrading

The image does not start on a database of another major version, and never
changes one. The steps from one major to the next are not written yet.

## Base

The image is Docker Hardened Images' (DHI's) `static` image with glibc, on
Debian 13, with DHI's own packages `postgresql-19` and
`postgresql-client-19` and the libraries they load. Every stage of the
build is a DHI image, pinned by digest, and CI builds nothing until it has
checked Docker's signature on each. `apt.lock.json` names every package at
its exact build, with its sha256. `/var/lib/dpkg/status.d` lists each one,
so a scanner sees it.

The image leaves out PostgreSQL's just-in-time compiler, and LLVM with it.
PostgreSQL 19 has it turned off by default, and runs every query without
it.

`initdb` starts its programs through a shell, which this image does not
have. A small library, `divbast-initdb.so`, from `initdb-shim/`, stands in
for the shell while `initdb` runs. It starts the image's own `postgres`, and
`locale -a`, and refuses every other command.

## The pipeline

Three workflows, each a short caller of divbast/ci's reusable workflow of
the same purpose, at one pinned release of it:

- `build.yml` runs on every pull request, merge queue run, daily slot and
  button run: lint, the image built for amd64 and arm64, the acceptance
  suite against each under Docker and rootless Podman, and the scan. Its
  `required` job is the one check `main`'s ruleset requires. From the daily
  slot and the button it then calls the publish job, which fails until the
  image is ready to publish.
- `renovate.yml` runs Renovate every 6 hours, after every merge, and when
  CI finishes on one of its branches.
- `stall.yml` fails, and GitHub emails you, when a Renovate pull request is
  stuck, or Renovate has stopped running.

### Dependency updates

Renovate opens a pull request for each pin that moves. The DHI images, the
packages in `apt.toml` and the date of DHI's package index move together,
and `apt.lock.json` is worked out again in that pull request. The others
are the Rust crates in `initdb-shim/`, divbast/ci, `go.mod`'s `go` line and
the tools in `mise.toml`.

Each green update joins the merge queue of `main`, which tests it on top of
`main` and merges it, while the repository variable `POSTGRES_AUTOMERGE` is
`enabled`. Any other value stops queueing from the next run:

    gh variable set POSTGRES_AUTOMERGE --body disabled

A new major of divbast/ci and a raise of `go.mod`'s `go` line wait for
approval on the Dependency Dashboard first.

## Development

- `just setup` fetches divbast/ci into `.ci/` at the commit the workflows
  pin, then installs the pinned toolchain from `mise.toml`.
- `just build` builds the image, `localhost/postgres:dev`, without
  verifying the images it builds from; `just ci-tools &&
  .ci/bin/divbast-verify-images` does, with `DHI_USERNAME` and `DHI_TOKEN`
  set.
- `just test` builds, then runs the acceptance suite against the image,
  under `ENGINE`, docker unless it says podman.
- `just lint` runs every lint gate, and needs a running Docker daemon
  logged in to dhi.io, for `docker build --check`.
- `just archive`, then `just scan`, scans the image. The scan reads the
  published image with [skopeo](https://github.com/containers/skopeo),
  which must be on `PATH`.
- `just ci` runs every gate, the scan included. Run it before committing.

The recipes that call GitHub, pinact's and zizmor's, read a fine-grained
personal access token from `GITHUB_TOKEN`: divbast/ci's README says which,
and how to pass it.

## AI/LLM Disclosure

This project was developed with significant LLM involvement. Each git commit contains an `Assisted-by:` tag detailing the particular model/tool used.

## Licence

Copyright 2026 Aryan Ameri.

[BSD-2-Clause](LICENSES/BSD-2-Clause.txt)

This project is [REUSE](https://reuse.software/) compliant.
