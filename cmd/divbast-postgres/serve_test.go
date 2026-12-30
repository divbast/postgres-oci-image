// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestChildEnv keeps the image's settings, a password among them, and the
// library made for initdb alone from every other program. With nothing
// left the environment is empty and not nil, which would mean PID 1's own.
func TestChildEnv(t *testing.T) {
	t.Parallel()
	environ := []string{
		"PATH=/usr/bin", "POSTGRES_PASSWORD=secret", "POSTGRES_=x", "LD_PRELOAD=/x.so",
		"PGDATA=/data", "PGOPTIONS=-c a=POSTGRES_USER", "PGOPTIONS_=x", "NOT_POSTGRES_USER=x",
	}
	kept := []string{"PATH=/usr/bin", "PGDATA=/data", "PGOPTIONS=-c a=POSTGRES_USER", "PGOPTIONS_=x", "NOT_POSTGRES_USER=x"}
	if got := childEnv(environ); !slices.Equal(got, kept) {
		t.Errorf("childEnv gives %q, want %q", got, kept)
	}
	kept = slices.Delete(kept, 1, 3)
	if got := childEnv(environ, "PGDATA", "PGOPTIONS"); !slices.Equal(got, kept) {
		t.Errorf("childEnv without two more gives %q, want %q", got, kept)
	}
	if got := childEnv([]string{"POSTGRES_USER=x"}); got == nil || len(got) != 0 {
		t.Errorf("childEnv with nothing left gives %#v, want an empty list that is not nil", got)
	}
}

// TestServerPID reads the server's process ID from its lock file, and none
// where the file names no server: kill(2) takes 0 and below for a group.
func TestServerPID(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text string
		want int
	}{
		{"57\n/var/lib/postgresql/19/docker\n1700000000\n5432\n/tmp\n*\n", 57},
		{"57", 57},
		{"", 0},
		{"0\n", 0},
		{"-57\n/var/lib/postgresql/19/docker\n", 0},
		{"x\n57\n", 0},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "postmaster.pid"), []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := serverPID(dir); got != c.want {
			t.Errorf("serverPID of %q is %d, want %d", c.text, got, c.want)
		}
	}
	if got := serverPID(t.TempDir()); got != 0 {
		t.Errorf("serverPID with no file is %d, want 0", got)
	}
}
