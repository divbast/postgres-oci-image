// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package program

import (
	"slices"
	"testing"
)

// TestEnv keeps the image's settings, a password among them, and the
// library made for initdb alone from every other program, and libpq's
// variables from the clients. With nothing left the environment is empty
// and not nil, which would mean PID 1's own.
func TestEnv(t *testing.T) {
	t.Parallel()
	environ := []string{
		"PATH=/usr/bin", "POSTGRES_PASSWORD=secret", "POSTGRES_=x", "LD_PRELOAD=/x.so",
		"PGDATA=/data", "PGOPTIONS=-c a=POSTGRES_USER", "PGUSER=x", "NOT_POSTGRES_USER=x",
	}
	kept := []string{"PATH=/usr/bin", "PGDATA=/data", "PGOPTIONS=-c a=POSTGRES_USER", "PGUSER=x", "NOT_POSTGRES_USER=x"}
	if got := Env(environ); !slices.Equal(got, kept) {
		t.Errorf("Env gives %q, want %q", got, kept)
	}
	kept = []string{"PATH=/usr/bin", "NOT_POSTGRES_USER=x", "PGUSER=app", "PGDATABASE=a=b"}
	if got := ClientEnv(environ, "app", "a=b"); !slices.Equal(got, kept) {
		t.Errorf("ClientEnv gives %q, want %q", got, kept)
	}
	if got := Env([]string{"POSTGRES_USER=x"}); got == nil || len(got) != 0 {
		t.Errorf("Env with nothing left gives %#v, want an empty list that is not nil", got)
	}
}
