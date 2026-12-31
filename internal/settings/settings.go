// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Package settings reads the image's settings for a first start from its
// environment, and from the files the environment names. No error of its
// own holds what a setting says, since that can be a password.
package settings

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
)

// DefaultUser is the first role's name, and its database's, where the
// settings give none.
const DefaultUser = "postgres"

// method is the one way to check a password a first start sets up.
const method = "scram-sha-256"

// Settings is what an operator asks of a first start.
type Settings struct {
	// Data is the data directory, PGDATA.
	Data string
	// User is the first role, a superuser, and Password its password.
	User, Password string
	// Database is the first database.
	Database string
	// InitdbArgs are more arguments for initdb.
	InitdbArgs []string
	// WALDir is a folder for the write-ahead log, and empty where it stays
	// in the data directory.
	WALDir string
}

// Load reads the settings through env, and returns an error that names the
// setting when one is wrong.
func Load(env func(string) string) (Settings, error) {
	if got := env("POSTGRES_HOST_AUTH_METHOD"); got != "" && got != method {
		return Settings{}, fmt.Errorf("POSTGRES_HOST_AUTH_METHOD can only be %s: for any other method, edit pg_hba.conf in the data directory after the first start", method)
	}
	password, err := value(env, "POSTGRES_PASSWORD")
	switch {
	case err != nil:
		return Settings{}, err
	case password == "":
		return Settings{}, errors.New("a new database needs a password for its first role: put one in a file and name the file in POSTGRES_PASSWORD_FILE, or set POSTGRES_PASSWORD")
	case strings.ContainsAny(password, "\r\n"):
		return Settings{}, errors.New("POSTGRES_PASSWORD has a line break in it, where initdb would cut the password off")
	}
	user, database, err := Role(env)
	if err != nil {
		return Settings{}, err
	}
	text, err := value(env, "POSTGRES_INITDB_ARGS")
	if err != nil {
		return Settings{}, err
	}
	args, err := Words(text)
	if err != nil {
		return Settings{}, fmt.Errorf("POSTGRES_INITDB_ARGS: %w", err)
	}
	if slices.ContainsFunc(args, func(word string) bool { return strings.HasPrefix(word, "-X") || strings.HasPrefix(word, "--wald") }) {
		// There nobody sees that the folder is on no volume. initdb takes an
		// option cut short too
		return Settings{}, errors.New("POSTGRES_INITDB_ARGS names a folder for the write-ahead log: name it in POSTGRES_INITDB_WALDIR instead")
	}
	return Settings{
		Data: env("PGDATA"), User: user, Password: password, Database: database,
		InitdbArgs: args, WALDir: env("POSTGRES_INITDB_WALDIR"),
	}, nil
}

// Role reads the names of the first role and the first database alone,
// which the health check needs on every start.
func Role(env func(string) string) (user, database string, err error) {
	user, err = value(env, "POSTGRES_USER")
	if err != nil {
		return "", "", err
	}
	user = cmp.Or(user, DefaultUser)
	database, err = value(env, "POSTGRES_DB")
	if err != nil {
		return "", "", err
	}
	return user, cmp.Or(database, user), nil
}

// value returns the setting name, from its variable or from the file that
// name with _FILE names, without the line ends at the file's end. One that
// is empty counts as not set, as in a compose file that passes on a
// variable nobody gave.
func value(env func(string) string, name string) (string, error) {
	text, file := env(name), env(name+"_FILE")
	switch {
	case file == "":
		return text, nil
	case text != "":
		return "", fmt.Errorf("%s and %s_FILE are both set: set one of them", name, name)
	}
	b, err := os.ReadFile(file) //nolint:gosec // G304: the file the operator names
	if err != nil {
		// Without the file's name: someone may have put the password there
		if perr, ok := errors.AsType[*fs.PathError](err); ok {
			err = perr.Err
		}
		return "", fmt.Errorf("the file that %s_FILE names cannot be read: %w", name, err)
	}
	if slices.Contains(b, 0) {
		return "", fmt.Errorf("the file that %s_FILE names has a zero byte in it: save it as plain text, in UTF-8", name)
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

// Words splits s into words at white space, as a shell does. Single and
// double quotes keep white space in a word. Nothing is expanded, and a
// backslash stands for itself.
func Words(s string) ([]string, error) {
	var words []string
	var word []byte // nil between two words
	var quote byte  // the quote that is open, or 0
	for _, c := range []byte(s) {
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			word = append(word, c)
		case c == '\'' || c == '"':
			quote = c
			if word == nil {
				word = []byte{} // '' alone is a word too
			}
		case strings.IndexByte(" \t\r\n", c) < 0:
			word = append(word, c)
		case word != nil:
			words, word = append(words, string(word)), nil
		}
	}
	if quote != 0 {
		return nil, errors.New("a quote is opened and never closed")
	}
	if word != nil {
		words = append(words, string(word))
	}
	return words, nil
}

// Locale reports whether words, arguments of initdb's, hold an option about
// locales. initdb refuses some mixes of those with the image's own, and
// quietly ignores others.
func Locale(words []string) bool {
	return slices.ContainsFunc(words, func(word string) bool {
		name, _, _ := strings.Cut(word, "=")
		switch name {
		case "--locale", "--locale-provider", "--no-locale", "--icu-locale", "--icu-rules", "--builtin-locale":
			return true
		}
		return strings.HasPrefix(name, "--lc-")
	})
}
