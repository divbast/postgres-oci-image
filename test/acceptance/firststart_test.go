// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package acceptance

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/divbast/ci/harness"
)

const (
	// initFolder is where the image looks for init files.
	initFolder = "/docker-entrypoint-initdb.d"
	// walFolder is the image's empty folder for a write-ahead log on a
	// volume of its own.
	walFolder = "/var/lib/postgresql-wal"
)

// withFiles adds a folder with files, by name, to spec, at target.
func withFiles(t *testing.T, spec *harness.RunSpec, target string, files map[string]string) *harness.RunSpec {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil { //nolint:gosec // G306: the container's user reads it
			t.Fatal(err)
		}
	}
	spec.Mounts = append(spec.Mounts, harness.Mount{Source: dir, Target: target, ReadOnly: true})
	return spec
}

// zipped is text as gzip packs it.
func zipped(t *testing.T, text string) string {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// probed checks two settings initdb finds by trying them out. When it
// cannot, it takes its smallest, and exits 0 all the same.
func probed(t *testing.T, c *harness.Container) {
	t.Helper()
	harness.Equal(harness.NewChecks(t), "initdb found the settings that fit", "100 128MB",
		query(t, c, "SELECT concat_ws(' ', current_setting('max_connections'), current_setting('shared_buffers'))"))
}

// TestFirstStart makes a database with nothing but a password given.
// Clients on the network and on the socket alike need that password.
func TestFirstStart(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	checks := harness.NewChecks(t)
	c := startHealthy(t, e, onVolume(image, emptyVolume(t, e), volumeRoot))
	probed(t, c)
	harness.Equal(checks, "the locale is PostgreSQL's own", "b C.UTF-8 UTF8", query(t, c,
		"SELECT concat_ws(' ', datlocprovider, datlocale, pg_encoding_to_char(encoding)) FROM pg_database WHERE datname = 'postgres'"))
	harness.Equal(checks, "the time zones have their names", "t", query(t, c, "SELECT count(*) > 300 FROM pg_timezone_names"))
	harness.Equal(checks, "the server listens on every address", "*", query(t, c, "SHOW listen_addresses"))
	harness.Equal(checks, "the network needs a password", "scram-sha-256", query(t, c,
		"SELECT string_agg(auth_method, ' ') FROM pg_hba_file_rules WHERE type = 'host' AND database = '{all}' AND address = 'all'"))
	for _, host := range []string{"/tmp", "127.0.0.1"} {
		l := superuser
		l.Host = host
		harness.Equal(checks, "the password opens "+host, "1", l.query(t, c, "SELECT 1"))
		l.Password = ""
		_, err := l.ask(t.Context(), c, "SELECT 1")
		harness.Contains(t, "nothing else opens "+host, "no password supplied", fmt.Sprint(err))
	}
	harness.LogLacks(t, c, "the log has no password", secret)
}

// TestFirstStartFromFiles takes every setting that has a file form from
// its file. The database's name is one a client would take for a whole
// connection string.
func TestFirstStartFromFiles(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	spec := withFiles(t, onVolume(image, emptyVolume(t, e), volumeRoot), "/run/settings", map[string]string{
		"password": password + "\n", "user": "my app\n", "db": "host=shop\n", "args": "--set 'work_mem=5MB'\n",
	})
	spec.Env = map[string]string{
		"POSTGRES_PASSWORD_FILE": "/run/settings/password", "POSTGRES_USER_FILE": "/run/settings/user",
		"POSTGRES_DB_FILE": "/run/settings/db", "POSTGRES_INITDB_ARGS_FILE": "/run/settings/args",
	}
	withFiles(t, spec, initFolder, map[string]string{"x.sql": "CREATE TABLE here ();"})
	c := startHealthy(t, e, spec)
	app := login{Host: "/tmp", User: "my app", Database: "host=shop", Password: password}
	harness.Equal(harness.NewChecks(t), "the role, its rights, the database, the init file's table and the setting", "my app|t|host=shop|here|5MB", app.query(t, c,
		"SELECT current_user, rolsuper, current_database(), to_regclass('here'), current_setting('work_mem') FROM pg_roles WHERE rolname = current_user"))
}

// TestInitdbArguments gives initdb each family of arguments that changes
// the commands it runs.
func TestInitdbArguments(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	const logged = "every statement logged"
	const locale = "SELECT concat_ws(' ', datlocprovider, coalesce(datlocale, datcollate)) FROM pg_database WHERE datname = 'postgres'"
	for name, a := range map[string]struct{ args, waldir, sql, want string }{
		"ICU":            {args: "--locale-provider=icu --icu-locale=en-US", sql: locale, want: "i en-US"},
		"glibc's locale": {args: "--locale=en_US.UTF-8", sql: locale, want: "c en_US.UTF-8"},
		"no checksums":   {args: "--no-data-checksums", sql: "SHOW data_checksums", want: "off"},
		"a log of its own": {
			args: "--wal-segsize=32", waldir: walFolder,
			sql:  "SELECT concat_ws(' ', current_setting('wal_segment_size'), count(*)) FROM pg_ls_dir('" + walFolder + "') AS f WHERE f = 'archive_status'",
			want: "32MB 1",
		},
		// initdb's own server then logs the statement with the password
		logged: {args: "--set log_statement=all", sql: "SHOW log_statement", want: "all"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			spec := onVolume(image, emptyVolume(t, e), volumeRoot)
			spec.Env["POSTGRES_INITDB_ARGS"] = a.args
			if a.waldir != "" {
				spec.Env["POSTGRES_INITDB_WALDIR"] = a.waldir
				spec.Mounts = append(spec.Mounts, harness.Mount{Source: emptyVolume(t, e), Target: a.waldir, Volume: true})
			}
			c := startHealthy(t, e, spec)
			harness.Equal(harness.NewChecks(t), a.args, a.want, query(t, c, a.sql))
			probed(t, c)
			harness.LogLacks(t, c, "the log has no password", secret)
			if name == logged {
				harness.LogContains(t, c, "though initdb logs the statement that sets it", "WITH PASSWORD ***")
			}
		})
	}
}

