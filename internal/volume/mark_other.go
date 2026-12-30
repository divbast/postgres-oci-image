// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

//go:build !linux

package volume

// The image runs on Linux alone. Elsewhere, where only this package's tests
// run, a folder has no mark, as on a file system that has none.

func setMark(string) error { return nil }

func hasMark(string) (bool, error) { return false, nil }

func removeMark(string) error { return nil }
