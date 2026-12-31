// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Command divbast-postgres is the image's PID 1, and its health check.
//
// Usage:
//
//	divbast-postgres serve [words]  run PostgreSQL's server, as the ENTRYPOINT does
//	divbast-postgres health         check the server, as the HEALTHCHECK does
//	divbast-postgres version        print PostgreSQL's version
//
// serve takes the volume at /var/lib/postgresql, and the database on it, for
// this container alone. It checks that the database is of the image's major
// version and is where PGDATA says, and runs the server on it. On a volume
// with no database it makes one first, as the POSTGRES_ settings say, and
// applies the files in /docker-entrypoint-initdb.d to it. words are the
// server's own arguments, and a first word postgres is left out. A SIGTERM
// or SIGINT stops the server with its fast shutdown. A SIGHUP has it read
// its settings files again. When the server ends by itself, so does serve.
//
// health asks the server for an answer over its socket. It prints nothing
// when the server takes connections, and one line when it does not.
//
// version asks the server the image ships, with `postgres -V`, and prints
// its number alone, such as 19.0.
//
// Exit codes:
//
//	0  stopped as asked, healthy, or the version printed
//	1  the volume, the first start, the server's health or its version is
//	   at fault, or the first start was stopped
//	2  the command line is wrong
//
// serve otherwise exits as the server does: with its status, or 128 plus
// the signal that ended it.
package main

import (
	"context"
	"fmt"
	"os"
	"regexp"

	"github.com/divbast/ci/supervise"
	"github.com/divbast/postgres-oci-image/internal/program"
)

// major is PostgreSQL's major version, the Containerfile's PG_MAJOR, which
// is part of every path of the server's. It is set at build time, with
// -ldflags "-X main.major=…".
var major = "unset"

// versionLine is what `postgres -V` prints: the server's number, then
// whatever its packager adds.
var versionLine = regexp.MustCompile(`\Apostgres \(PostgreSQL\) (\d\S*)`)

func main() {
	args := os.Args[1:]
	switch {
	case len(args) > 0 && args[0] == "serve":
		os.Exit(serve(args[1:]))
	case len(args) == 1 && args[0] == "health":
		if err := health(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, "divbast-postgres: unhealthy:", err)
			os.Exit(1)
		}
	case len(args) == 1 && args[0] == "version":
		v, err := version(context.Background())
		if err != nil {
			fmt.Fprintln(os.Stderr, "divbast-postgres: PostgreSQL's version could not be read:", err)
			os.Exit(1)
		}
		fmt.Println(v)
	default:
		fmt.Fprintln(os.Stderr, "usage: divbast-postgres serve [words]|health|version")
		os.Exit(2)
	}
}

// version returns the version of the server the image ships.
func version(ctx context.Context) (string, error) {
	out, err := supervise.New(nil, supervise.Options{}, nil).
		Exec(ctx, []string{binary("postgres"), "-V"}, program.Env(os.Environ()), nil)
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
