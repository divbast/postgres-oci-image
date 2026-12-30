// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package firststart

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// initFolder is where the operator mounts the init files, as in the
// official image.
const initFolder = "/docker-entrypoint-initdb.d"

// zippedSuffix ends the name of an init file that gzip has packed.
const zippedSuffix = ".sql.gz"

// initFiles returns the files in dir to apply, in the order of their names.
// It refuses one of a kind the official image applies and this one cannot,
// and one that cannot be read to its end, and says on log what else it
// passes over. No dir is no files.
func initFiles(ctx context.Context, dir string, log io.Writer) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("the init files cannot be read: %w", err)
	}
	var files []string
	for _, entry := range entries {
		file := filepath.Join(dir, entry.Name())
		var read func(string) error
		switch name := entry.Name(); {
		// The official image passes these over too. Kubernetes keeps the
		// files it mounts in such folders
		case strings.HasPrefix(name, "."):
		case strings.HasSuffix(name, ".sh"):
			return nil, fmt.Errorf("%s cannot run, since this image has no shell: write it as SQL, in a .sql file", file)
		case strings.HasSuffix(name, ".sql.xz"), strings.HasSuffix(name, ".sql.zst"):
			return nil, fmt.Errorf("%s cannot be unpacked by this image: use a .sql or a .sql.gz file", file)
		case strings.HasSuffix(name, zippedSuffix):
			// psql would run the half of a damaged one, and report success
			read = func(file string) error { return unzip(ctx, io.Discard, file) }
		case strings.HasSuffix(name, ".sql"):
			read = readable
		}
		if read == nil {
			say(log, "ignoring %s", file)
			continue
		}
		if err := regular(file); err != nil {
			return nil, err
		}
		if err := read(file); err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, nil
}

// regular returns an error unless file, or what it links to, is a regular
// file. To open a pipe would wait for its writer.
func regular(file string) error {
	info, err := os.Stat(file)
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a file: an engine makes a folder in the place of a file to mount that is not there", file)
	}
	return err
}

// readable returns an error unless file can be read.
func readable(file string) error {
	f, err := os.Open(file) //nolint:gosec // G304: an init file of the operator's
	if err != nil {
		return err
	}
	return f.Close()
}

// unzip writes to w what gzip has packed in file, and stops once ctx ends.
func unzip(ctx context.Context, w io.Writer, file string) error {
	f, err := os.Open(file) //nolint:gosec // G304: an init file of the operator's
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	z, err := gzip.NewReader(&until{ctx, f})
	if err == nil {
		_, err = io.Copy(w, z) //nolint:gosec // G110: the operator's own file, which goes nowhere in full
	}
	if err != nil {
		return fmt.Errorf("unpacking %s: %w", file, err)
	}
	return nil
}

// until reads r until ctx ends.
type until struct {
	ctx context.Context
	r   io.Reader
}

func (u *until) Read(p []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	return u.r.Read(p)
}
