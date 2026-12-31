// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package acceptance

import (
	"io"
	"strings"
	"testing"

	"github.com/divbast/ci/harness"
)

// tool runs one of PostgreSQL's programs in c with argv, and stdin, which
// may be nil, and fails t unless it exits 0.
func tool(t *testing.T, c *harness.Container, stdin io.Reader, argv ...string) {
	t.Helper()
	res, err := c.Exec(t.Context(), stdin, argv...)
	if err != nil {
		t.Fatal(err)
	}
	if res.Code != 0 {
		t.Fatalf("%q exited %d: %s", argv, res.Code, res.Stderr)
	}
}

// TestTools runs PostgreSQL's programs in the container as an operator does,
// with exec and no shell, and uses two contrib extensions in the database
// one of them made: pg_trgm, and pgcrypto with Blowfish, which OpenSSL has
// in its legacy provider alone, a file of its own that no other file names.
// Another container then takes the volume, as after an update of the image,
// and the rows are there. pg_dump and pg_restore are TestUpgrade's.
func TestTools(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	volume := emptyVolume(t, e)
	c := startHealthy(t, e, onVolume(image, volume, volumeRoot))
	tool(t, c, nil, "pg_isready")
	tool(t, c, strings.NewReader(password+"\n"), "createdb", "--username=postgres", "app")
	app := superuser
	app.Database = "app"
	app.query(t, c, "CREATE EXTENSION pg_trgm")
	app.query(t, c, "CREATE EXTENSION pgcrypto")
	app.query(t, c, "CREATE TABLE kept AS SELECT encrypt('a row', 'key', 'bf') AS packed")
	checks := harness.NewChecks(t)
	harness.Equal(checks, "pg_trgm compares two words", "t", app.query(t, c, "SELECT similarity('postgres', 'postgers') > 0.3"))
	signal(t, e, c, "TERM")
	harness.Equal(checks, "a stop exits 0", 0, exitCode(t, c))

	c = startHealthy(t, e, onVolume(image, volume, volumeRoot))
	harness.Equal(checks, "the next container has the row, and pgcrypto reads it", "a row",
		app.query(t, c, "SELECT convert_from(decrypt(packed, 'key', 'bf'), 'UTF8') FROM kept"))
}
