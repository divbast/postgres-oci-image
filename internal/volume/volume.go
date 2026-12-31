// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

// Package volume looks after the volume the database is on: it holds the
// volume for one container at a time, tells an empty one from one with a
// database, and marks one whose first start has not finished. It never
// deletes a database.
package volume

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// uid is the image's one user, which the volume must belong to.
const uid = 65532

// The files of this package's own, in the volume's root.
const (
	lockName   = ".divbast-lock"
	markerName = ".divbast-first-start"
)

// versionName is the file PostgreSQL keeps its major version in, at the
// top of a data directory.
const versionName = "PG_VERSION"

// upgrade is where a database of another major is sent.
const upgrade = "see the upgrade steps in the README, https://github.com/divbast/postgres-oci-image#upgrading"

// foreign is what to do with the files of an image with another user. A
// chown looks like the way out, and would let the server start on indexes
// that another C library has sorted.
const foreign = "A database of another PostgreSQL image must be copied, and its files never given to this user: " + upgrade

// restored is where the owner of a restored database is sent.
const restored = "see the README, https://github.com/divbast/postgres-oci-image#a-first-start-that-did-not-finish"

// Volume is an open volume, which no other container can open.
type Volume struct{ root string }

// marker is what the marker of a first start holds: the folders the first
// start fills. WAL is empty when the write-ahead log has none of its own.
type marker struct {
	Data string `json:"data"`
	WAL  string `json:"wal,omitempty"`
}

// mounts returns the type of the file system at each place something is
// mounted, by mountinfo, which has /proc/self/mountinfo's form.
func mounts(mountinfo io.Reader) (map[string]string, error) {
	table, err := io.ReadAll(mountinfo)
	if err != nil {
		return nil, fmt.Errorf("reading the table of mounts: %w", err)
	}
	types := map[string]string{}
	for line := range strings.Lines(string(table)) {
		// The fifth field is where it is mounted, with a space written as
		// \040. The type follows a lone dash
		place, kind, _ := strings.Cut(line, " - ")
		if fields := strings.Fields(place); len(fields) >= 5 {
			types[strings.ReplaceAll(fields[4], `\040`, " ")], _, _ = strings.Cut(kind, " ")
		}
	}
	return types, nil
}

// Mounted returns an error unless something is mounted at root, by
// mountinfo. A database anywhere else would be lost with the container.
func Mounted(root string, mountinfo io.Reader) error {
	types, err := mounts(mountinfo)
	if err != nil {
		return err
	}
	if _, ok := types[root]; ok {
		return nil
	}
	old := root + "/data"
	if _, ok := types[old]; ok {
		return fmt.Errorf("the volume is mounted at %s, the place for PostgreSQL 17 and older: mount it at %s", old, root)
	}
	return fmt.Errorf("no volume is mounted for the database: mount a volume at %s", root)
}

// WALMounted returns an error unless dir, the folder for the write-ahead
// log, is on a volume, by mountinfo. A log in the container or in memory
// would be lost with the container, and the database does not start
// without it.
func WALMounted(dir string, mountinfo io.Reader) error {
	types, err := mounts(mountinfo)
	if err != nil {
		return err
	}
	for place, kind := range types {
		rel, err := filepath.Rel(place, dir)
		if err == nil && filepath.IsLocal(rel) && place != "/" && kind != "tmpfs" {
			return nil
		}
	}
	return fmt.Errorf("no volume is mounted for the write-ahead log: mount one at %s, or take POSTGRES_INITDB_WALDIR out to keep the log with the database", dir)
}

// Open takes the volume at root for this process, or returns an error when
// another container has it, or uid cannot write to it. The kernel gives the
// volume up when this process and all it has started have ended, however
// they end.
func Open(root string) (*Volume, error) {
	const readWriteEnter = 0o7
	if err := syscall.Access(root, readWriteEnter); err != nil {
		return nil, fmt.Errorf("%s is not writable by uid %d, which a new volume must belong to: %w. %s", root, uid, err, foreign)
	}
	if _, err := lock(filepath.Join(root, lockName), syscall.O_RDWR|syscall.O_CREAT, "volume"); err != nil {
		return nil, err
	}
	return &Volume{root: root}, nil
}

