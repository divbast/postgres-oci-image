// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package main

import "testing"

// TestServerVersion reads the number out of what `postgres -V` prints, a
// packager's own words after it left out, and refuses anything else, since
// the number tags the image.
func TestServerVersion(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ out, want string }{
		{"postgres (PostgreSQL) 19.0\n", "19.0"},
		{"postgres (PostgreSQL) 21.12 (Debian 21.12-1+dhi)\n", "21.12"},
		{"postgres (PostgreSQL) 20beta1\n", "20beta1"},
		{"postgres (PostgreSQL)\n", ""},
		{"psql (PostgreSQL) 19.0\n", ""},
		{"", ""},
	} {
		got, err := serverVersion([]byte(c.out))
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("serverVersion(%q) = %q, %v, want %q", c.out, got, err, c.want)
		}
	}
}
