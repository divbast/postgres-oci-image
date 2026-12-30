// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Package firststart makes the database of a new volume: it runs initdb,
// then a server of its own, which no client can reach, to make the first
// database and apply the operator's init files. All it can refuse, it
// refuses before anything is made. What it leaves unfinished keeps the
// volume's marker, and it deletes nothing outside its folder in /tmp.
package firststart

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/divbast/ci/supervise"
	"github.com/divbast/postgres-oci-image/internal/program"
	"github.com/divbast/postgres-oci-image/internal/settings"
	"github.com/divbast/postgres-oci-image/internal/volume"
)

const (
	// library stands in for the shell under initdb.
	library = "/usr/lib/divbast-postgres/divbast-initdb.so"
	// refused is in each line the library writes about a program that did
	// not run. initdb hides that, and exits 0 with a database whose
	// settings are the smallest there are.
	refused = "divbast-initdb: refused:"
	// work is the first start's own folder: its server's socket, the two
	// files with the password, and the pipes the archives go through. The
	// health check looks for the server in /tmp itself, so it does not pass
	// before the first start is done.
	work = "/tmp/first-start"
	port = "5432"
	// madeByInitdb is the database every new cluster has, beside its two
	// templates.
	madeByInitdb = "postgres"
	// every is how often a wait for one of PostgreSQL's programs looks.
	every = 50 * time.Millisecond
)

// start is one first start.
type start struct {
	settings.Settings
	server  []string // the server's command line
	environ []string // PID 1's environment
	files   []string // the init files, in order
}

// RemoveWork removes the first start's own folder. A container that was
// killed in its first start leaves it, with the password in it, where /tmp
// outlives the container.
func RemoveWork() error { return os.RemoveAll(work) }

// Run makes the database s asks for on v, and leaves it ready for server,
// the server's command line. environ is PID 1's environment. Once ctx ends,
// Run ends the program that is running and returns an error.
func Run(ctx context.Context, s *settings.Settings, v *volume.Volume, server, environ []string) error {
	files, err := initFiles(ctx, initFolder, os.Stderr)
	if err != nil {
		return err
	}
	if err := os.Mkdir(work, 0o700); err != nil {
		return err
	}
	defer func() { _ = RemoveWork() }()
	f := &start{Settings: *s, server: server, environ: environ, files: files}
	if err := f.checkCommand(ctx); err != nil {
		return err
	}

	if err := v.NewFolder(s.Data); err != nil {
		return err
	}
	if err := v.Mark(s.Data, s.WALDir); err != nil {
		return err
	}
	if err := f.initdb(ctx); err != nil {
		// It has removed what it made, most often
		return errors.Join(err, v.UnmarkEmpty(s.Data))
	}
	if err := v.LockData(s.Data); err != nil {
		return err
	}
	if err := allowNetwork(s.Data); err != nil {
		return err
	}
	// Once more, now with the settings file initdb wrote: no init file may
	// run on another database
	if err := program.CheckDataDirectory(ctx, server, environ, s.Data); err != nil {
		return err
	}
	if err := f.fill(ctx); err != nil {
		return err
	}
	return v.Unmark(s.Data)
}

// say writes a line of PID 1's own to the log.
func say(log io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(log, "divbast-postgres: "+format+"\n", args...)
}

// checkCommand has the server read the container's command, and refuses a
// wrong one while there is nothing to clean up. The server wants a data
// directory for that, so it gets one that holds empty settings files.
func (f *start) checkCommand(ctx context.Context) error {
	scratch := filepath.Join(work, "data")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		return err
	}
	for _, name := range []string{"postgresql.conf", "postgresql.auto.conf"} {
		if err := writeNew(filepath.Join(scratch, name), ""); err != nil {
			return err
		}
	}
	return program.CheckDataDirectory(ctx, f.server, f.environ, scratch)
}

// writeNew writes text to the file name, which must not be there yet, and
// which only this user can read.
func writeNew(name, text string) error {
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a file in the first start's own folder
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	return errors.Join(err, file.Close())
}

// bin is the path of one of PostgreSQL's programs, beside the server.
func (f *start) bin(name string) string {
	return filepath.Join(filepath.Dir(f.server[0]), name)
}

