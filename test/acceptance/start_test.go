// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package acceptance

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/divbast/ci/harness"
)

const (
	// volumeRoot is where the image wants its volume.
	volumeRoot = "/var/lib/postgresql"
	// preload is the library that stands in for the shell under initdb.
	preload = "/usr/lib/divbast-postgres/divbast-initdb.so"
	// tmpfsSize is /tmp's size, as every example in the README has it.
	tmpfsSize = "16m"
	// within bounds each wait for something that takes a few seconds on an
	// idle machine, such as a first start.
	within = 5 * time.Minute
	// every is how often a wait looks.
	every = 200 * time.Millisecond
	// secret is a part of the password no quoting changes, so that a log
	// that holds the password in any form holds it.
	secret = "Zq9-secret"
	// password is the first role's, with every character in it that means
	// something in SQL, in a password file or in a shell.
	password = secret + `: '\x"$HOME`
)

// onVolume is a run of the image under the contract, with volume mounted at
// target, the password a first start needs, and words as the container's
// command. An empty volume mounts none.
func onVolume(image, volume, target string, words ...string) *harness.RunSpec {
	spec := &harness.RunSpec{
		Image:   image,
		Network: "none",
		Confine: harness.Contract(tmpfsSize),
		Args:    words,
		Env:     map[string]string{"POSTGRES_PASSWORD": password},
	}
	if volume != "" {
		spec.Mounts = []harness.Mount{{Source: volume, Target: target, Volume: true}}
	}
	return spec
}

// emptyVolume makes a volume, which t's end removes.
func emptyVolume(t *testing.T, e harness.Engine) string {
	t.Helper()
	volume, err := e.Volume(t.Context(), t, "")
	if err != nil {
		t.Fatal(err)
	}
	return volume
}

// ownedVolume makes an empty volume that belongs to the image's user
// wherever it is mounted: an engine gives a new one the owner of the folder
// it is first mounted at.
func ownedVolume(t *testing.T, e harness.Engine, image string) string {
	t.Helper()
	volume := emptyVolume(t, e)
	spec := onVolume(image, volume, volumeRoot)
	spec.Entrypoint = []string{binary, "version"}
	res, err := e.Run(t.Context(), t, spec)
	if err != nil {
		t.Fatal(err)
	}
	if res.Code != 0 {
		t.Fatalf("version exited %d: %s", res.Code, res.Stderr)
	}
	return volume
}

// sharedFolder is where onShared mounts the volume its database is on.
const sharedFolder = volumeRoot + "/shared"

// onShared is a run with root as its volume, and its database on shared,
// a volume of its own inside that.
func onShared(image, root, shared string) *harness.RunSpec {
	spec := onVolume(image, root, volumeRoot)
	spec.Mounts = append(spec.Mounts, harness.Mount{Source: shared, Target: sharedFolder, Volume: true})
	spec.Env["PGDATA"] = sharedFolder + "/19/docker"
	return spec
}

// start starts spec, and does not wait for what comes of it.
func start(t *testing.T, e harness.Engine, spec *harness.RunSpec) *harness.Container {
	t.Helper()
	c, err := e.Start(t.Context(), t, spec)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// startHealthy starts spec, and returns once the image's own health check
// passes.
func startHealthy(t *testing.T, e harness.Engine, spec *harness.RunSpec) *harness.Container {
	t.Helper()
	c := start(t, e, spec)
	waitHealthy(t, c)
	return c
}

// waitHealthy returns once c's own health check passes.
func waitHealthy(t *testing.T, c *harness.Container) {
	t.Helper()
	if err := harness.Poll(t.Context(), within, every, func(ctx context.Context) error { return healthy(ctx, c) }); err != nil {
		t.Fatal(harness.WithLog(t.Context(), c, err))
	}
}

// running returns an error once c has stopped.
func running(ctx context.Context, c *harness.Container) error {
	now, err := c.Inspect(ctx)
	if err == nil && !now.State.Running {
		err = fmt.Errorf("the container stopped, with exit status %d", now.State.ExitCode)
	}
	return err
}

// healthy returns nil when c's health check passes, and an error to try
// again after while it does not and c runs.
func healthy(ctx context.Context, c *harness.Container) error {
	if err := running(ctx, c); err != nil {
		return err
	}
	res, err := c.Exec(ctx, nil, binary, "health")
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return harness.NotYet(fmt.Errorf("health exited %d: %s", res.Code, res.Stderr))
	}
	return nil
}

// login is what psql connects with. An empty Password gives none.
type login struct{ Host, User, Database, Password string }

// superuser is the first role of a first start with the defaults.
var superuser = login{Host: "/tmp", User: "postgres", Database: "postgres", Password: password}

// info is l as a connection string.
func (l login) info() string {
	quote := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	info := fmt.Sprintf("host='%s' user='%s' dbname='%s'", l.Host, quote.Replace(l.User), quote.Replace(l.Database))
	if l.Password != "" {
		info += " password='" + quote.Replace(l.Password) + "'"
	}
	return info
}

