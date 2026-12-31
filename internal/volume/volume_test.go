// SPDX-License-Identifier: BSD-2-Clause
// SPDX-FileCopyrightText: 2026 Aryan Ameri <github@aryan.ameri.coffee>

package volume

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// major is the image's major version in these tests.
const major = "19"

// data is where the data directory is under the volume's root.
const data = "19/docker"

// TestMounted reads tables of mounts as /proc/self/mountinfo gives them.
func TestMounted(t *testing.T) {
	t.Parallel()
	const root = "/var/lib/postgresql"
	const other = "600 599 0:50 / / ro,relatime - overlay overlay rw,lowerdir=/a\n" +
		"601 600 0:51 / /tmp rw,nosuid,nodev,noexec - tmpfs tmpfs rw\n"
	at := func(point string) string {
		return other + "602 600 254:1 /volumes/x/_data " + point + " rw,relatime master:1 - ext4 /dev/vda1 rw\n"
	}
	for _, c := range []struct {
		name, mountinfo string
		want            []string // what the error holds; none for no error
	}{
		{"mounted", at(root), nil},
		{"mounted, and the old path too", at(root) + at(root+"/data"), nil},
		{"not mounted", other, []string{"mount a volume at " + root}},
		{"a folder beside it", at(root + "-wal"), []string{"mount a volume at " + root}},
		{"the old path alone", at(root + "/data"), []string{"mounted at " + root + "/data", "mount it at " + root}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			wantError(t, Mounted(root, strings.NewReader(c.mountinfo)), c.want...)
		})
	}
}

// TestOpen takes the lock of a volume once, and holds it after the garbage
// collector has run with nothing left that points to the first Volume.
func TestOpen(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if _, err := Open(root); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err := Open(root)
		wantError(t, err, "another container is using this volume", root)
		runtime.GC()
	}
}

// TestLockData holds the database, by its folder and by its PG_VERSION
// alike, against a second container with a volume of its own, for as long
// as the process lives.
func TestLockData(t *testing.T) {
	t.Parallel()
	pgdata := t.TempDir()
	write(t, filepath.Join(pgdata, "PG_VERSION"), "19\n")
	for name, take := range map[string]func(*Volume, string) error{
		"the folder": (*Volume).LockFolder, "PG_VERSION": (*Volume).LockData,
	} {
		if err := take(open(t), pgdata); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for range 2 {
			wantError(t, take(open(t), pgdata), "another container is using this database", pgdata)
			runtime.GC()
		}
	}
}

// TestNewFolder makes the folder of a new database and locks it. It takes
// an empty one that is there, and neither one another container has nor one
// with a file in it, which can be a database made a moment ago.
func TestNewFolder(t *testing.T) {
	t.Parallel()
	v := open(t)
	pgdata := filepath.Join(v.root, "19", "docker")
	if err := v.NewFolder(pgdata); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(pgdata); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the folder is %v, %v, want mode 0700", info, err)
	}
	wantError(t, open(t).NewFolder(pgdata), "another container is using this database", pgdata)
	if err := open(t).NewFolder(t.TempDir()); err != nil {
		t.Errorf("an empty folder: %v", err)
	}
	used := t.TempDir()
	write(t, filepath.Join(used, "PG_VERSION"), "19\n")
	wantError(t, open(t).NewFolder(used), used, "PGDATA")
}

// TestOpenNotWritable refuses a volume the image's user cannot write to,
// whether it holds the lock's file already or not.
func TestOpenNotWritable(t *testing.T) {
	t.Parallel()
	fresh, used := t.TempDir(), t.TempDir()
	write(t, filepath.Join(used, ".divbast-lock"), "")
	for _, root := range []string{fresh, used} {
		lockDown(t, root, 0o500)
		_, err := Open(root)
		wantError(t, err, root, "65532")
	}
}

