// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// secret stands for a password in these tests, and is in no error.
const secret = "Zq9-secret"

// environ is an environment that holds vars alone.
func environ(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// file writes text to a file of its own, and returns its path.
func file(t *testing.T, text string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "setting")
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// TestLoad reads every setting, from its variable and from its file.
func TestLoad(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		vars map[string]string
		want Settings
	}{
		"defaults": {
			map[string]string{"POSTGRES_PASSWORD": secret, "PGDATA": "/d"},
			Settings{Data: "/d", User: "postgres", Database: "postgres", Password: secret},
		},
		"the database is named for the role": {
			map[string]string{"POSTGRES_PASSWORD": secret, "POSTGRES_USER": "app"},
			Settings{User: "app", Database: "app", Password: secret},
		},
		"variables": {
			map[string]string{
				"POSTGRES_PASSWORD": " a:b\\c ", "POSTGRES_USER": "app", "POSTGRES_DB": "shop",
				"POSTGRES_INITDB_ARGS": "--no-data-checksums --set 'a=b c'", "POSTGRES_INITDB_WALDIR": "/wal",
				"POSTGRES_HOST_AUTH_METHOD": "scram-sha-256",
			},
			Settings{
				User: "app", Database: "shop", Password: " a:b\\c ",
				InitdbArgs: []string{"--no-data-checksums", "--set", "a=b c"}, WALDir: "/wal",
			},
		},
		"files, without the line ends at their end": {
			map[string]string{
				"POSTGRES_PASSWORD_FILE": file(t, secret+" \r\n\n"), "POSTGRES_USER_FILE": file(t, "app\n"),
				"POSTGRES_DB_FILE": file(t, "shop"), "POSTGRES_INITDB_ARGS_FILE": file(t, "--no-sync\n-k\n"),
			},
			Settings{User: "app", Database: "shop", Password: secret + " ", InitdbArgs: []string{"--no-sync", "-k"}},
		},
	} {
		if got, err := Load(environ(c.vars)); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: Load gives %+v, %v, want %+v", name, got, err, c.want)
		}
	}
}

// TestLoadRefuses names the setting that is wrong, and never says what a
// password is, nor what stands in place of its file's name, which can be
// the password itself.
func TestLoadRefuses(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		vars map[string]string
		says string
	}{
		"no password":             {nil, "POSTGRES_PASSWORD_FILE"},
		"an empty password file":  {map[string]string{"POSTGRES_PASSWORD_FILE": file(t, "\n")}, "POSTGRES_PASSWORD_FILE"},
		"a line break inside":     {map[string]string{"POSTGRES_PASSWORD": secret + "\nx"}, "line break"},
		"a carriage return":       {map[string]string{"POSTGRES_PASSWORD_FILE": file(t, secret+"\rx\n")}, "line break"},
		"a file in UTF-16":        {map[string]string{"POSTGRES_PASSWORD_FILE": file(t, "Z\x00q\x00")}, "zero byte"},
		"a password as file name": {map[string]string{"POSTGRES_PASSWORD_FILE": secret}, "POSTGRES_PASSWORD_FILE"},
		"another method": {
			map[string]string{"POSTGRES_PASSWORD": secret, "POSTGRES_HOST_AUTH_METHOD": "trust"}, "pg_hba.conf",
		},
		"a folder for the log": {
			map[string]string{"POSTGRES_PASSWORD": secret, "POSTGRES_INITDB_ARGS": "-k --wald=/wal"}, "POSTGRES_INITDB_WALDIR",
		},
		"the same, in short": {
			map[string]string{"POSTGRES_PASSWORD": secret, "POSTGRES_INITDB_ARGS": "-X /wal"}, "POSTGRES_INITDB_WALDIR",
		},
		"a quote with no end": {
			map[string]string{"POSTGRES_PASSWORD": secret, "POSTGRES_INITDB_ARGS": "--set 'a=" + secret}, "POSTGRES_INITDB_ARGS",
		},
	} {
		wantError(t, name, c.vars, c.says)
	}
	for _, name := range []string{"POSTGRES_PASSWORD", "POSTGRES_USER", "POSTGRES_DB", "POSTGRES_INITDB_ARGS"} {
		vars := map[string]string{"POSTGRES_PASSWORD": secret}
		vars[name], vars[name+"_FILE"] = secret, file(t, secret)
		wantError(t, name+" given twice", vars, name+" and "+name+"_FILE")
	}
}

// wantError fails t unless Load refuses vars with an error that holds says
// and not secret.
func wantError(t *testing.T, name string, vars map[string]string, says string) {
	t.Helper()
	_, err := Load(environ(vars))
	if err == nil || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), secret) {
		t.Errorf("%s: Load gives the error %v, want one that says %q and holds no password", name, err, says)
	}
}

// TestWords splits as a shell would, and expands nothing.
func TestWords(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		"":                            nil,
		" \t\n":                       nil,
		" --a=1 \t-b\n2 ":             {"--a=1", "-b", "2"},
		"--set 'a=5 MB' --x":          {"--set", "a=5 MB", "--x"},
		`--a="b 'c' "d'e "f'`:         {`--a=b 'c' de "f`},
		`'' ""`:                       {"", ""},
		`$HOME \n * "` + "`id`" + `"`: {"$HOME", `\n`, "*", "`id`"},
		"--a=\xff":                    {"--a=\xff"},
	} {
		if got, err := Words(text); err != nil || !slices.Equal(got, want) {
			t.Errorf("Words(%q) = %q, %v, want %q", text, got, err, want)
		}
	}
	for _, text := range []string{"'a", `a "b`, `"a'`} {
		if got, err := Words(text); err == nil {
			t.Errorf("Words(%q) = %q, want an error", text, got)
		}
	}
}

// TestLocale finds each of initdb's options about locales, in both of the
// ways to write one, and no other.
func TestLocale(t *testing.T) {
	t.Parallel()
	for _, option := range []string{
		"--locale", "--locale-provider", "--lc-collate", "--lc-ctype", "--lc-messages",
		"--no-locale", "--icu-locale", "--icu-rules", "--builtin-locale",
	} {
		if !Locale([]string{"-k", option + "=x"}) || !Locale([]string{"-k", option, "x"}) {
			t.Errorf("Locale does not find %s", option)
		}
	}
	if words := []string{"--encoding=UTF8", "--set", "lc_messages=C", "--username=--locale"}; Locale(words) {
		t.Errorf("Locale finds an option in %q", words)
	}
}