// TestAuthArgument lets an operator open the socket, by initdb's own
// argument. The health check names a role and a database that are there:
// the server would log each check as a client it refused otherwise.
func TestAuthArgument(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	spec := onVolume(image, emptyVolume(t, e), volumeRoot)
	spec.Env["POSTGRES_INITDB_ARGS"] = "--auth-local=trust"
	spec.Env["POSTGRES_USER"] = "app"
	c := startHealthy(t, e, spec)
	app := login{Host: "/tmp", User: "app", Database: "app"}
	harness.Equal(harness.NewChecks(t), "the socket asks for no password", "1", app.query(t, c, "SELECT 1"))
	harness.LogLacks(t, c, "no check was refused", "does not exist")
}

// TestSettingWithSpace gives initdb a setting it would write in quotes,
// which the library that stands in for the shell does not take. initdb
// itself exits 0 then, with a database that has the wrong settings. The
// volume is as good as new after it.
func TestSettingWithSpace(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	volume := emptyVolume(t, e)
	spec := onVolume(image, volume, volumeRoot)
	spec.Env["POSTGRES_INITDB_ARGS"] = "--set 'work_mem=5 MB'"
	harness.Refuses(t, e, spec, 1, "a setting with a space", "If POSTGRES_INITDB_ARGS gives a setting a value with a space")
	probed(t, startHealthy(t, e, onVolume(image, volume, volumeRoot)))
}

