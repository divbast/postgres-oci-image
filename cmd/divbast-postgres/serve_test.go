// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestServerPID reads the server's process ID from its lock file, and none
// where the file names no server: kill(2) takes 0 and below for a group, and
// 1 is PID 1 itself.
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
		{"1\n", 0},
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
