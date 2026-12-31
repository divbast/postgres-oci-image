// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package acceptance

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/divbast/ci/contract"
	"github.com/divbast/ci/harness"
)

// TestContract runs divbast's confinement contract against the image, on a
// network with no route out: no capability, no new privileges, a seccomp
// filter, a read-only root and no writable mount that can execute but the
// volume, uid 65532, PID 1 the image's command, no shell and no package
// manager, 5432 the one TCP port and no UDP, no egress, and the
// HEALTHCHECK. It starts on an empty volume, so the first start runs under
// the contract too.
func TestContract(t *testing.T) {
	t.Parallel()
	e, image := underTest(t)
	health := []string{binary, "health"}
	contract.Run(t, &contract.Config{
		Image:     image,
		AppPort:   5432,
		NoHTTP:    true,
		TmpfsSize: tmpfsSize,
		PID1:      []string{binary, "serve"},
		Exec:      []string{binary, "version"},
		HealthCmd: health,
		Healthcheck: contract.Healthcheck{
			Test:        slices.Concat([]string{"CMD"}, health),
			Interval:    30 * time.Second,
			Timeout:     10 * time.Second,
			StartPeriod: 60 * time.Second,
			Retries:     3,
		},
		Env:    map[string]string{"POSTGRES_PASSWORD": password},
		Redact: func(text string) string { return strings.ReplaceAll(text, secret, "<password>") },
		Mounts: func(tb testing.TB) []harness.Mount {
			tb.Helper()
			volume, err := e.Volume(tb.Context(), tb, "")
			if err != nil {
				tb.Fatal(err)
			}
			return []harness.Mount{{Source: volume, Target: volumeRoot, Volume: true}}
		},
	})
}