// initdb makes the database's files.
func (f *start) initdb(ctx context.Context) error {
	password := filepath.Join(work, "password")
	defer func() { _ = os.Remove(password) }()
	if err := writeNew(password, f.Password+"\n"); err != nil {
		return err
	}
	argv := []string{
		f.bin("initdb"), "--username=" + f.User, "--pwfile=" + password,
		"--auth-local=scram-sha-256", "--auth-host=scram-sha-256", "--no-instructions",
	}
	if !settings.Locale(f.InitdbArgs) {
		// PostgreSQL's own, so that the order of text does not change with
		// a new glibc or ICU, which would break indexes unseen
		argv = append(argv, "--locale-provider=builtin", "--locale=C.UTF-8")
	}
	if f.WALDir != "" {
		argv = append(argv, "--waldir="+f.WALDir)
	}
	// The operator's own come after the image's, so that they win, and the
	// folder after those: it is the one that is locked and marked
	argv = append(argv, f.InitdbArgs...)
	argv = append(argv, "--pgdata="+f.Data)

	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	p, err := supervise.Start(argv, append(program.Env(f.environ), "LD_PRELOAD="+library), os.Stdout, w)
	err = errors.Join(err, w.Close())
	if err != nil {
		return err
	}
	// initdb removes what it has made when it ends on a SIGINT
	stop := func() { p.Signal(syscall.SIGINT) }
	defer context.AfterFunc(ctx, stop)()
	bad := relay(os.Stderr, r, stop)
	code := p.Status().ExitStatus()
	switch _, err := os.Stat(filepath.Join(f.Data, "PG_VERSION")); {
	case bad:
		return errors.New("initdb could not run a program it needs, which the line with " + refused + " names. " +
			"If POSTGRES_INITDB_ARGS gives a setting a value with a space, a comma or a quote in it, take it out, " +
			"and put that setting in postgresql.conf after the first start, or on the container's command line")
	case code != 0:
		return fmt.Errorf("initdb made no database: it ended with status %d", code)
	case err != nil:
		return fmt.Errorf("initdb made no database, though it ended well: take out of POSTGRES_INITDB_ARGS what has it do something else: %w", err)
	}
	return nil
}

// secret is where initdb's own server writes the password when the
// operator has it log statements or parse trees: in the one statement that
// sets it, up to the line's end.
var secret = regexp.MustCompile(`(WITH PASSWORD |:arg ").*`)

// relay passes on to log what initdb says, without the password, by the
// line, until it and all it has started have ended. It reports whether the
// library refused a command line, and calls tell at the first.
func relay(log io.Writer, said io.Reader, tell func()) bool {
	told := false
	lines := bufio.NewReader(said)
	for {
		line, err := lines.ReadString('\n')
		// Anywhere in the line: initdb can have begun it
		if !told && strings.Contains(line, refused) {
			told = true
			tell()
		}
		_, _ = io.WriteString(log, secret.ReplaceAllString(line, "${1}***"))
		if err != nil {
			return told
		}
	}
}

// allowNetwork has the database in pgdata take connections from the
// network, with a password. initdb allows them from this container alone.
func allowNetwork(pgdata string) error {
	hba, err := os.OpenFile(filepath.Join(pgdata, "pg_hba.conf"), os.O_WRONLY|os.O_APPEND, 0) //nolint:gosec // G304: a file of the database's
	if err != nil {
		return err
	}
	_, err = hba.WriteString("\nhost all all all scram-sha-256\n")
	return errors.Join(err, hba.Sync(), hba.Close())
}