// NewFolder makes pgdata for a new database, where there is none yet, and
// takes it as LockFolder does. pgdata must be empty: a file in it can be
// from a database another container has made since Check looked.
func (v *Volume) NewFolder(pgdata string) error {
	if err := os.MkdirAll(pgdata, 0o700); err != nil {
		return err
	}
	if err := v.LockFolder(pgdata); err != nil {
		return err
	}
	empty, err := isEmpty(pgdata)
	if err != nil {
		return err
	}
	if !empty {
		return fmt.Errorf("a new database needs an empty folder, and %s holds files: set PGDATA to another folder inside %s", pgdata, v.root)
	}
	return nil
}

// LockFolder takes the data directory pgdata as Open takes the volume, and
// is called before anything in it changes. The volume's own lock is not
// enough: a database on a volume of its own, or in a part of one, can be
// mounted inside two others, each with a lock of its own. The folder is
// there before initdb has made its first file, so this lock keeps a second
// container off a database that is only half made.
func (*Volume) LockFolder(pgdata string) error {
	// A folder can only be open for reading
	_, err := lock(pgdata, syscall.O_RDONLY|syscall.O_DIRECTORY, "database")
	return err
}

// LockData takes the database in pgdata once more, by a file in it. Between
// two machines that share a folder over NFS this is the lock that counts:
// Linux passes a file's lock on to the NFS server, and keeps a folder's to
// itself. LockFolder's is the one that is there from the start.
func (*Volume) LockData(pgdata string) error {
	// The one file that every database has, and that PostgreSQL never
	// writes again. Open for writing too, which NFS wants for a lock that
	// is not shared
	_, err := lock(filepath.Join(pgdata, versionName), syscall.O_RDWR, "database")
	return err
}

// lock takes the lock on the file or folder name, which it opens with
// flags, and holds it until fd is closed, or else for good. what is what
// the lock stands for.
func lock(name string, flags int, what string) (fd int, err error) {
	// A bare descriptor, never closed: the garbage collector closes an
	// [os.File] nothing points to any more, and the lock would go with it.
	// It is not close-on-exec, so the server and all its processes have it
	// too. When PID 1 is killed, the kernel closes its files first and ends
	// the container's other processes after, and until the last of them is
	// gone they can still write
	fd, err = syscall.Open(name, flags, 0o600)
	if err != nil {
		err = fmt.Errorf("opening %s as uid %d: %w", name, uid, err)
		if what == "database" && errors.Is(err, fs.ErrPermission) {
			err = fmt.Errorf("%w. %s", err, foreign)
		}
		return -1, err
	}
	err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		_ = syscall.Close(fd)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return -1, fmt.Errorf("another container is using this %s, by its lock on %s: a database has one server, so stop that one first", what, name)
		}
		return -1, fmt.Errorf("locking %s: %w", name, err)
	}
	return fd, nil
}

// Check reports whether the volume is to get its first start, as one with
// no database, or holds a database of PostgreSQL major in pgdata. Anything
// else is an error that says what to do: a first start that did not
// finish, a database of another major, or one that is not in pgdata. An
// empty folder loses the marks of a first start.
func (v *Volume) Check(pgdata, major string) (first bool, err error) {
	rel, err := filepath.Rel(v.root, pgdata)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return false, fmt.Errorf("PGDATA is %q, and must be a folder inside %s", pgdata, v.root)
	}
	_, err = clean(pgdata)
	if err != nil {
		return false, err
	}
	err = v.checkMarker(pgdata)
	if err != nil {
		return false, err
	}
	found, err := version(pgdata)
	switch {
	case err != nil:
		return false, err
	case found == major:
		return false, nil
	case found != "":
		return false, fmt.Errorf("%s holds a database of PostgreSQL %s, and this image runs %s: %s", pgdata, found, major, upgrade)
	}
	dir, found, err := find(v.root, 2)
	switch {
	case err != nil:
		return false, err
	case found == major:
		return false, fmt.Errorf("%s holds a database of PostgreSQL %s, and PGDATA is %s: set PGDATA to the first", dir, found, pgdata)
	case found != "":
		return false, fmt.Errorf("%s holds a database of PostgreSQL %s, and this image runs %s: %s", dir, found, major, upgrade)
	}
	return true, nil
}

