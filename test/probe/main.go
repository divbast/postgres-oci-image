// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Command probe empties the folder its one argument names, which nothing in
// the image can do.
package main

import (
	"log"
	"os"
	"path/filepath"
)

func main() {
	entries, err := os.ReadDir(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(os.Args[1], e.Name())); err != nil { //nolint:gosec // G703: the folder the suite names
			log.Fatal(err)
		}
	}
}