// ask runs sql in c with psql, as l, and returns what it answers.
func (l login) ask(ctx context.Context, c *harness.Container, sql string) (string, error) {
	res, err := c.Exec(ctx, nil, "psql", "-X", "-w", "-At", "-v", "ON_ERROR_STOP=1", "-c", sql, l.info())
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		return "", fmt.Errorf("psql exited %d on %q: %s", res.Code, sql, res.Stderr)
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// query is ask, which must answer.
func (l login) query(t *testing.T, c *harness.Container, sql string) string {
	t.Helper()
	answer, err := l.ask(t.Context(), c, sql)
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

// query is the superuser's query.
func query(t *testing.T, c *harness.Container, sql string) string {
	t.Helper()
	return superuser.query(t, c, sql)
}

// until waits for sql to answer want.
func until(t *testing.T, c *harness.Container, sql, want string) {
	t.Helper()
	err := harness.Poll(t.Context(), within, every, func(ctx context.Context) error {
		answer, err := superuser.ask(ctx, c, sql)
		if err == nil && answer != want {
			err = harness.NotYet(fmt.Errorf("%q answers %q, want %q", sql, answer, want))
		}
		return err
	})
	if err != nil {
		t.Fatal(harness.WithLog(t.Context(), c, err))
	}
}

// signal sends the signal name to PID 1 of c.
func signal(t *testing.T, e harness.Engine, c *harness.Container, name string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), e.Name(), "kill", "--signal", name, c.ID) //nolint:gosec // G204: the engine ENGINE names, and a container the test started
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s kill --signal %s: %v: %s", e.Name(), name, err, out)
	}
}

// exitCode waits for c to stop, and returns its exit status.
func exitCode(t *testing.T, c *harness.Container) int {
	t.Helper()
	code, err := c.WaitExit(t.Context(), within)
	if err != nil {
		t.Fatal(harness.WithLog(t.Context(), c, err))
	}
	return code
}

// TestNoVolume refuses to start where the database would be lost with the
// container, and tells an operator who mounted the volume where older
// images had it.
func TestNoVolume(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	harness.Refuses(t, e, onVolume(image, "", ""), 1, "with no volume", "mount a volume at "+volumeRoot)
	harness.Refuses(t, e, onVolume(image, emptyVolume(t, e), volumeRoot+"/data"), 1,
		"with a volume at the old path", "the volume is mounted at "+volumeRoot+"/data")
}

// TestCommand gives the server the container's command, with the word
// postgres in front or without it.
func TestCommand(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	for name, words := range map[string][]string{
		"with postgres":    {"postgres", "-c", "max_connections=42"},
		"without postgres": {"-c", "max_connections=42"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := startHealthy(t, e, onVolume(image, emptyVolume(t, e), volumeRoot, words...))
			harness.Equal(harness.NewChecks(t), "max_connections is the command's", "42", query(t, c, "SHOW max_connections"))
		})
	}
}

// TestServerEnvironment looks into the server's own environment for the
// two things PID 1 keeps from it: the image's settings, and the library
// made for initdb.
func TestServerEnvironment(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	spec := onVolume(image, emptyVolume(t, e), volumeRoot)
	spec.Env["LD_PRELOAD"] = preload
	c := startHealthy(t, e, spec)
	pid := query(t, c, "SELECT split_part(pg_read_file('postmaster.pid'), E'\\n', 1)")
	environ := query(t, c, "SELECT encode(pg_read_binary_file('/proc/"+pid+"/environ', 0, 100000), 'escape')")
	harness.Contains(t, "the server has PID 1's environment", "PGDATA=", environ)
	harness.Lacks(t, "the server has no password", "POSTGRES_", environ)
	harness.Lacks(t, "the server has no library of initdb's", "LD_PRELOAD", environ)
}

// TestReload changes a setting in its file, and sends the container the
// SIGHUP that has the server read it.
func TestReload(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	c := startHealthy(t, e, onVolume(image, emptyVolume(t, e), volumeRoot))
	query(t, c, "ALTER SYSTEM SET work_mem = '5MB'")
	harness.Equal(harness.NewChecks(t), "the file alone changes nothing", "4MB", query(t, c, "SHOW work_mem"))
	signal(t, e, c, "HUP")
	until(t, c, "SHOW work_mem", "5MB")
}

// TestStopWithIdleClient stops the container while a client that would
// never leave by itself is connected.
func TestStopWithIdleClient(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	c := startHealthy(t, e, onVolume(image, emptyVolume(t, e), volumeRoot))
	client := exec.CommandContext(t.Context(), e.Name(), //nolint:gosec // G204: the engine ENGINE names, and a container the test started
		"exec", "-i", "-e", "PGAPPNAME=idle-client", "-e", "PGPASSWORD="+password, c.ID, "psql", "-X", "-U", "postgres")
	// psql waits for a line on its stdin for as long as this is open
	stdin, err := client.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, c, "SELECT count(*) FROM pg_stat_activity WHERE application_name = 'idle-client' AND state = 'idle'", "1")
	signal(t, e, c, "TERM")
	harness.Equal(harness.NewChecks(t), "a stop with an idle client exits 0", 0, exitCode(t, c))
	_ = stdin.Close()
	_ = client.Wait() // its container is gone, so it can only fail
}