// checkMarker returns an error when a first start was cut short and left
// something in its data directory. When it left nothing there, or someone
// has emptied it since, checkMarker takes both marks away. A marker that
// cannot be read is taken to be about pgdata.
func (v *Volume) checkMarker(pgdata string) error {
	name := filepath.Join(v.root, markerName)
	text, err := os.ReadFile(name) //nolint:gosec // G304: the marker's one name, on the volume
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var m marker
	if err = json.Unmarshal(text, &m); err != nil {
		return fmt.Errorf("%s cannot be read, so the first start may not have finished. "+
			"If you have restored or made a database in %s since, or know that the one there is whole, remove %s alone. "+
			"If not, remove it and empty %s: %s: %w", name, pgdata, name, pgdata, restored, err)
	}
	empty, err := clean(m.Data)
	if err != nil {
		return err
	}
	if empty {
		return v.removeMarker()
	}
	folders := m.Data
	if m.WAL != "" {
		folders += " and " + m.WAL
	}
	return unfinished(m.Data, folders)
}

// clean reports whether the folder pgdata is empty or gone. It takes the
// mark off an empty one: a database that is put there next is not the first
// start's, and must not pass for half made. It takes the folder's lock to
// look, and gives it up again: another container's first start marks the
// folder while it is still empty, and a database another container runs is
// whole, whatever the marker in this volume's root says.
func clean(pgdata string) (empty bool, err error) {
	fd, err := lock(pgdata, syscall.O_RDONLY|syscall.O_DIRECTORY, "database")
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	defer func() { _ = syscall.Close(fd) }()
	empty, err = isEmpty(pgdata)
	if err != nil || !empty {
		return false, err
	}
	// Looked for first: taking a mark off needs the right to write, also
	// where there is none, and a folder Docker made for a mount is root's
	marked, err := hasMark(pgdata)
	if err != nil || !marked {
		return err == nil, err
	}
	return true, takeOff(pgdata)
}

// isEmpty reports whether the folder dir is empty or gone.
func isEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, unreadable(err)
	}
	return len(entries) == 0, nil
}

// Mark says that a first start has begun, which fills pgdata, and waldir
// when that is not empty: by a marker in the volume's root, and by one on
// pgdata itself, which NewFolder has taken. Both are on the disk, whole,
// when Mark returns. The first names what to empty. The second goes with
// the folder, where that is mounted inside another volume. It is an
// attribute of the folder and no file in it, since initdb wants it empty.
// On a file system that has no such attributes the first is the only one,
// and a database half made is not seen from another volume. The same goes
// for a copy: cp -a, rsync -X and tar --xattrs take the attribute along,
// and cp -r, rsync -a and tar alone do not.
func (v *Volume) Mark(pgdata, waldir string) error {
	if err := setMark(pgdata); err != nil {
		return fmt.Errorf("marking %s: %w", pgdata, err)
	}
	if err := syncDir(pgdata); err != nil {
		return err
	}
	text, err := json.Marshal(marker{Data: pgdata, WAL: waldir})
	if err != nil {
		return err
	}
	name := filepath.Join(v.root, markerName)
	// Under another name first, so that a crash leaves no half of one
	part := name + ".new"
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // G304: the marker's one name, on the volume
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	err = os.Rename(part, name)
	if err != nil {
		return err
	}
	return syncDir(v.root)
}

// Unmark says that the first start, which filled pgdata, has finished. That
// is on the disk when Unmark returns.
func (v *Volume) Unmark(pgdata string) error {
	if err := takeOff(pgdata); err != nil {
		return err
	}
	return v.removeMarker()
}

