// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package acceptance

import (
	"os"
	"strings"
	"testing"

	"github.com/divbast/ci/harness"
)

// The three queries of the README's upgrade steps. Each writes SQL that
// makes a part of the roles again, which pg_dump leaves out: the roles with
// their rights and the hashes of their passwords, the settings each has, and
// who is a member of whom. An empty item of a list is stored as two double
// quotes, which SET does not take back. Up to PostgreSQL 15 a membership has
// no options of its own: whether it inherits is the member's. No character in
// the queries means anything to a shell inside double quotes.
const (
	upgradeRoles = `SELECT concat_ws(' ', format('CREATE ROLE %I CONNECTION LIMIT %s', rolname, rolconnlimit),
  CASE WHEN rolcanlogin THEN 'LOGIN' END, CASE WHEN rolsuper THEN 'SUPERUSER' END,
  CASE WHEN rolcreatedb THEN 'CREATEDB' END, CASE WHEN rolcreaterole THEN 'CREATEROLE' END,
  CASE WHEN rolreplication THEN 'REPLICATION' END, CASE WHEN rolbypassrls THEN 'BYPASSRLS' END,
  CASE WHEN NOT rolinherit THEN 'NOINHERIT' END, 'PASSWORD ' || quote_literal(rolpassword),
  'VALID UNTIL ' || quote_literal(rolvaliduntil)) || ';'
  FROM pg_authid WHERE left(rolname, 3) <> 'pg_' AND rolname <> current_user`

	upgradeSettings = `SELECT format('ALTER ROLE %I SET %I TO %s;', rolname, name,
  CASE WHEN name IN ('search_path', 'temp_tablespaces', 'local_preload_libraries', 'session_preload_libraries')
  THEN array_to_string(array_replace(string_to_array(value, ', '), repeat(chr(34), 2), quote_literal('')), ', ')
  ELSE quote_literal(value) END)
  FROM pg_roles, unnest(rolconfig) AS line, split_part(line, '=', 1) AS name,
  substr(line, length(name) + 2) AS value`

	upgradeMembers = `SELECT format('GRANT %I TO %I WITH ADMIN %s, INHERIT %s, SET %s;', r.rolname, m.rolname,
  admin_option::text, coalesce(to_jsonb(a)->>'inherit_option', m.rolinherit::text),
  coalesce(to_jsonb(a)->>'set_option', 'true'))
  FROM pg_auth_members AS a JOIN pg_roles AS r ON r.oid = roleid JOIN pg_roles AS m ON m.oid = member
  WHERE left(m.rolname, 3) <> 'pg_'`
)

// upgradeSteps is what the README has an operator run in the new
// container, in order. The old one is postgres on their network.
func upgradeSteps() [][]string {
	const roles, dump = volumeRoot + "/roles.sql", volumeRoot + "/app.dump"
	return [][]string{
		{
			"psql", "--host=postgres", "--username=postgres", "--no-psqlrc", "--tuples-only", "--no-align", "--output=" + roles,
			"--command=" + upgradeRoles, "--command=" + upgradeSettings, "--command=" + upgradeMembers,
		},
		{"psql", "--username=postgres", "--no-psqlrc", "--set=ON_ERROR_STOP=1", "--single-transaction", "--quiet", "--file=" + roles},
		{"pg_dump", "--host=postgres", "--username=postgres", "--format=custom", "--file=" + dump, "app"},
		{
			"pg_restore", "--username=postgres", "--dbname=template1", "--clean", "--if-exists", "--create",
			"--exit-on-error", dump,
		},
		{"vacuumdb", "--username=postgres", "--all", "--analyze-only"},
	}
}

// squeezed is text with every run of blanks and line breaks, and every
// backslash that continues a line, as one space.
func squeezed(text string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(text, "\\\n", " ")), " ")
}

