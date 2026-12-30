// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package volume

import (
	"errors"
	"fmt"
	"syscall"
)

// markName is the extended attribute that marks a data directory whose
// first start has not finished. The owner of a folder may set one under
// user., with no privilege.
const markName = "user.divbast.first-start"

// setMark puts the mark on dir, where the file system can.
func setMark(dir string) error {
	return supported(syscall.Setxattr(dir, markName, []byte("1"), 0))
}

// hasMark reports whether dir has the mark. One that is gone has none.
func hasMark(dir string) (bool, error) {
	_, err := syscall.Getxattr(dir, markName, nil)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, syscall.ENODATA), errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.ENOENT):
		return false, nil
	default:
		return false, fmt.Errorf("looking for the mark of a first start on %s as uid %d: %w", dir, uid, err)
	}
}

// removeMark takes the mark off dir, where it has one.
func removeMark(dir string) error {
	err := supported(syscall.Removexattr(dir, markName))
	if errors.Is(err, syscall.ENODATA) {
		return nil
	}
	return err
}

// supported is err, but for that of a file system with no such attributes.
func supported(err error) error {
	if errors.Is(err, syscall.ENOTSUP) {
		return nil
	}
	return err
}