// UnmarkEmpty is Unmark for a first start that has failed and left nothing
// in pgdata, which NewFolder has taken. Where something is left it does
// nothing.
func (v *Volume) UnmarkEmpty(pgdata string) error {
	empty, err := isEmpty(pgdata)
	if err != nil || !empty {
		return err
	}
	return v.Unmark(pgdata)
}

// takeOff takes the mark off the folder pgdata, on the disk too.
func takeOff(pgdata string) error {
	if err := removeMark(pgdata); err != nil {
		return fmt.Errorf("taking the mark off %s: %w", pgdata, err)
	}
	return syncDir(pgdata)
}

// removeMarker removes the marker in the volume's root alone.
func (v *Volume) removeMarker() error {
	if err := os.Remove(filepath.Join(v.root, markerName)); err != nil {
		return err
	}
	return syncDir(v.root)
}

// CheckWhole returns an error when the first start that made the database
// in pgdata did not finish, by the mark on pgdata. It is called once
// LockFolder has taken pgdata: one that is still at work holds it.
func (*Volume) CheckWhole(pgdata string) error {
	marked, err := hasMark(pgdata)
	if err != nil {
		return err
	}
	if marked {
		return unfinished(pgdata, pgdata)
	}
	return nil
}

// unfinished is the refusal of the database in pgdata when a first start
// there did not finish. folders are those to empty. Nothing tells the first
// start's database from one that was restored after the folder was emptied,
// with no start in between, or that a container with another root volume
// made there: so the line says what keeps that one, before it
// says to empty anything.
func unfinished(pgdata, folders string) error {
	return fmt.Errorf("the first start on this volume did not finish, and the database it left is not whole. "+
		"If you have restored or made a database in %s since, do not empty it: move all that is in it to a new folder beside it, and set PGDATA to that one. "+
		"If not, empty %s, and start again: %s", pgdata, folders, restored)
}

// RemoveStaleLocks removes the two lock files a server that was killed
// leaves: its process ID in pgdata, and its socket's in socketDir. A new
// container has process IDs of its own, so the ID in either can be another
// process's by now, and PostgreSQL would not start. It is called once
// LockFolder and LockData have taken pgdata, and with no server started, so
// no server that the locks reach is using them.
func RemoveStaleLocks(pgdata, socketDir string) error {
	for _, name := range []string{
		filepath.Join(pgdata, "postmaster.pid"),
		filepath.Join(socketDir, ".s.PGSQL.5432.lock"),
	} {
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// unreadable is err, where it hides whether a database is there.
func unreadable(err error) error {
	return fmt.Errorf("uid %d cannot tell whether a database is there: %w. %s", uid, err, foreign)
}

// find looks for a database in dir and up to depth folders below it, and
// returns the first folder that holds one, with its major. It follows a
// symbolic link to a folder. A folder it cannot read is an error, since a
// database may be in it.
func find(dir string, depth int) (folder, major string, err error) {
	major, err = version(dir)
	if err != nil || major != "" {
		return dir, major, err
	}
	if depth == 0 {
		return "", "", nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "", unreadable(err)
	}
	for _, e := range entries {
		// A new ext4 disk has lost+found, which is root's alone
		if e.Name() == "lost+found" {
			continue
		}
		name := filepath.Join(dir, e.Name())
		info, err := os.Stat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue // a link that leads nowhere
		} else if err != nil {
			return "", "", unreadable(err)
		}
		if !info.IsDir() {
			continue
		}
		folder, major, err = find(name, depth-1)
		if err != nil || major != "" {
			return folder, major, err
		}
	}
	return "", "", nil
}

// version returns the major version of the database in dir, and nothing
// when dir holds none.
func version(dir string) (string, error) {
	text, err := os.ReadFile(filepath.Join(dir, versionName)) //nolint:gosec // G304: one name, in a folder of the volume
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", unreadable(err)
	}
	return strings.TrimSpace(string(text)), nil
}

// syncDir puts the names in dir on the disk.
func syncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // G304: the volume's root
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
