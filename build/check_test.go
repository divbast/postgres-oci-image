// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Package build tests the scripts the Containerfile's stages run.
package build

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// result is how a script ended, and what it wrote.
type result struct {
	code           int
	stdout, stderr string
}

// errorLines returns the ERROR lines on stderr.
func (r result) errorLines() []string {
	var lines []string
	for line := range strings.Lines(r.stderr) {
		if strings.HasPrefix(line, "ERROR: ") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return lines
}

// write writes data to path, making its directories.
func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// check runs script on a file of which readelf, a stand-in, prints what
// elf holds for each option.
func check(t *testing.T, script string, elf map[string]string) result {
	t.Helper()
	stub, err := filepath.Abs(filepath.Join("testdata", "readelf"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	for option, out := range elf {
		write(t, file+"."+option, out)
	}
	cmd := exec.CommandContext(t.Context(), "./"+script, file) //nolint:gosec // G204: the scripts are this package's own, and the file the test's
	cmd.Env = []string{"PATH=" + stub + string(os.PathListSeparator) + os.Getenv("PATH")}
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); !ok {
			t.Fatalf("%s: %v", script, err)
		}
	}
	return result{code: cmd.ProcessState.ExitCode(), stdout: stdout.String(), stderr: stderr.String()}
}

// symbols is a symbol table in readelf's columns, of the lines given.
func symbols(lines ...string) string {
	return "   Num:    Value          Size Type    Bind   Vis      Ndx Name\n" + strings.Join(lines, "\n") + "\n"
}

// TestCheckImports: an initdb that imports popen and system passes, and
// one that no longer imports either of them fails, naming it.
func TestCheckImports(t *testing.T) {
	t.Parallel()
	const (
		popen  = "     1: 0000000000000000     0 FUNC    GLOBAL DEFAULT  UND popen@GLIBC_2.17 (2)"
		system = "     2: 0000000000000000     0 FUNC    GLOBAL DEFAULT  UND system@GLIBC_2.17 (2)"
		own    = "     3: 0000000000001000    40 FUNC    GLOBAL DEFAULT   14 system"
	)
	if r := check(t, "check-imports.sh", map[string]string{"--dyn-syms": symbols(popen, system)}); r.code != 0 {
		t.Errorf("both imported: exit %d, stderr %q", r.code, r.stderr)
	}
	for missing, table := range map[string]string{"popen": symbols(system), "system": symbols(popen, own)} {
		r := check(t, "check-imports.sh", map[string]string{"--dyn-syms": table})
		if lines := r.errorLines(); r.code != 1 || len(lines) != 1 || !strings.Contains(lines[0], "does not import "+missing) {
			t.Errorf("%s not imported: exit %d, ERROR lines %q", missing, r.code, lines)
		}
	}
}

// TestCheckLibrary: a library built as it should be passes, and each fault
// put into it fails the check, with a line of its own.
func TestCheckLibrary(t *testing.T) {
	t.Parallel()
	good := map[string]string{
		"-h":  "  Type:                              DYN (Shared object file)\n",
		"-lW": "  GNU_STACK      0x0 0x0 0x0 0x0 0x0 RW  0x10\n  GNU_RELRO      0x1 0x1 0x1 0x1 0x1 R   0x1\n",
		"-dW": " 0x1e (FLAGS)              BIND_NOW\n",
		"--dyn-syms": symbols(
			"     1: 0000000000000000     0 FUNC    GLOBAL DEFAULT  UND fdopen@GLIBC_2.17 (2)",
			"    60: 000000000000c53c   616 FUNC    GLOBAL DEFAULT   11 pclose",
			"    61: 000000000000c7a4   612 FUNC    GLOBAL DEFAULT   11 popen",
			"    62: 000000000000dd7c   184 FUNC    GLOBAL DEFAULT   11 system",
		),
	}
	if r := check(t, "check-library.sh", good); r.code != 0 {
		t.Errorf("the library as built: exit %d, stderr %q", r.code, r.stderr)
	}
	for _, c := range []struct{ option, old, now, want string }{
		{"-h", "DYN", "EXEC", "not an ELF shared library"},
		{"-dW", "BIND_NOW", "SYMBOLIC", "not bound at load time"},
		{"-dW", "\n", "\n 0x16 (TEXTREL) 0x0\n", "has text relocations"},
		{"-lW", "GNU_RELRO", "NOTE", "has no read-only relocations"},
		{"-lW", "RW ", "RWE", "its stack can run code"},
		{"-lW", "GNU_STACK", "NOTE", "its stack can run code"},
		{"--dyn-syms", "pclose", "fclose", "exports fclose popen system, not"},
		{"--dyn-syms", "UND fdopen", " 11 fdopen", "exports fdopen pclose popen system, not"},
	} {
		elf := make(map[string]string, len(good))
		for option, out := range good {
			if option == c.option {
				out = strings.Replace(out, c.old, c.now, 1)
			}
			elf[option] = out
		}
		r := check(t, "check-library.sh", elf)
		if lines := r.errorLines(); r.code != 1 || len(lines) != 1 || !strings.Contains(lines[0], c.want) {
			t.Errorf("%s with %q for %q: exit %d, ERROR lines %q, want one saying %q", c.option, c.now, c.old, r.code, lines, c.want)
		}
	}
}
