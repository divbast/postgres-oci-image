// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package firststart

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// TestInitFiles lists what is to be applied, in name order, and says on a
// line of its own what is passed over: a name the official image does not
// look at, such as one that starts with a dot, among them.
func TestInitFiles(t *testing.T) {
	t.Parallel()
	dir := folder(t, map[string]string{
		"10-b.sql": "", "9-c.sql": "", "05-a.sql.gz": zipped(t, "SELECT 1;"), "README": "", ".hidden.sql": "x",
	})
	var log strings.Builder
	files, err := initFiles(t.Context(), dir, &log)
	want := []string{dir + "/05-a.sql.gz", dir + "/10-b.sql", dir + "/9-c.sql"}
	if err != nil || !slices.Equal(files, want) {
		t.Errorf("initFiles gives %q, %v, want %q", files, err, want)
	}
	if got := log.String(); strings.Count(got, "\n") != 2 || !strings.Contains(got, "README") || !strings.Contains(got, ".hidden.sql") {
		t.Errorf("initFiles says %q, want a line for README and one for .hidden.sql", got)
	}
	if files, err := initFiles(t.Context(), dir+"/none", &log); err != nil || len(files) != 0 {
		t.Errorf("with no folder, initFiles gives %q, %v, want nothing", files, err)
	}
}

// TestInitFilesRefuses names each file that cannot be applied.
func TestInitFilesRefuses(t *testing.T) {
	t.Parallel()
	whole := zipped(t, strings.Repeat("SELECT 1;\n", 1000))
	for name, text := range map[string]string{
		"a.sh": "", "a.sql.xz": "", "a.sql.zst": "",
		"cut.sql.gz": whole[:len(whole)-9], "plain.sql.gz": "SELECT 1;",
	} {
		wantRefused(t, folder(t, map[string]string{name: text}), name)
	}

	closed := folder(t, map[string]string{"closed.sql": ""})
	if err := os.Chmod(filepath.Join(closed, "closed.sql"), 0); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, closed, "closed.sql")

	// What Docker makes of a file to mount that is not there
	missing := t.TempDir()
	if err := os.Mkdir(filepath.Join(missing, "missing.sql"), 0o700); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, missing, "missing.sql is not a file")

	// Opening one waits for a writer, and a stop would not be seen
	pipes := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(pipes, "pipe.sql.gz"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, pipes, "pipe.sql.gz is not a file")

	unreadable := t.TempDir()
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, unreadable, unreadable)
}

// wantRefused fails t unless initFiles refuses dir with an error that
// names name.
func wantRefused(t *testing.T, dir, name string) {
	t.Helper()
	if _, err := initFiles(t.Context(), dir, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), name) {
		t.Errorf("initFiles gives the error %v, want one that names %s", err, name)
	}
}

// folder makes a folder that holds files, by name.
func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// zipped is text as gzip packs it.
func zipped(t *testing.T, text string) string {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestRelay passes on what initdb says, but for the password in the one
// statement that sets it, as text and as the server's parse tree, and tells
// of the first refusal alone, wherever in a line it stands.
func TestRelay(t *testing.T) {
	t.Parallel()
	const kept = "selecting ... divbast-initdb: refused: \"b\": not a command initdb writes\n" +
		"divbast-initdb: refused: \"c\": not a command initdb writes\n" +
		"no line end"
	const said = "LOG:  statement: ALTER USER \"a\" WITH PASSWORD E'it''s\\\\x WITH PASSWORD ';\n" +
		"\t :arg \"it's\\ \\\\x\" \n" + kept
	const want = "LOG:  statement: ALTER USER \"a\" WITH PASSWORD ***\n\t :arg \"***\n" + kept
	var log strings.Builder
	told := 0
	refused := relay(&log, strings.NewReader(said), func() { told++ })
	if log.String() != want || !refused || told != 1 {
		t.Errorf("relay passes on %q, and tells %d times, %v; want %q, once, true", log.String(), told, refused, want)
	}
	if relay(&log, strings.NewReader("all is well\n"), func() { told++ }) || told != 1 {
		t.Error("relay tells of a refusal where there is none")
	}
}
