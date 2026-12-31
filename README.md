<!-- SPDX-License-Identifier: BSD-2-Clause -->
<!-- SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee> -->

# postgres-oci-image

[PostgreSQL](https://www.postgresql.org) 19 for general use, in an image
that runs at zero Linux capabilities, with no new privileges, on a read-only
root filesystem as a non-root user, with no shell in it. It takes the
official image's `POSTGRES_` variables and init files.
[What differs from the official image](#what-differs-from-the-official-image)
lists what it does not do.

**The image is not published yet.** Until it is, build it yourself: log in
with `docker login dhi.io`, since every image the build starts from is Docker
Hardened, then run `just setup` and `just build`. That makes
`localhost/postgres:dev`, which you put in place of
`ghcr.io/divbast/postgres:19` below.

## Container Features

| Property | Value |
|---|---|
| Capabilities | none (`--cap-drop ALL`) |
| Privileges | no new ones (`--security-opt no-new-privileges`), under the engine's seccomp filter |
| Root filesystem | read-only |
| User | uid/gid 65532 (`nonroot`), and no other |
| Port | 5432 |
| tmpfs required | `/tmp`, which nothing can run from (`--tmpfs /tmp:size=16m,noexec,nosuid,nodev`). It holds the Unix socket, where `PGHOST` points PostgreSQL's own programs |
| Volume | `/var/lib/postgresql`, required, with the database in `/var/lib/postgresql/19/docker` |
| Processes | PID 1, `divbast-postgres`, and PostgreSQL's server under it |
| Locales | `C.UTF-8`, `en_US.UTF-8`, and ICU's |
| Shell in image | none |
| Package manager | none |
| Outbound network | none |
| Healthy | the server takes connections |

## Running

### Docker

Make a password, in a file that the image's user can read:

```bash
mkdir secrets
openssl rand -hex 24 > secrets/postgres_password
sudo chown 65532:65532 secrets/postgres_password
sudo chmod 0400 secrets/postgres_password
```

Start the container. The first time, it makes the database:

```bash
docker run -d --name postgres \
  --cap-drop ALL --read-only \
  --security-opt no-new-privileges \
  --user 65532:65532 \
  --tmpfs /tmp:size=16m,noexec,nosuid,nodev \
  --shm-size 256m --stop-timeout 120 \
  -e POSTGRES_PASSWORD_FILE=/run/secrets/postgres_password \
  -v "$PWD/secrets:/run/secrets:ro" \
  -v postgres-data:/var/lib/postgresql \
  -p 127.0.0.1:5432:5432 \
  ghcr.io/divbast/postgres:19
```

Open `psql` in it, which asks for the password:

```bash
docker exec -it postgres psql --username=postgres
```

- **The volume is required**, and the container does not start without it. A
  new named volume, as above, works as it is. A folder of the host's must
  belong to uid 65532: `sudo chown 65532:65532 <folder>`.
- **The port is published on the host's loopback alone** here. Before you
  publish it further, turn on [TLS](#encrypted-connections).
- **`--shm-size` and `--stop-timeout`** are explained under
  [Shared memory](#shared-memory) and [Stopping](#stopping).

### Compose, with a role for your application

`postgres` is a superuser: it can read every database, and every file the
server can. Give each application a role and a database of its own, which an
init file can make. Put this in `init/10-app.sql`:

```sql
DO $$ BEGIN EXECUTE format('CREATE ROLE app LOGIN PASSWORD %L', rtrim(pg_read_file('/run/secrets/app_password'), E'\r\n')); END $$;
CREATE DATABASE app OWNER app;
```

Make `secrets/app_password` as you made `secrets/postgres_password` above, and
this `compose.yaml`:

```yaml
services:
  postgres:
    image: ghcr.io/divbast/postgres:19
    user: "65532:65532"
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    tmpfs:
      - /tmp:size=16m,noexec,nosuid,nodev
    shm_size: 256m
    stop_grace_period: 2m
    environment:
      POSTGRES_PASSWORD_FILE: /run/secrets/postgres_password
    secrets:
      - postgres_password
      - app_password
    volumes:
      - postgres-data:/var/lib/postgresql
      - ./init:/docker-entrypoint-initdb.d:ro
secrets:
  postgres_password:
    file: ./secrets/postgres_password
  app_password:
    file: ./secrets/app_password
volumes:
  postgres-data:
```

An application in the same file connects to the host `postgres`, port 5432,
as `app`. To have it wait until the database is ready, give it:

```yaml
    depends_on:
      postgres:
        condition: service_healthy
```

### Podman

```bash
podman secret create postgres_password ./secrets/postgres_password
podman run -d --name postgres \
  --cap-drop ALL --read-only --read-only-tmpfs=false \
  --security-opt no-new-privileges \
  --user 65532:65532 \
  --tmpfs /tmp:size=16m,noexec,nosuid,nodev \
  --shm-size 256m --stop-timeout 120 \
  --secret postgres_password \
  -e POSTGRES_PASSWORD_FILE=/run/secrets/postgres_password \
  -v postgres-data:/var/lib/postgresql \
  -p 127.0.0.1:5432:5432 \
  --health-cmd '["/usr/local/bin/divbast-postgres","health"]' \
  --health-start-period 60s \
  ghcr.io/divbast/postgres:19
```

`--read-only-tmpfs=false`, `--health-cmd` and `--health-start-period` are
Podman's alone. Without the first, Podman adds writable folders beside the
read-only root. Without the other two, it runs no health check, since it does
not read the image's.

As a Quadlet, in `~/.config/containers/systemd/postgres.container`:

```ini
[Container]
Image=ghcr.io/divbast/postgres:19
User=65532
Group=65532
DropCapability=ALL
NoNewPrivileges=true
ReadOnly=true
ReadOnlyTmpfs=false
Tmpfs=/tmp:size=16m,noexec,nosuid,nodev
ShmSize=256m
StopTimeout=120
Secret=postgres_password
Environment=POSTGRES_PASSWORD_FILE=/run/secrets/postgres_password
Volume=postgres-data:/var/lib/postgresql
PublishPort=127.0.0.1:5432:5432
HealthCmd=["/usr/local/bin/divbast-postgres","health"]
HealthStartPeriod=60s

[Service]
TimeoutStopSec=150

[Install]
WantedBy=default.target
```

### Why the password is in a file

`POSTGRES_PASSWORD` works too, but a password in a variable stays readable
for as long as the container exists: `docker inspect` shows it, and a
superuser of the database can read it from PID 1's environment. A superuser
can read the files too, but those can go once the first start is done, since
later starts do not read them.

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
| `POSTGRES_HOST_AUTH_METHOD` | Only `scram-sha-256`, which is also the default. For any other, mount a `pg_hba.conf` of your own, as under [Encrypted connections](#encrypted-connections) |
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
  container's command line, or set it afterwards, as under
  [Settings](#settings).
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

The image has no shell, so both ways run a container of the `busybox` image.
Stop the database's container first. These lines are for the default `PGDATA`;
put your volume's name in.

- **You have restored or made a database there:** move it to a new folder, and set
  `PGDATA` to that, here `/var/lib/postgresql/19/restored`:

      docker run --rm --user 65532:65532 --volume <volume>:/v docker.io/library/busybox sh -c 'umask 077 && mkdir /v/19/restored && mv /v/19/docker/* /v/19/restored && rmdir /v/19/docker'

- **You have not:** delete the folder and the mark in the volume's root. If the
  line in the log names a second folder, for the write-ahead log, empty that
  too. Then start the container, or restore your backup first:

      docker run --rm --user 65532:65532 --volume <volume>:/v docker.io/library/busybox rm -rf /v/19/docker /v/.divbast-first-start

## What differs from the official image

- **No shell**, so `.sh` init files are refused, and what PostgreSQL runs
  through a shell does not work:

  | Does not work | Use instead |
  |---|---|
  | `pg_dumpall` | `pg_dump` for each database, and the queries in [Upgrading](#upgrading) for the roles |
  | `pg_upgrade` | the steps in [Upgrading](#upgrading) |
  | `pg_ctl start`; `pg_ctl restart` stops the container | `docker restart postgres` |
  | `pg_createsubscriber`, and `pg_rewind` on a server that was killed | a new copy, with `pg_basebackup` |
  | `\!`, `\e`, a command in backticks and `\o \|…` in `psql` | `psql` on another machine |
  | `COPY … PROGRAM`, and `\copy … program` | `COPY` from a file, or from `STDIN` |
  | `archive_command` | `archive_library`, below |
  | `restore_command` | nothing: the image cannot restore from an archive of the write-ahead log |
  | `ssl_passphrase_command` | a key with no passphrase |

- **Never set `archive_command`.** Each try fails, and the server keeps every
  file of its write-ahead log until the disk is full. PostgreSQL's own module
  needs no shell. With a volume at `/var/lib/postgresql-wal`, a folder the
  image has ready:
  `-c archive_mode=on -c archive_library=basic_archive -c basic_archive.archive_directory=/var/lib/postgresql-wal`.
- **Every connection needs a password**, over the Unix socket too, so `psql`
  run with `docker exec` asks for it. The official image lets the socket in
  without one.
- **The default locale is PostgreSQL's own `C.UTF-8`**, not `en_US.UTF-8`.
- **The user is uid 65532**, and the image runs as no other. The official
  image's is 999, or 70 on Alpine, so it cannot share a volume with this
  one.
- **No just-in-time compiler (JIT).** See [Base](#base).
- **The contrib extensions are in the image, and 46 of the 47 work.**
  `pg_stash_advice` cannot be created: it needs a file, `pg_plan_advice.so`,
  that Docker Hardened Images' package lacks. `pgcrypto` has its old
  ciphers, such as Blowfish and DES, turned on, which the official image
  leaves off.
- **`docker run <image> version` does not print the version**: words after
  the image's name are the server's own arguments. Use
  `docker exec postgres divbast-postgres version`, or, with no container,
  `docker run --rm --entrypoint divbast-postgres ghcr.io/divbast/postgres:19 version`.

## Operating

### Settings

Give the server its settings after the image's name, or as Compose's
`command`, with or without the word `postgres` in front:

```bash
docker run … ghcr.io/divbast/postgres:19 -c max_connections=42
```

They cannot name another data directory, and neither can a settings file: set
`PGDATA`, to a folder inside the volume.

To change a setting for good without a new container, use SQL, then have the
server read its files again:

```bash
docker exec -it postgres psql --username=postgres --command="ALTER SYSTEM SET work_mem = '8MB'"
docker kill --signal HUP postgres
```

A few settings, such as `max_connections`, need a restart instead.

### Shared memory

The processes that work on one query share memory in `/dev/shm`, and Docker
gives a container 64 MiB of it. **Raise `--shm-size` (`shm_size` in Compose)
together with `work_mem`**, or large queries fail with `could not resize
shared memory segment … No space left on device`.

This is what one join of two tables of five million rows took, with
`max_parallel_workers_per_gather=4`:

| `--shm-size` | Works with a `work_mem` of | Fails from |
|---|---|---|
| 64m | 4MB, the default | 8MB |
| 256m, as in the examples | 16MB | 32MB |
| 1g | 128MB, the most tried | – |

Several such queries at once need more. Some engines, such as OrbStack, give
far more than 64 MiB on their own, so test with `--shm-size` set.

### Stopping

A stop ends every client's session, writes what is still in memory to the
disk, and exits 0. An idle server took under 0.2 s, and one with 2 GB to
write 2.7 s, on an Apple M5 Max. A slow disk takes much longer. Docker kills
a container that is not done in 10 seconds, so the examples allow two
minutes: allow more for a large `shared_buffers`. A server that was killed
loses no committed row, but has to recover at its next start.

### Health and starting

The image's health check, `divbast-postgres health`, passes once the server
takes connections. It fails while the first start runs, so nothing that waits
for it connects too early.

A failed check counts only after 60 s, the start period. On an Apple M5 Max,
a first start with init files took 2.1 to 2.5 s, and 3.0 to 3.7 s as amd64
under emulation. With a tenth of one CPU, under emulation, it took 43 s.

**A recovery after a kill can last longer than any start period.** The server
goes through its write-ahead log first, and how much there is depends on what
was written since the last checkpoint. On the same machine a server that had
written 1.3 GB was back in 2.3 s, and one with `max_wal_size=16GB` and
2.7 GB to go through in 11 s. If the check fails while the log says
`redo in progress`, let the server finish. Do not have anything restart it,
or it starts over.

### One volume, one container

The container locks the volume and the database while it runs, and a second
one on either does not start.

**The lock does not reach everywhere.** It holds between containers on one
machine. Between machines it holds only where the file system they share
passes locks on. It does not hold on a network drive mounted with local
locks, or between containers that each run in a virtual machine of their own.
There, two servers on one database destroy it, so make sure yourself that
only one runs. Between machines, let one container finish its first start
before you start another.

### Encrypted connections

Put these in a folder, here `tls`: `server.crt`; `server.key`, with no
passphrase; and this `pg_hba.conf`, which takes connections from other hosts
only when they are encrypted:

```text
local   all all     scram-sha-256
hostssl all all all scram-sha-256
```

Keep the `local` line, which the first start needs. As root,
`chown 65532:65532 tls/*` and `chmod 0400 tls/*`: PostgreSQL refuses a key
that others can read. Then add the folder to the `docker run` line, and the
settings after the image's name:

```bash
  -v "$PWD/tls:/run/tls:ro" \
  ghcr.io/divbast/postgres:19 \
  -c ssl=on -c ssl_cert_file=/run/tls/server.crt -c ssl_key_file=/run/tls/server.key \
  -c hba_file=/run/tls/pg_hba.conf
```

A client that wants to be sure it talks to your server sets
`sslmode=verify-full` and `sslrootcert`. After you renew the certificate, send
the container a SIGHUP, as under [Settings](#settings).

### Backups

A script has no one to type a password. Put it in a password file,
`secrets/pgpass`, that holds this one line, and that belongs to uid 65532 with
mode 0400:

```text
*:*:*:postgres:<the password>
```

Then one line backs up one database to a file on the host:

```bash
docker exec -e PGPASSFILE=/run/secrets/pgpass postgres \
  pg_dump --username=postgres --format=custom app > app.dump
```

`pg_dump` leaves out the roles. [Upgrading](#upgrading) has the queries that
write them down, and the `pg_restore` line that reads such a file.

## Upgrading

A new minor version, such as 19.1, needs nothing but the new image. **A new
major version needs a new database**, and the image does not start on one of
another major. You make a new container on a new volume, and copy the roles
and the databases into it. The old database is only read, so you can go back.

The steps work from PostgreSQL 16 or newer, from the official image too. They
were run from its 18.7 to this image's 19.0. In them, the old container is
`postgres`, the database to move is `app`, and both containers have the same
first role, `postgres`. Each command asks for the password. The new container
needs room on its volume for the database twice.

1. Stop your applications, so that nothing more is written.

2. Put the old container on a network with the new one, and start that, with no
   init files:

   ```bash
   docker network create postgres-upgrade
   docker network connect postgres-upgrade postgres
   docker run -d --name postgres-new --network postgres-upgrade \
     --cap-drop ALL --read-only \
     --security-opt no-new-privileges \
     --user 65532:65532 \
     --tmpfs /tmp:size=16m,noexec,nosuid,nodev \
     --shm-size 256m --stop-timeout 120 \
     -e POSTGRES_PASSWORD_FILE=/run/secrets/postgres_password \
     -v "$PWD/secrets:/run/secrets:ro" \
     -v postgres-new-data:/var/lib/postgresql \
     ghcr.io/divbast/postgres:19
   ```

3. Write down the roles, with their passwords' hashes, their settings and who
   is a member of whom:

   ```bash
   docker exec -it postgres-new psql --host=postgres --username=postgres \
     --no-psqlrc --tuples-only --no-align --output=/var/lib/postgresql/roles.sql \
     --command="SELECT concat_ws(' ', format('CREATE ROLE %I CONNECTION LIMIT %s', rolname, rolconnlimit),
  CASE WHEN rolcanlogin THEN 'LOGIN' END, CASE WHEN rolsuper THEN 'SUPERUSER' END,
  CASE WHEN rolcreatedb THEN 'CREATEDB' END, CASE WHEN rolcreaterole THEN 'CREATEROLE' END,
  CASE WHEN rolreplication THEN 'REPLICATION' END, CASE WHEN rolbypassrls THEN 'BYPASSRLS' END,
  CASE WHEN NOT rolinherit THEN 'NOINHERIT' END, 'PASSWORD ' || quote_literal(rolpassword),
  'VALID UNTIL ' || quote_literal(rolvaliduntil)) || ';'
  FROM pg_authid WHERE left(rolname, 3) <> 'pg_' AND rolname <> current_user" \
     --command="SELECT format('ALTER ROLE %I SET %I TO %s;', rolname, name,
  CASE WHEN name IN ('search_path', 'temp_tablespaces', 'local_preload_libraries', 'session_preload_libraries')
  THEN value ELSE quote_literal(value) END)
  FROM pg_roles, unnest(rolconfig) AS line, split_part(line, '=', 1) AS name,
  substr(line, length(name) + 2) AS value" \
     --command="SELECT format('GRANT %I TO %I WITH ADMIN %s, INHERIT %s, SET %s;', r.rolname, m.rolname,
  admin_option::text, inherit_option::text, set_option::text)
  FROM pg_auth_members JOIN pg_roles AS r ON r.oid = roleid JOIN pg_roles AS m ON m.oid = member
  WHERE left(m.rolname, 3) <> 'pg_'"
   ```

   Then make them in the new database:

   ```bash
   docker exec -it postgres-new psql --username=postgres \
     --no-psqlrc --set=ON_ERROR_STOP=1 --quiet --file=/var/lib/postgresql/roles.sql
   ```

4. Copy the database. Do both commands again for each other database, with its
   name in place of `app`. `docker exec -it postgres psql --username=postgres
   --list` shows them all; leave out `template0` and `template1`, and
   `postgres` if you keep nothing in it.

   ```bash
   docker exec -it postgres-new pg_dump --host=postgres --username=postgres \
     --format=custom --file=/var/lib/postgresql/app.dump app
   docker exec -it postgres-new pg_restore --username=postgres \
     --dbname=template1 --clean --if-exists --create \
     --exit-on-error /var/lib/postgresql/app.dump
   ```

   The second command first drops a database of that name in the new
   container, so you can run it again after an error.

5. Have the new server count what is in its tables, or its first queries are
   slow:

   ```bash
   docker exec -it postgres-new vacuumdb --username=postgres --all --analyze-only
   ```

6. Delete the two files, one of which holds the passwords' hashes:

   ```bash
   docker run --rm --user 65532:65532 --volume postgres-new-data:/v \
     docker.io/library/busybox rm /v/roles.sql /v/app.dump
   ```

7. Stop and remove both containers. Start yours as before, with the new image
   and the volume `postgres-new-data`. Keep the old volume until you are sure.

What the steps leave out:

- the server's own settings, from `ALTER SYSTEM`, `postgresql.conf` and
  `pg_hba.conf`;
- tablespaces, replication slots, and comments and rights on settings
  (`GRANT SET ON PARAMETER`);
- the old passwords stored as MD5: such a role is copied, but cannot log in
  until you give it its password again;
- a database whose locale is one of glibc's that the image does not have, such
  as `de_DE.utf8`: `pg_restore` stops on it. The image has `en_US.UTF-8` and
  `C.UTF-8`.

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