// TestCheck finds a database wherever a volume can hold one. In the files
// and in what the error holds, a path is under the volume's root.
func TestCheck(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		files  map[string]string
		pgdata string // data when empty
		first  bool
		want   []string // what the error holds; none for no error
	}{
		{name: "empty", first: true},
		{name: "a new disk", files: map[string]string{"lost+found/x": ""}, first: true},
		{name: "this major", files: map[string]string{data + "/PG_VERSION": "19\n"}},
		{
			name: "this major, beside an older one",
			files: map[string]string{
				data + "/PG_VERSION": "19\n", "18/docker/PG_VERSION": "18\n",
			},
		},
		{
			name: "another major", files: map[string]string{data + "/PG_VERSION": "18\n"},
			want: []string{"/" + data, "PostgreSQL 18", "README", "#upgrading"},
		},
		{
			name: "in the root", files: map[string]string{"PG_VERSION": "17\n", "base/1/PG_VERSION": "17\n"},
			want: []string{" holds a database of PostgreSQL 17", "#upgrading"},
		},
		{
			name: "in data", files: map[string]string{"data/PG_VERSION": "16\n"},
			want: []string{"/data holds", "PostgreSQL 16", "#upgrading"},
		},
		{
			name: "in data/pgdata", files: map[string]string{"data/pgdata/PG_VERSION": "15\n"},
			want: []string{"/data/pgdata holds", "PostgreSQL 15", "#upgrading"},
		},
		{
			name: "in the older major's folder", files: map[string]string{"18/docker/PG_VERSION": "18\n"},
			want: []string{"/18/docker holds", "PostgreSQL 18", "#upgrading"},
		},
		{
			name: "this major, elsewhere", files: map[string]string{"data/PG_VERSION": "19\n"},
			want: []string{"/data holds", "PostgreSQL 19", "set PGDATA to"},
		},
		{name: "PGDATA is elsewhere", pgdata: "../elsewhere", want: []string{"PGDATA", "elsewhere"}},
		{name: "PGDATA is the root", pgdata: ".", want: []string{"PGDATA"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			v := open(t)
			for name, text := range c.files {
				write(t, filepath.Join(v.root, name), text)
			}
			if c.pgdata == "" {
				c.pgdata = data
			}
			first, err := v.Check(filepath.Join(v.root, c.pgdata), major)
			if first != c.first {
				t.Errorf("first is %v, want %v", first, c.first)
			}
			wantError(t, err, c.want...)
		})
	}
}

// TestCheckLinks finds a database behind a symbolic link to its folder, and
// passes over a link that leads nowhere.
func TestCheckLinks(t *testing.T) {
	t.Parallel()
	v, elsewhere := open(t), t.TempDir()
	write(t, filepath.Join(elsewhere, "PG_VERSION"), "18\n")
	for _, c := range []struct {
		link, target string
		first        bool
		want         []string
	}{
		{"a", filepath.Join(elsewhere, "gone"), true, nil},
		{"b", elsewhere, false, []string{"/b holds", "PostgreSQL 18"}},
	} {
		if err := os.Symlink(c.target, filepath.Join(v.root, c.link)); err != nil {
			t.Fatal(err)
		}
		first, err := v.Check(v.root+"/"+data, major)
		if first != c.first {
			t.Errorf("with a link to %s, first is %v, want %v", c.target, first, c.first)
		}
		wantError(t, err, c.want...)
	}
}

// TestCheckUnreadable refuses a folder that may hold a database, but that
// the image's user cannot look into, as after a move from an image with
// another user. The folder a new disk has for itself is no such folder.
func TestCheckUnreadable(t *testing.T) {
	t.Parallel()
	v := open(t)
	for _, c := range []struct{ dir, want string }{{"lost+found", ""}, {"data", "/data"}} {
		dir := filepath.Join(v.root, c.dir)
		write(t, filepath.Join(dir, "x"), "")
		lockDown(t, dir, 0)
		first, err := v.Check(v.root+"/"+data, major)
		if c.want == "" {
			wantError(t, err)
			continue
		}
		wantError(t, err, c.want, "65532")
		if first {
			t.Error("the volume passes for an empty one")
		}
	}
}

