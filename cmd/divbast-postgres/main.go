// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Command divbast-postgres is the image's own command.
//
// Usage:
//
//	divbast-postgres version  print PostgreSQL's version
//
// version asks the server the image ships, with `postgres -V`, and prints
// its number alone, such as 19.0.
//
// Exit codes:
//
//	0  the version printed
//	1  the server did not give its version
//	2  the command line is wrong
package main

import (
	"context"
	"fmt"
	"os"
	"regexp"

	"github.com/divbast/ci/supervise"
)

// major is PostgreSQL's major version, the Containerfile's PG_MAJOR, which
// is part of every path of the server's. It is set at build time, with
// -ldflags "-X main.major=…".
var major = "unset"

// versionLine is what `postgres -V` prints: the server's number, then
// whatever its packager adds.
var versionLine = regexp.MustCompile(`\Apostgres \(PostgreSQL\) (\d\S*)`)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "version" {
		fmt.Fprintln(os.Stderr, "usage: divbast-postgres version")
		os.Exit(2)
	}
	v, err := version(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "divbast-postgres: PostgreSQL's version could not be read:", err)
		os.Exit(1)
	}
	fmt.Println(v)
}

// version returns the version of the server the image ships.
func version(ctx context.Context) (string, error) {
	postgres := "/usr/lib/postgresql/" + major + "/bin/postgres"
	out, err := supervise.New(nil, supervise.Options{}, nil).Exec(ctx, []string{postgres, "-V"}, nil, nil)
	if err != nil {
		return "", err
	}
	return serverVersion(out)
}

// serverVersion returns the number in out, what `postgres -V` printed.
func serverVersion(out []byte) (string, error) {
	m := versionLine.FindSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("postgres -V printed %q", out)
	}
	return string(m[1]), nil
}
