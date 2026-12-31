// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package acceptance

import (
	"fmt"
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
// with exec and no shell. The database one of them made takes every
// extension the image has, so none has lost a file, but for one whose file
// DHI's package has never had, and uses two of them:
// pg_trgm and pgcrypto. Blowfish, which OpenSSL has in its
// legacy provider alone, does not work, since that also lets outdated ciphers
// into TLS. Another container then takes the volume, as after an update of the
// image, with the settings that turn the provider on: Blowfish works, and the
// row is there. pg_dump and pg_restore are TestUpgrade's.
func TestTools(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	volume := emptyVolume(t, e)
	c := startHealthy(t, e, onVolume(image, volume, volumeRoot))
	tool(t, c, nil, "pg_isready")
	tool(t, c, strings.NewReader(password+"\n"), "createdb", "--username=postgres", "app")
	app := superuser
	app.Database = "app"
	app.query(t, c, `DO $$ DECLARE x text; BEGIN
		FOR x IN SELECT name FROM pg_available_extensions WHERE name <> 'pg_stash_advice' LOOP
			EXECUTE format('CREATE EXTENSION IF NOT EXISTS %I CASCADE', x);
		END LOOP; END $$`)
	app.query(t, c, "CREATE TABLE kept AS SELECT encrypt('a row', 'key', 'aes') AS packed")
	_, err := app.ask(t.Context(), c, "SELECT encrypt('a row', 'key', 'bf')")
	harness.Contains(t, "Blowfish is off", "Cipher cannot be initialized", fmt.Sprint(err))
	checks := harness.NewChecks(t)
	harness.Equal(checks, "pg_trgm compares two words", "t", app.query(t, c, "SELECT similarity('postgres', 'postgers') > 0.3"))
	signal(t, e, c, "TERM")
	harness.Equal(checks, "a stop exits 0", 0, exitCode(t, c))

	spec := onVolume(image, volume, volumeRoot)
	spec.Env["OPENSSL_CONF"] = "/usr/share/divbast-postgres/openssl-legacy.cnf"
	c = startHealthy(t, e, spec)
	harness.Equal(checks, "the next container has the row, and Blowfish where the settings are named", "a row",
		app.query(t, c, "SELECT convert_from(decrypt(encrypt(decrypt(packed, 'key', 'aes'), 'key', 'bf'), 'key', 'bf'), 'UTF8') FROM kept"))
}
