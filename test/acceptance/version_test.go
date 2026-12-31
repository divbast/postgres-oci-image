// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package acceptance

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/divbast/ci/harness"
)

// binary is the image's own command.
const binary = "/usr/local/bin/divbast-postgres"

// TestVersion runs version exactly as divbast/ci's app-publish runs the
// version-command, which tags the image: no network, a read-only root with
// no tmpfs, no capability, no new privileges, and uid 65532. It prints the
// number the image's own server gives for itself, alone on its line. The
// command line is ci's own, so it runs as written rather than through the
// harness, which would add the contract's tmpfs; --rm removes it.
func TestVersion(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	run := func(entrypoint string, args ...string) string {
		t.Helper()
		argv := append([]string{
			"run", "--rm", "--pull", "never", "--network", "none",
			"--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--user", "65532:65532",
			"--entrypoint", entrypoint, image,
		}, args...)
		cmd := exec.CommandContext(t.Context(), e.Name(), argv...) //nolint:gosec // G204: the engine ENGINE names, and the image IMAGE names
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s %q: %v; stderr %q", entrypoint, args, err, stderr.String())
		}
		return stdout.String()
	}
	server := run("postgres", "-V")
	version := run(binary, "version")
	number, alone := strings.CutSuffix(version, "\n")
	words := strings.Fields(server)
	harness.NewChecks(t).True("version prints the server's own number, alone",
		alone && len(words) >= 3 && number == words[2], fmt.Sprintf("version printed %q, postgres -V %q", version, server))
}
