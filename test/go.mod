// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// The acceptance suite, which imports divbast/ci's harness, in a module of
// its own, so that the root module, the image's own Go code, takes only the
// package supervise from divbast/ci.
module github.com/divbast/postgres-oci-image/test

go 1.27.4

require github.com/divbast/ci v0.0.0-00010101000000-000000000000

// The harness, from the checkout of divbast/ci that just setup makes at the
// commit the workflows pin
replace github.com/divbast/ci => ../.ci
