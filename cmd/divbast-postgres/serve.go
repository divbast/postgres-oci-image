// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/divbast/ci/supervise"
	"github.com/divbast/postgres-oci-image/internal/firststart"
	"github.com/divbast/postgres-oci-image/internal/program"
	"github.com/divbast/postgres-oci-image/internal/settings"
	"github.com/divbast/postgres-oci-image/internal/volume"
)

const (
	// volumeRoot is where the volume must be mounted.
	volumeRoot = "/var/lib/postgresql"
	// socketDir is the one folder but the volume the server can write to.
	socketDir = "/tmp"
)

// stopWithin bounds a stop. The engine's own stop timeout, which the
// operator sets, is the real one: a large database can need minutes to
// write out what it holds in memory, and is never cut short from here.
const stopWithin = time.Hour

// healthWithin bounds health, under the HEALTHCHECK's 10 s timeout.
const healthWithin = 8 * time.Second

// errUnfinished is a stop during a first start. It is no clean stop, since
// the database asked for is not there.
var errUnfinished = errors.New("stopped before the first start was done, so there is no database to use yet")

// serve is the serve command: the checks of the volume, a new database
// where there is none, then the server, with words as its arguments, until
// SIGTERM or SIGINT. It returns the exit code.
func serve(words []string) int {
	// Before all else, and never given back, so that a stop is seen at
	// every step, and a reload never ends PID 1
	ctx, _ := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	reloads := make(chan os.Signal, 1)
	signal.Notify(reloads, syscall.SIGHUP)

	if len(words) > 0 && words[0] == "postgres" {
		words = words[1:]
	}
	server := slices.Concat([]string{binary("postgres"), "-c", "unix_socket_directories=" + socketDir}, words)
	pgdata := os.Getenv("PGDATA")
	err := prepare(ctx, server, pgdata)
	if ctx.Err() != nil && !errors.Is(err, errUnfinished) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "divbast-postgres:", err)
		return 1
	}
	// Only now: a lock file left by another container names no server of
	// this one
	go passReloads(reloads, pgdata)

	code, err := supervise.Run(ctx, &supervise.Program{
		Name: "postgres",
		Argv: server,
		Env:  program.Env(os.Environ()),
		// The fast shutdown, which ends the clients' sessions: SIGTERM
		// would wait for each client to leave
		StopSignal: syscall.SIGINT,
		StopBound:  stopWithin,
		// A server stopped before it has set up its signals ends by the
		// SIGINT itself, with nothing begun
		StopCodes: []int{128 + int(syscall.SIGINT)},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "divbast-postgres:", err)
	}
	return code
}

// prepare takes the volume and the database in pgdata for this container,
// and leaves them ready for server, the server's command line, to start.
func prepare(ctx context.Context, server []string, pgdata string) error {
	err := mounted(volume.Mounted, volumeRoot)
	if err != nil {
		return err
	}
	v, err := volume.Open(volumeRoot)
	if err != nil {
		return err
	}
	err = firststart.RemoveWork()
	if err != nil {
		return err
	}
	first, err := v.Check(pgdata, major)
	if err != nil {
		return err
	}
	if first {
		err = firstStart(ctx, v, server)
		if err != nil && ctx.Err() != nil {
			return errUnfinished
		}
	} else {
		err = takeDatabase(v, pgdata)
	}
	if err != nil {
		return err
	}
	if err := program.CheckDataDirectory(ctx, server, os.Environ(), pgdata); err != nil {
		return err
	}
	return volume.RemoveStaleLocks(pgdata, socketDir)
}

// mounted runs check, which looks for dir in the table of mounts.
func mounted(check func(dir string, mountinfo io.Reader) error, dir string) error {
	mounts, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	return errors.Join(check(dir, mounts), mounts.Close())
}

// takeDatabase takes the database in pgdata, which must be whole, for this
// container. The folder comes first: a container whose first start is still
// at work holds it, and is about to take the database.
func takeDatabase(v *volume.Volume, pgdata string) error {
	if err := v.LockFolder(pgdata); err != nil {
		return err
	}
	if err := v.CheckWhole(pgdata); err != nil {
		return err
	}
	return v.LockData(pgdata)
}

// firstStart makes the database the settings ask for on v.
func firstStart(ctx context.Context, v *volume.Volume, server []string) error {
	s, err := settings.Load(os.Getenv)
	if err != nil {
		return err
	}
	if s.WALDir != "" {
		if err := mounted(volume.WALMounted, s.WALDir); err != nil {
			return err
		}
	}
	return firststart.Run(ctx, &s, v, server, os.Environ())
}

// passReloads passes each SIGHUP PID 1 gets on to the server, which reads
// its settings files again.
func passReloads(reloads <-chan os.Signal, pgdata string) {
	for range reloads {
		if pid := serverPID(pgdata); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGHUP) // ESRCH: it has just ended
		}
	}
}

// serverPID returns the process ID of the server on pgdata, by its lock
// file, or 0 when there is none yet. PID 1 is this process, and no server.
func serverPID(pgdata string) int {
	text, err := os.ReadFile(filepath.Join(pgdata, "postmaster.pid")) //nolint:gosec // G304: the server's one lock file, on the volume
	if err != nil {
		return 0
	}
	line, _, _ := strings.Cut(string(text), "\n")
	pid, err := strconv.Atoi(line)
	if err != nil || pid <= 1 {
		return 0
	}
	return pid
}

// health returns an error unless the server takes connections. The server
// listens on its TCP port before it makes its socket, so one that answers
// on the socket listens on both.
func health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, healthWithin)
	defer cancel()
	// With no role and database of its own the server logs each check as
	// a client it refuses, where the socket asks for no password
	user, database, err := settings.Role(os.Getenv)
	if err != nil {
		// A file that is gone since the first start is no fault of the
		// server's
		user, database = settings.DefaultUser, settings.DefaultUser
	}
	p, err := supervise.Start([]string{binary("pg_isready"), "-q", "-h", socketDir, "-p", "5432"},
		program.ClientEnv(os.Environ(), user, database), nil, os.Stderr)
	if err != nil {
		return err
	}
	switch code := program.Wait(ctx, p); code {
	case 0:
		return nil
	case 1:
		return errors.New("PostgreSQL is starting, recovering or stopping, and takes no connections")
	case 2:
		return fmt.Errorf("PostgreSQL does not answer on its socket in %s", socketDir)
	default:
		return fmt.Errorf("pg_isready ended with status %d", code)
	}
}

// binary is the path of PostgreSQL's program name.
func binary(name string) string {
	return "/usr/lib/postgresql/" + major + "/bin/" + name
}