// TestUpgrade takes the README's upgrade steps, word for word, from one
// container to another, and compares what both have then. Each program asks
// for the password, as an operator's does. Both containers run the image under
// test, so this shows the steps, and not the way from one major version to
// another.
func TestUpgrade(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	network, err := e.Network(t.Context(), t, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	spec := onVolume(image, emptyVolume(t, e), volumeRoot)
	spec.Network, spec.Extra = network, []string{"--network-alias", "postgres"}
	old := startHealthy(t, e, spec)
	spec = onVolume(image, emptyVolume(t, e), volumeRoot)
	spec.Network = network
	upgraded := startHealthy(t, e, spec)

	const appPassword = "Kd7-app"
	for _, sql := range []string{
		`CREATE ROLE readers`,
		`CREATE ROLE "my app" LOGIN CREATEDB CONNECTION LIMIT 7 VALID UNTIL '2100-01-01' PASSWORD '` + appPassword + `'`,
		`ALTER ROLE "my app" SET search_path = data, public`,
		`ALTER ROLE "my app" SET work_mem = '5MB'`,
		`CREATE ROLE "o'hara" LOGIN NOINHERIT PASSWORD 'it''s "7"'`,
		`ALTER ROLE "o'hara" SET search_path = ''`,
		`ALTER ROLE "o'hara" SET application_name = 'it''s "one", \two'`,
		`GRANT readers TO "my app" WITH ADMIN TRUE, INHERIT FALSE`,
		`GRANT "my app" TO "o'hara" WITH SET FALSE`,
		`GRANT pg_monitor TO readers`,
		`CREATE DATABASE app OWNER "my app"`,
		`ALTER ROLE "my app" IN DATABASE app SET statement_timeout = '1min'`,
	} {
		query(t, old, sql)
	}
	app := login{Host: "/tmp", User: "my app", Database: "app", Password: appPassword}
	for _, sql := range []string{
		`CREATE SCHEMA data`,
		`CREATE TABLE item (id int PRIMARY KEY, name text)`,
		`INSERT INTO item SELECT g, 'item ' || g FROM generate_series(1, 1000) AS g`,
		`GRANT SELECT ON item TO readers`,
	} {
		app.query(t, old, sql)
	}

	rest := squeezed(string(readme))
	for _, argv := range upgradeSteps() {
		shown := "docker exec -it postgres-new " + strings.Join(argv, " ")
		for _, sql := range []string{upgradeRoles, upgradeSettings, upgradeMembers} {
			shown = strings.Replace(shown, "--command="+sql, `--command="`+sql+`"`, 1)
		}
		harness.Contains(t, "the README has the step, after the one before", squeezed(shown), rest)
		_, rest, _ = strings.Cut(rest, squeezed(shown))
		tool(t, upgraded, strings.NewReader(password+"\n"), argv...)
	}

	checks := harness.NewChecks(t)
	for what, sql := range map[string]string{
		"roles": `SELECT rolname, rolsuper, rolinherit, rolcreaterole, rolcreatedb, rolcanlogin, rolreplication, rolbypassrls, rolconnlimit, rolvaliduntil,
			(SELECT rolconfig FROM pg_roles AS r WHERE r.oid = a.oid) FROM pg_authid AS a WHERE left(rolname, 3) <> 'pg_' ORDER BY 1`,
		"members": `SELECT roleid::regrole, member::regrole, admin_option, inherit_option, set_option FROM pg_auth_members
			ORDER BY roleid::regrole::text, member::regrole::text`,
		"databases": `SELECT datname, datdba::regrole, setrole::regrole, setconfig FROM pg_database LEFT JOIN pg_db_role_setting ON setdatabase = pg_database.oid
			ORDER BY 1`,
	} {
		harness.Equal(checks, "the new database has the old one's "+what, query(t, old, sql), query(t, upgraded, sql))
	}
	for what, sql := range map[string]string{
		"tables": `SELECT relname, relnamespace::regnamespace, relowner::regrole, relacl FROM pg_class WHERE relnamespace = 'data'::regnamespace ORDER BY 1`,
		"rows":   `SELECT count(*), md5(string_agg(item::text, ',' ORDER BY id)) FROM item`,
	} {
		harness.Equal(checks, "a role finds, with its old password, the old "+what, app.query(t, old, sql), app.query(t, upgraded, sql))
	}
}