// TestFirstStartRefuses refuses what it can before it makes anything, by a
// line that says what is wrong.
func TestFirstStartRefuses(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	volume := emptyVolume(t, e)
	damaged := zipped(t, "CREATE TABLE half (); "+strings.Repeat("SELECT 1; ", 1000))
	damaged = damaged[:len(damaged)-9]
	for _, r := range []struct {
		what, says string
		env, files map[string]string
		words      []string
	}{
		{what: "no password", says: "a new database needs a password", env: map[string]string{"POSTGRES_PASSWORD": ""}},
		{what: "two passwords", says: "POSTGRES_PASSWORD and POSTGRES_PASSWORD_FILE are both set", env: map[string]string{"POSTGRES_PASSWORD_FILE": "/x"}},
		{what: "a line break", says: "a line break in it", env: map[string]string{"POSTGRES_PASSWORD": secret + "\nx"}},
		{what: "another method", says: "edit pg_hba.conf", env: map[string]string{"POSTGRES_HOST_AUTH_METHOD": "trust"}},
		{what: "a script", says: "20-x.sh cannot run", files: map[string]string{"10-a.sql": "", "20-x.sh": ""}},
		{what: "xz", says: "x.sql.xz cannot be unpacked", files: map[string]string{"x.sql.xz": ""}},
		{what: "zstd", says: "x.sql.zst cannot be unpacked", files: map[string]string{"x.sql.zst": ""}},
		{what: "a damaged archive", says: "unpacking " + initFolder + "/x.sql.gz: unexpected EOF", files: map[string]string{"x.sql.gz": damaged}},
		{what: "a wrong command", says: "unrecognized configuration parameter", words: []string{"--no-such-setting=1"}},
		{what: "another data directory", says: "set PGDATA instead", words: []string{"-c", "data_directory=" + volumeRoot}},
	} {
		spec := onVolume(image, volume, volumeRoot, r.words...)
		maps.Copy(spec.Env, r.env)
		if r.files != nil {
			withFiles(t, spec, initFolder, r.files)
		}
		harness.Refuses(t, e, spec, 1, r.what, r.says)
	}

	// Another container's server looks at what is on the volume now
	spec := onVolume(image, emptyVolume(t, e), volumeRoot)
	spec.Mounts = append(spec.Mounts, harness.Mount{Source: volume, Target: volumeRoot + "/refused", Volume: true})
	harness.Equal(harness.NewChecks(t), "the volume holds the lock's file alone", ".divbast-lock", query(t, startHealthy(t, e, spec),
		"SELECT string_agg(name, ' ') FROM pg_ls_dir('"+volumeRoot+"/refused', false, false) AS name"))
}

