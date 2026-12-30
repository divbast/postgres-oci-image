// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/divbast/ci/supervise"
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

// serve is the serve command: the checks of the volume, then the server,
// with words as its arguments, until SIGTERM or SIGINT. It returns the exit
// code.
func serve(words []string) int {
	// Before all else, and never given back, so that a stop is seen at
	// every step, and a reload never ends PID 1
	ctx, _ := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	reloads := make(chan os.Signal, 1)
	signal.Notify(reloads, syscall.SIGHUP)

	pgdata := os.Getenv("PGDATA")
	if err := prepare(pgdata); err != nil {
		fmt.Fprintln(os.Stderr, "divbast-postgres:", err)
		return 1
	}
	if ctx.Err() != nil {
		return 0
	}
	// Only now: a lock file left by another container names no server of
	// this one
	go passReloads(reloads, pgdata)

	if len(words) > 0 && words[0] == "postgres" {
		words = words[1:]
	}
	code, err := supervise.Run(ctx, &supervise.Program{
		Name: "postgres",
		Argv: slices.Concat([]string{program("postgres"), "-c", "unix_socket_directories=" + socketDir}, words),
		Env:  childEnv(os.Environ()),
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

// prepare takes the volume for this container, and leaves it ready for the
// server to start on the database in pgdata.
func prepare(pgdata string) error {
	mounts, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	err = errors.Join(volume.Mounted(volumeRoot, mounts), mounts.Close())
	if err != nil {
		return err
	}
	v, err := volume.Open(volumeRoot)
	if err != nil {
		return err
	}
	first, err := v.Check(pgdata, major)
	if err != nil {
		return err
	}
	if first {
		return fmt.Errorf("%s holds no database, and this image cannot make one yet", volumeRoot)
	}
	return volume.RemoveStaleLocks(pgdata, socketDir)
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
// file, or 0 when there is none yet.
func serverPID(pgdata string) int {
	text, err := os.ReadFile(filepath.Join(pgdata, "postmaster.pid")) //nolint:gosec // G304: the server's one lock file, on the volume
	if err != nil {
		return 0
	}
	line, _, _ := strings.Cut(string(text), "\n")
	pid, err := strconv.Atoi(line)
	if err != nil {
		return 0
	}
	return max(pid, 0)
}

// health returns an error unless the server takes connections. The server
// listens on its TCP port before it makes its socket, so one that answers
// on the socket listens on both.
func health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, healthWithin)
	defer cancel()
	_, err := run(ctx, clientEnv(), program("pg_isready"), "-q", "-h", socketDir, "-p", "5432")
	return err
}

// run runs one of PostgreSQL's programs to its end, and returns what it
// wrote to stdout.
func run(ctx context.Context, env []string, argv ...string) ([]byte, error) {
	return supervise.New(nil, supervise.Options{}, nil).Exec(ctx, argv, env, nil)
}

// program is the path of one of PostgreSQL's programs.
func program(name string) string {
	return "/usr/lib/postgresql/" + major + "/bin/" + name
}

// childEnv returns environ for a program PID 1 starts: without the image's
// own settings, one of which is a password, without the library made for
// initdb alone, and without the variables more names. It is never nil,
// which supervise takes for PID 1's own environment.
func childEnv(environ []string, more ...string) []string {
	env := make([]string, 0, len(environ))
	for _, setting := range environ {
		name, _, _ := strings.Cut(setting, "=")
		if !strings.HasPrefix(name, "POSTGRES_") && name != "LD_PRELOAD" && !slices.Contains(more, name) {
			env = append(env, setting)
		}
	}
	return env
}

// clientEnv is childEnv for the client programs PID 1 runs itself, without
// the settings that would send them to another server than its own, or
// have that one refuse them.
func clientEnv() []string {
	return childEnv(os.Environ(), "PGHOSTADDR", "PGSERVICE", "PGOPTIONS")
}
