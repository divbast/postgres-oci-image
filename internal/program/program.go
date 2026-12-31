// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Package program runs PostgreSQL's programs beside the server: with the
// environment each may see, and to their end, since a program that ran on
// could hold the database's locks for longer than the server does.
package program

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/divbast/ci/supervise"
)

// Env returns environ for a program PID 1 starts: without the image's own
// settings, one of which is a password, and without the library made for
// initdb alone. It is never nil, which supervise takes for PID 1's own
// environment.
func Env(environ []string) []string {
	return without(environ, func(name string) bool {
		return strings.HasPrefix(name, "POSTGRES_") || name == "LD_PRELOAD"
	})
}

// ClientEnv is Env for a client program, which connects to database as
// user. libpq's variables are left out, since each can send the client to
// another server or have this one refuse it. The two names are given as
// variables too, because a client takes a database's name on its command
// line for a whole connection string when it has a = in it.
func ClientEnv(environ []string, user, database string) []string {
	env := without(Env(environ), func(name string) bool { return strings.HasPrefix(name, "PG") })
	return append(env, "PGUSER="+user, "PGDATABASE="+database)
}

// without returns environ less the variables whose names drop picks, and
// never nil.
func without(environ []string, drop func(name string) bool) []string {
	env := make([]string, 0, len(environ))
	for _, setting := range environ {
		if name, _, _ := strings.Cut(setting, "="); !drop(name) {
			env = append(env, setting)
		}
	}
	return env
}

// Wait waits for p to end, and returns its exit status, or -1 when a
// signal ended it. It kills p once ctx ends.
func Wait(ctx context.Context, p *supervise.Process) int {
	defer context.AfterFunc(ctx, func() { p.Signal(syscall.SIGKILL) })()
	return p.Status().ExitStatus()
}

// CheckDataDirectory returns an error unless server, the server's command
// line, starts it on the data directory pgdata, the one folder that is
// checked and locked. The server is asked, since its arguments and its
// settings files have many ways to name another. What it has to say about
// a wrong one goes to the log.
func CheckDataDirectory(ctx context.Context, server, environ []string, pgdata string) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	env := without(Env(environ), func(name string) bool { return name == "PGDATA" })
	// It prints the setting, and starts nothing
	p, err := supervise.Start(slices.Concat(server, []string{"-C", "data_directory"}), append(env, "PGDATA="+pgdata), w, os.Stderr)
	err = errors.Join(err, w.Close())
	if err != nil {
		return err
	}
	if code := Wait(ctx, p); code != 0 {
		return fmt.Errorf("PostgreSQL does not take the container's command or its settings files: it exited with status %d", code)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if dir := filepath.Clean(strings.TrimSuffix(string(out), "\n")); dir != filepath.Clean(pgdata) {
		return fmt.Errorf("the container's command or a settings file has the server use %s as its data directory: leave the folder out of them, and set PGDATA instead", dir)
	}
	return nil
}