// TestMarker checks a volume whose first start did not finish: it is
// refused while the data directory holds anything, and is a new volume
// once that is empty or gone.
func TestMarker(t *testing.T) {
	t.Parallel()
	for _, wal := range []string{"", "/var/lib/postgresql-wal/x"} {
		for _, left := range []string{"nothing", "an empty folder"} {
			v := open(t)
			pgdata := v.root + "/" + data
			marker := filepath.Join(v.root, ".divbast-first-start")
			if err := os.MkdirAll(pgdata, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := v.Mark(pgdata, wal); err != nil {
				t.Fatal(err)
			}
			// As initdb leaves it when it is cut short
			write(t, filepath.Join(pgdata, "PG_VERSION"), "19\n")
			_, err := v.Check(pgdata, major)
			wantError(t, err, "restored or made a database in "+pgdata+" since, do not empty it", "empty "+pgdata, wal)
			if _, err = os.Stat(marker); err != nil {
				t.Errorf("a refusal took the marker away: %v", err)
			}
			// One that another container runs is not spoken of as one to empty
			if err = open(t).LockFolder(pgdata); err != nil {
				t.Fatal(err)
			}
			_, err = v.Check(pgdata, major)
			wantError(t, err, "another container is using this database", pgdata)

			if err = os.RemoveAll(pgdata); err != nil {
				t.Fatal(err)
			}
			if left == "an empty folder" {
				if err = os.Mkdir(pgdata, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			first, err := v.Check(pgdata, major)
			wantError(t, err)
			if _, err := os.Stat(marker); !first || !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("with %s left: first is %v, and the marker: %v", left, first, err)
			}
		}
	}
}

// TestMarkerFolderOfRoot has the marker name an empty folder that the image's
// user cannot write to. Docker leaves one where it mounted a volume that is
// not mounted any more. It never had a mark, so there is none to take off.
// Shows nothing on a Mac, where a folder never has a mark.
func TestMarkerFolderOfRoot(t *testing.T) {
	t.Parallel()
	v := open(t)
	left := filepath.Join(v.root, "19", "docker")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(v.root, ".divbast-first-start"), `{"data":"`+left+`"}`)
	lockDown(t, left, 0o500)
	first, err := v.Check(filepath.Join(v.root, "db"), major)
	wantError(t, err)
	if !first {
		t.Error("the volume passes for one with a database")
	}
}

// TestMarkerUnreadable names the marker and the database's folder, and
// what keeps a restored database.
func TestMarkerUnreadable(t *testing.T) {
	t.Parallel()
	v := open(t)
	marker := filepath.Join(v.root, ".divbast-first-start")
	write(t, marker, "{")
	pgdata := v.root + "/" + data
	_, err := v.Check(pgdata, major)
	wantError(t, err, marker, "restored or made a database in "+pgdata+" since", "empty "+pgdata)
}

// TestMarkerMoved does what the refusal says keeps a restored database: it
// moves the files to a new folder, and sets PGDATA to that.
func TestMarkerMoved(t *testing.T) {
	t.Parallel()
	v := open(t)
	old, kept := v.root+"/19/docker", v.root+"/19/restored"
	write(t, filepath.Join(old, "PG_VERSION"), "19\n")
	write(t, filepath.Join(kept, "x"), "")
	if err := v.Mark(old, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(old, "PG_VERSION"), filepath.Join(kept, "PG_VERSION")); err != nil {
		t.Fatal(err)
	}
	first, err := v.Check(kept, major)
	wantError(t, err)
	if first {
		t.Error("the restored database passes for none")
	}
}

// TestUnmark ends a first start: the database is then like any other.
func TestUnmark(t *testing.T) {
	t.Parallel()
	v := open(t)
	pgdata := v.root + "/" + data
	write(t, filepath.Join(pgdata, "PG_VERSION"), "19\n")
	if err := errors.Join(v.Mark(pgdata, ""), v.Unmark(pgdata)); err != nil {
		t.Fatal(err)
	}
	first, err := v.Check(pgdata, major)
	wantError(t, err)
	if first {
		t.Error("a volume with a database passes for an empty one")
	}
}

// TestUnmarkEmpty takes the marks away once a first start has failed, when
// it has left nothing in the folder, and only then.
func TestUnmarkEmpty(t *testing.T) {
	t.Parallel()
	for _, left := range []string{"", "x"} {
		v := open(t)
		pgdata := t.TempDir()
		if err := v.Mark(pgdata, ""); err != nil {
			t.Fatal(err)
		}
		if left != "" {
			write(t, filepath.Join(pgdata, left), "")
		}
		if err := v.UnmarkEmpty(pgdata); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(filepath.Join(v.root, ".divbast-first-start"))
		if gone := errors.Is(err, fs.ErrNotExist); gone != (left == "") {
			t.Errorf("with %q left, the marker is gone: %v", left, gone)
		}
		// Shows nothing on a Mac, where a folder never has a mark
		if marked, err := hasMark(pgdata); err != nil || marked && left == "" {
			t.Errorf("with %q left, the folder has a mark: %v, %v", left, marked, err)
		}
	}
}

// TestRemoveStaleLocks removes both lock files and nothing else, and has
// nothing to do where there are none.
func TestRemoveStaleLocks(t *testing.T) {
	t.Parallel()
	data, sockets := t.TempDir(), t.TempDir()
	for _, name := range []string{
		filepath.Join(data, "postmaster.pid"), filepath.Join(data, "PG_VERSION"),
		filepath.Join(sockets, ".s.PGSQL.5432.lock"), filepath.Join(sockets, "other"),
	} {
		write(t, name, "1\n")
	}
	for range 2 {
		if err := RemoveStaleLocks(data, sockets); err != nil {
			t.Fatal(err)
		}
	}
	var left []string
	for _, dir := range []string{data, sockets} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			left = append(left, e.Name())
		}
	}
	if want := []string{"PG_VERSION", "other"}; !slices.Equal(left, want) {
		t.Errorf("left %q, want %q", left, want)
	}
}

// open opens a new, empty volume.
func open(t *testing.T) *Volume {
	t.Helper()
	v, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// write writes text to the file name, and makes its folders.
func write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// lockDown gives dir a mode its owner cannot use it with, until t ends.
func lockDown(t *testing.T, dir string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a folder, which its owner must enter to remove it
			t.Error(err)
		}
	})
}

// wantError checks that err holds every one of want, or that there is no
// error when want is empty.
func wantError(t *testing.T, err error, want ...string) {
	t.Helper()
	if len(want) == 0 {
		if err != nil {
			t.Errorf("got the error %q, want none", err)
		}
		return
	}
	for _, w := range want {
		if err == nil || !strings.Contains(err.Error(), w) {
			t.Errorf("got the error %v, want one that holds %q", err, w)
		}
	}
}