// TestInitFiles applies the init files in the order of their names, once.
// One of them unpacks to more than /tmp holds.
func TestInitFiles(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	filler := strings.Repeat("-- "+strings.Repeat("x", 1020)+"\n", 20<<10)
	spec := withFiles(t, onVolume(image, emptyVolume(t, e), volumeRoot), initFolder, map[string]string{
		"10-table.sql":    "CREATE TABLE step (id serial, name text); INSERT INTO step (name) VALUES ('10');",
		"20-large.sql.gz": zipped(t, filler+"INSERT INTO step (name) VALUES ('20');\n"),
		"30-last.sql":     "INSERT INTO step (name) VALUES ('30');",
		"README":          "INSERT INTO step (name) VALUES ('README');",
	})
	spec.Env["POSTGRES_DB"] = "app"
	c := startHealthy(t, e, spec)
	app := superuser
	app.Database = "app"
	const steps = "SELECT string_agg(name, ' ' ORDER BY id) FROM step"
	harness.Equal(harness.NewChecks(t), "each file is applied, in order", "10 20 30", app.query(t, c, steps))
	if err := c.Restart(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitHealthy(t, c)
	harness.Equal(harness.NewChecks(t), "and not again", "10 20 30", app.query(t, c, steps))
}

// TestInitFileReadsSecret has an init file give a role a password from a
// file of its own, which the README shows. Another role's is in the init
// file itself. The log has neither, though the command has the server log
// every statement.
func TestInitFileReadsSecret(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	const other = "Hw4-other"
	spec := withFiles(t, onVolume(image, emptyVolume(t, e), volumeRoot,
		"-c", "log_statement=all", "-c", "log_min_duration_statement=0", "-c", "log_transaction_sample_rate=1",
		"-c", "log_min_duration_sample=0", "-c", "log_statement_sample_rate=1"), "/run/secrets", map[string]string{"app_password": other + "\n"})
	withFiles(t, spec, initFolder, map[string]string{
		"app.sql":   `DO $$ BEGIN EXECUTE format('CREATE ROLE app LOGIN PASSWORD %L', rtrim(pg_read_file('/run/secrets/app_password'), E'\r\n')); END $$;`,
		"plain.sql": "CREATE ROLE plain LOGIN PASSWORD '" + other + "';",
	})
	c := startHealthy(t, e, spec)
	app := login{Host: "/tmp", User: "app", Database: "postgres", Password: other}
	harness.Equal(harness.NewChecks(t), "the role has the password", "app", app.query(t, c, "SELECT current_user"))
	harness.LogLacks(t, c, "the log does not", other)
}

// halfMade is in the refusal of a database on sharedFolder whose first start
// did not finish. A database restored or made there gets the same line, so what
// keeps that one comes before what deletes it.
const halfMade = "If you have restored or made a database in " + sharedFolder + "/19/docker since, do not empty it:"

// TestFailingInitFile leaves a database that is not whole, which no later
// start takes for one that is. The refusal names the folder to empty, and
// that is enough: an empty volume takes its place here. The statement that
// fails holds a password, and runs another that does.
func TestFailingInitFile(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	root := emptyVolume(t, e)
	spec := withFiles(t, onShared(image, root, ownedVolume(t, e, image)), initFolder, map[string]string{
		"x.sql": "DO $$ BEGIN EXECUTE 'CREATE ROLE postgres PASSWORD ''" + secret + "'''; END $$;",
	})
	c := start(t, e, spec)
	harness.Equal(harness.NewChecks(t), "a failing init file ends the start", 1, exitCode(t, c))
	harness.LogContains(t, c, "the log names the file", initFolder+"/x.sql was not applied to its end")
	harness.LogContains(t, c, "and says what is wrong", `role "postgres" already exists`)
	harness.LogLacks(t, c, "and has no password", secret)

	spec.Mounts = spec.Mounts[:2]
	harness.Refuses(t, e, spec, 1, "the next start", halfMade)
	probed(t, startHealthy(t, e, onShared(image, root, ownedVolume(t, e, image))))
}

// startSleeping starts spec with an init file that runs until the container
// ends, and returns once it runs.
func startSleeping(t *testing.T, e harness.Engine, spec *harness.RunSpec) *harness.Container {
	t.Helper()
	c := start(t, e, withFiles(t, spec, initFolder, map[string]string{"x.sql": "SELECT pg_sleep(600);"}))
	inside := superuser
	inside.Host = "/tmp/first-start"
	err := harness.Poll(t.Context(), within, every, func(ctx context.Context) error {
		if err := running(ctx, c); err != nil {
			return err
		}
		n, err := inside.ask(ctx, c, "SELECT count(*) FROM pg_stat_activity WHERE query = 'SELECT pg_sleep(600);'")
		if err == nil && n != "1" {
			err = fmt.Errorf("%s sessions sleep", n)
		}
		if err != nil {
			return harness.NotYet(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(harness.WithLog(t.Context(), c, err))
	}
	return c
}

// TestStopDuringFirstStart stops the container while an init file runs.
// It was never healthy, its exit says that it is not done, and the next
// start sees that too.
func TestStopDuringFirstStart(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	volume := emptyVolume(t, e)
	c := startSleeping(t, e, onVolume(image, volume, volumeRoot))
	res, err := c.Exec(t.Context(), nil, binary, "health")
	if err != nil {
		t.Fatal(err)
	}
	checks := harness.NewChecks(t)
	harness.Equal(checks, "the health check fails", 1, res.Code)
	signal(t, e, c, "TERM")
	harness.Equal(checks, "a stop of a first start does not exit 0", 1, exitCode(t, c))
	harness.LogContains(t, c, "and says why", "stopped before the first start was done")
	harness.Refuses(t, e, onVolume(image, volume, volumeRoot), 1, "the next start", "the first start on this volume did not finish")
}

// TestHalfMadeDatabaseElsewhere kills a container in its first start, and
// starts another on the same database with a volume of its own, where the
// first one's marker is not. The database's folder has a mark too.
func TestHalfMadeDatabaseElsewhere(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	shared := ownedVolume(t, e, image)
	c := startSleeping(t, e, onShared(image, emptyVolume(t, e), shared))
	signal(t, e, c, "KILL")
	exitCode(t, c)
	harness.Refuses(t, e, onShared(image, emptyVolume(t, e), shared), 1, "a second container", halfMade)
}

// TestRestoreAfterFailedFirstStart restores a backup into the folder of a
// first start that was killed, once that was emptied and a start has seen
// it empty. That start is refused, for want of a password, and takes the
// marks away all the same.
func TestRestoreAfterFailedFirstStart(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	root, shared := emptyVolume(t, e), ownedVolume(t, e, image)
	pgdata := sharedFolder + "/19/docker"
	c := startSleeping(t, e, onShared(image, root, shared))
	signal(t, e, c, "KILL")
	exitCode(t, c)

	// Another database's container, which can write to the folder too
	spec := onShared(image, emptyVolume(t, e), shared)
	delete(spec.Env, "PGDATA")
	spec.Probe = &harness.ProbeSpec{AppPackage: "./probe"}
	source := startHealthy(t, e, spec)
	query(t, source, "CREATE TABLE kept AS SELECT 42 AS answer")
	inSource := func(argv ...string) {
		t.Helper()
		if res, err := source.Exec(t.Context(), nil, argv...); err != nil || res.Code != 0 {
			t.Fatalf("%s: %v, exit status %d: %s", argv[0], err, res.Code, res.Stderr)
		}
	}
	inSource(harness.AppProbePath, pgdata)
	spec = onShared(image, root, shared)
	spec.Env["POSTGRES_PASSWORD"] = ""
	harness.Refuses(t, e, spec, 1, "a start on the empty folder", "a new database needs a password")
	inSource("pg_basebackup", "--no-password", "--checkpoint=fast", "--pgdata="+pgdata, "--dbname="+superuser.info())

	c = startHealthy(t, e, onShared(image, root, shared))
	harness.Equal(harness.NewChecks(t), "the restored database has its rows", "42", query(t, c, "SELECT answer FROM kept"))
}

// TestTwoFirstStarts starts two containers with a volume each and one
// empty folder for the database of both. One makes it, whole, and the other
// is refused.
func TestTwoFirstStarts(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	shared := ownedVolume(t, e, image)
	var both [2]*harness.Container
	for i := range both {
		spec := withFiles(t, onShared(image, emptyVolume(t, e), shared), initFolder, map[string]string{
			"x.sql": "CREATE TABLE whole AS SELECT 1 AS one;",
		})
		both[i] = start(t, e, spec)
	}
	var ended, runs *harness.Container
	err := harness.Poll(t.Context(), within, every, func(ctx context.Context) error {
		for i, c := range both {
			now, err := c.Inspect(ctx)
			if err != nil {
				return err
			}
			if !now.State.Running {
				ended, runs = c, both[1-i]
				return nil
			}
		}
		return harness.NotYet(errors.New("both containers run"))
	})
	if err != nil {
		t.Fatal(harness.WithLog(t.Context(), both[1], harness.WithLog(t.Context(), both[0], err)))
	}
	checks := harness.NewChecks(t)
	harness.Equal(checks, "one container is refused", 1, exitCode(t, ended))
	harness.LogContains(t, ended, "and says why", "another container is using this database, by its lock on "+sharedFolder+"/19/docker:")
	waitHealthy(t, runs)
	harness.Equal(checks, "the other's database is whole", "1", query(t, runs, "SELECT one FROM whole"))
	probed(t, runs)
}