// TestStaleLockFile starts on a volume whose last container was killed, and
// whose lock file names a process ID that a thread of the new container's
// PID 1 has. PostgreSQL takes that thread for a server that still runs.
// The ID is the lowest PID 1's threads had in the first container. A Go
// program makes its first thread as it starts, so the new container has most
// likely given that ID to a thread too, but nothing makes it: where it has
// not, the test passes and shows nothing.
func TestStaleLockFile(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	volume := emptyVolume(t, e)
	c := startHealthy(t, e, onVolume(image, volume, volumeRoot))
	thread := query(t, c, "SELECT min(id::int) FROM pg_ls_dir('/proc/1/task') AS id WHERE id::int > 1")
	lock := query(t, c, "SHOW data_directory") + "/postmaster.pid"
	// The kill comes straight after: a server looks at its lock file once a
	// minute, and stops when it finds another process's ID there
	query(t, c, "COPY (SELECT "+thread+") TO '"+lock+"'")
	signal(t, e, c, "KILL")
	exitCode(t, c)

	c = startHealthy(t, e, onVolume(image, volume, volumeRoot))
	harness.Equal(harness.NewChecks(t), "the server answers", "1", query(t, c, "SELECT 1"))
}

// TestOneContainerPerVolume gives one volume to three containers. The
// second is refused while the first runs, and does it no harm; the third
// starts once the first was killed. The server itself holds the locks of
// the volume, of the database's folder and of the database, so none goes
// before its last process does.
func TestOneContainerPerVolume(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	volume := emptyVolume(t, e)
	checks := harness.NewChecks(t)
	first := startHealthy(t, e, onVolume(image, volume, volumeRoot))
	harness.Refuses(t, e, onVolume(image, volume, volumeRoot), 1, "a second container", "another container is using this volume")
	harness.Equal(checks, "the first still answers", "1", query(t, first, "SELECT 1"))
	harness.Equal(checks, "the server's processes hold all three locks", "3", query(t, first,
		"SELECT count(*) FROM pg_ls_dir('/proc/self/fdinfo') AS fd WHERE pg_read_file('/proc/self/fdinfo/' || fd, true) LIKE '%FLOCK%'"))
	signal(t, e, first, "KILL")
	exitCode(t, first)
	third := startHealthy(t, e, onVolume(image, volume, volumeRoot))
	harness.Equal(checks, "a third answers once the first was killed", "1", query(t, third, "SELECT 1"))
}

// TestOneContainerPerDatabase gives two containers a volume each, and one
// database on a third volume that both mount inside their own.
func TestOneContainerPerDatabase(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	shared := ownedVolume(t, e, image)
	first := startHealthy(t, e, onShared(image, emptyVolume(t, e), shared))
	harness.Refuses(t, e, onShared(image, emptyVolume(t, e), shared), 1, "a second container", "another container is using this database")
	harness.Equal(harness.NewChecks(t), "the first still answers", "1", query(t, first, "SELECT 1"))
}

// TestOtherDataDirectory refuses a command or a settings file that sends
// the server to another folder than PGDATA, the one PID 1 has checked and
// locked. A command PostgreSQL does not take gets PostgreSQL's own words.
func TestOtherDataDirectory(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	volume := emptyVolume(t, e)
	c := startHealthy(t, e, onVolume(image, volume, volumeRoot))
	pgdata := query(t, c, "SHOW data_directory")
	query(t, c, "COPY (SELECT $$data_directory = '"+volumeRoot+"'$$) TO '"+pgdata+"/other.conf'")
	signal(t, e, c, "TERM")
	exitCode(t, c)
	for _, r := range []struct {
		what, says string
		words      []string
	}{
		{"with -D", "set PGDATA instead", []string{"-D", volumeRoot, "-c", "config_file=" + pgdata + "/postgresql.conf"}},
		{"with a settings file", "set PGDATA instead", []string{"-c", "config_file=" + pgdata + "/other.conf"}},
		{"with a wrong word", "unrecognized configuration parameter", []string{"--no-such-setting=1"}},
	} {
		harness.Refuses(t, e, onVolume(image, volume, volumeRoot, r.words...), 1, r.what, r.says)
	}
}

// TestHealthWithNoServer runs the health check where nothing answers.
func TestHealthWithNoServer(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	spec := onVolume(image, "", "")
	spec.Entrypoint = []string{binary, "health"}
	harness.Refuses(t, e, spec, 1, "health with no server", "unhealthy: PostgreSQL does not answer")
}