// fill runs a server on the new database that listens on a socket in work
// alone, and has it make the first database and apply the init files.
func (f *start) fill(ctx context.Context) error {
	// The password is any connection's, and both characters mean something
	// in this file
	escaped := strings.NewReplacer(`\`, `\\`, `:`, `\:`).Replace(f.Password)
	if err := writeNew(filepath.Join(work, "pgpass"), "*:*:*:*:"+escaped+"\n"); err != nil {
		return err
	}
	p, err := supervise.Start(slices.Concat(f.server, []string{
		"-c", "listen_addresses=", "-c", "port=" + port, "-c", "unix_socket_directories=" + work,
		// An init file can hold a password. The log gets no statement, and
		// of one that fails the message alone. Last, since the command may
		// have the server log every statement
		"-c", "log_statement=none", "-c", "log_min_duration_statement=-1",
		"-c", "log_min_duration_sample=-1", "-c", "log_transaction_sample_rate=0",
		"-c", "log_min_error_statement=panic", "-c", "log_error_verbosity=terse",
	}), program.Env(f.environ), os.Stdout, os.Stderr)
	if err != nil {
		return err
	}
	err = f.ready(ctx, p)
	if err == nil {
		err = f.apply(ctx)
	}
	// The fast shutdown. It reaches the server's first process alone, since
	// each of the others has left its process group
	p.Signal(syscall.SIGINT)
	if code := p.Status().ExitStatus(); err == nil && code != 0 {
		err = fmt.Errorf("the first start's server ended with status %d", code)
	}
	return err
}

// ready waits until server takes connections. It returns an error when the
// server ends first.
func (f *start) ready(ctx context.Context, server *supervise.Process) error {
	look := time.NewTicker(every)
	defer look.Stop()
	for {
		// f.Database is not made yet
		p, err := f.client(madeByInitdb, "pg_isready", "--quiet")
		if err != nil {
			return err
		}
		switch code := program.Wait(ctx, p); code {
		case 0:
			return nil
		case 1, 2: // it is starting, or does not answer yet
		default:
			return fmt.Errorf("pg_isready ended with status %d", code)
		}
		select {
		case <-server.Done():
			return fmt.Errorf("the first start's server did not start: it ended with status %d", server.Status().ExitStatus())
		case <-look.C:
		}
	}
}

// client starts the client program name on database, with the first start's
// server to talk to, and args.
func (f *start) client(database, name string, args ...string) (*supervise.Process, error) {
	argv := append([]string{f.bin(name), "--host=" + work, "--port=" + port}, args...)
	env := append(program.ClientEnv(f.environ, f.User, database), "PGPASSFILE="+filepath.Join(work, "pgpass"))
	return supervise.Start(argv, env, os.Stdout, os.Stderr)
}

// apply makes the first database, and applies the init files to it.
func (f *start) apply(ctx context.Context) error {
	if f.Database != madeByInitdb && f.Database != "template1" {
		p, err := f.client(madeByInitdb, "createdb", "--no-password", "--", f.Database)
		if err != nil {
			return err
		}
		if code := program.Wait(ctx, p); code != 0 {
			return fmt.Errorf("createdb could not make the database %q: it ended with status %d", f.Database, code)
		}
	}
	for _, file := range f.files {
		say(os.Stderr, "applying %s", file)
		run := f.script
		if strings.HasSuffix(file, zippedSuffix) {
			run = f.archive
		}
		if err := run(ctx, file); err != nil {
			return fmt.Errorf("%s was not applied to its end: %w", file, err)
		}
	}
	return nil
}

// psql starts psql on the SQL in file. Its messages leave out the text of
// the statement that failed, which can hold a password.
func (f *start) psql(file string) (*supervise.Process, error) {
	return f.client(f.Database, "psql", "--no-psqlrc", "--no-password", "--set=ON_ERROR_STOP=1", "--set=VERBOSITY=terse", "--file="+file)
}

// script applies the SQL in file.
func (f *start) script(ctx context.Context, file string) error {
	p, err := f.psql(file)
	if err != nil {
		return err
	}
	return applied(program.Wait(ctx, p))
}

// applied is what psql's exit status code means.
func applied(code int) error {
	if code != 0 {
		return fmt.Errorf("psql ended with status %d", code)
	}
	return nil
}

// archive applies the SQL gzip has packed in file, through a pipe of the
// same name, which psql's messages then show. What it unpacks to is
// nowhere in full, since /tmp is small.
func (f *start) archive(ctx context.Context, file string) error {
	pipe := filepath.Join(work, filepath.Base(file))
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		return fmt.Errorf("making a pipe at %s: %w", pipe, err)
	}
	defer func() { _ = os.Remove(pipe) }()
	p, err := f.psql(pipe)
	if err != nil {
		return err
	}
	kill := func() { p.Signal(syscall.SIGKILL) }
	defer context.AfterFunc(ctx, kill)()
	w, err := openPipe(pipe, p)
	if err != nil {
		kill()
		p.Status()
		return err
	}
	if w != nil {
		// psql ends the reading where a script tells it to, and when a
		// statement fails, which its status says
		if err = unzip(ctx, w, file); errors.Is(err, syscall.EPIPE) {
			err = nil
		}
		if err != nil {
			// Before the pipe's end, which psql would take for the script's
			kill()
		}
		_ = w.Close()
	}
	code := p.Status().ExitStatus()
	if err != nil {
		return err
	}
	return applied(code)
}

// openPipe opens pipe for writing once reader has it open for reading, and
// returns nil when reader ends without that. An open that waits would wait
// forever then.
func openPipe(pipe string, reader *supervise.Process) (*os.File, error) {
	look := time.NewTicker(every)
	defer look.Stop()
	for {
		w, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: a pipe in the first start's own folder
		if !errors.Is(err, syscall.ENXIO) {
			return w, err
		}
		select {
		case <-reader.Done():
			return nil, nil
		case <-look.C:
		}
	}
}
