//go:build linux

package cgroup

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

// directDir must return what reading the same directory through os.Root
// returns: the same bytes, the same "could it be opened" answer and the same
// error. There are no approved differences. These tests keep the os.Root
// reader as the reference.

func describeRead(data []byte, opened bool, err error) string {
	return fmt.Sprintf("%d bytes (%x...), opened=%v, error=%v, notExist=%v, noDevice=%v",
		len(data), data[:min(len(data), 8)], opened, err, errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENODEV))
}

func requireSameRead(t *testing.T, dir, name string, limit int64) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	wantData, wantOpened, wantErr := readWholeFS(root.FS(), name, limit)

	direct, ok := openDirectDir(dir)
	if !ok {
		t.Fatalf("openDirectDir(%q) failed for a directory os.Root opened", dir)
	}
	defer direct.Close()
	gotData, gotOpened, gotErr := readWhole(direct, name, limit)

	want, got := describeRead(wantData, wantOpened, wantErr), describeRead(gotData, gotOpened, gotErr)
	if got != want || !bytes.Equal(gotData, wantData) || (gotData == nil) != (wantData == nil) {
		t.Fatalf("read %q with limit %d differs from os.Root\n got: %s\nwant: %s", name, limit, got, want)
	}
}

func TestDirectDirReadsWhatRootReads(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "cgroup")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1))
	names := []string{"missing", "", ".", "..", "sub", "sub/inner", "../outside", "link-in", "link-out", "link-dangling", "link-dir", "unreadable"}
	for _, size := range []int{0, 1, 4, 5, 6, 4095, 4096, 4097, 4098, readScratchBytes - 1, readScratchBytes, readScratchBytes + 1, maxCgroupFileBytes, maxCgroupFileBytes + 1, maxCgroupFileBytes + 2} {
		name := fmt.Sprintf("file-%d", size)
		data := make([]byte, size)
		rng.Read(data)
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	writeFile(t, dir, "sub/inner", "inner\n")
	writeFile(t, base, "outside", "outside\n")
	writeFile(t, dir, "unreadable", "secret\n")
	if err := os.Chmod(filepath.Join(dir, "unreadable"), 0); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"link-in": "file-5", "link-out": "../outside", "link-dangling": "nowhere", "link-dir": "sub"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		for _, limit := range []int64{-1, 0, 1, 5, maxIOPressureBytes + 1, readScratchBytes, readScratchBytes + 1, maxCgroupFileBytes + 1} {
			requireSameRead(t, dir, name, limit)
		}
	}
}

func TestDirectDirReadsDoNotShareABuffer(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "first", "first")
	writeFile(t, dir, "second", "SECOND")
	direct, ok := openDirectDir(dir)
	if !ok {
		t.Fatal("openDirectDir failed")
	}
	defer direct.Close()
	first, _, _ := readWhole(direct, "first", 64)
	_, _, _ = readWhole(direct, "second", 64)
	if string(first) != "first" {
		t.Fatalf("an earlier read changed to %q after a later one", first)
	}
}

// The real file system, where it is mounted: files whose content does not
// change between two reads must read the same both ways, and a whole cgroup
// must parse or fail alike.
func TestDirectDirOnTheRealCgroupFileSystem(t *testing.T) {
	const dir = "/sys/fs/cgroup"
	if _, err := os.Stat(filepath.Join(dir, "cgroup.controllers")); err != nil {
		t.Skip("no cgroup v2 file system at /sys/fs/cgroup")
	}
	for _, name := range []string{"cgroup.controllers", "cgroup.subtree_control", "cgroup.type", "cgroup.max.depth", "memory.max", "memory.min", "memory.high", "cpu.max", "pids.max", "memory.oom.group", "no.such.file"} {
		requireSameRead(t, dir, name, maxCgroupFileBytes+1)
	}
	_, directErr := ParseDirectory("real", dir)
	_, rootErr := parseDirectoryRoot("real", dir)
	if fmt.Sprint(directErr) != fmt.Sprint(rootErr) {
		t.Fatalf("ParseDirectory(%s) error = %v, through os.Root = %v", dir, directErr, rootErr)
	}
}

// Whole directories: ParseDirectory takes the direct reader on Linux and must
// give the breakdown, or the error, that the os.Root path gives.
func TestParseDirectoryMatchesRootReader(t *testing.T) {
	files := map[string]string{
		"memory.current":       "1048576\n",
		"memory.stat":          "anon 4096\nfile 8192\nkernel 100\nslab 50\nshmem 1\nfile_mapped 2\nfile_dirty 3\nfile_writeback 4\nsock 5\nactive_file 6\ninactive_file 7\n",
		"memory.events":        "low 0\nhigh 1\nmax 2\noom 3\noom_kill 4\noom_group_kill 5\n",
		"memory.events.local":  "low 0\nhigh 0\nmax 1\noom 1\noom_kill 1\n",
		"memory.max":           "2097152\n",
		"memory.high":          "max\n",
		"memory.min":           "0\n",
		"memory.low":           "0\n",
		"memory.peak":          "1500000\n",
		"memory.swap.current":  "0\n",
		"memory.swap.max":      "max\n",
		"memory.zswap.current": "0\n",
		"memory.zswap.max":     "max\n",
		"memory.oom.group":     "0\n",
		"memory.pressure":      "some avg10=0.00 avg60=0.00 avg300=0.00 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=2\n",
		"io.pressure":          "some avg10=0.00 avg60=0.00 avg300=0.00 total=3\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=4\n",
		"cpu.pressure":         "some avg10=0.00 avg60=0.00 avg300=0.00 total=5\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=6\n",
		"cpu.max":              "10000 100000\n",
		"cpu.stat":             "usage_usec 10\nuser_usec 6\nsystem_usec 4\nnr_periods 9\nnr_throttled 3\nthrottled_usec 7\n",
	}
	var names []string
	for name := range files {
		names = append(names, name)
	}
	rng := rand.New(rand.NewSource(2))
	parsed := 0
	for round := 0; round < 400; round++ {
		dir := filepath.Join(t.TempDir(), "c")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			content := files[name]
			switch roll := rng.Intn(150); {
			case round == 0:
			case roll == 0:
				continue
			case roll == 1:
				content = ""
			case roll == 2:
				content = "garbage \x00\n"
			case roll == 3:
				content = strings.Repeat(content, maxCgroupFileBytes/len(content)+2)
			case roll == 4:
				content = strings.Repeat(content, readScratchBytes/len(content)+2)
			case roll == 5:
				if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
					t.Fatal(err)
				}
				continue
			case roll == 6:
				if err := os.Symlink("memory.current", filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrExist) {
					t.Fatal(err)
				}
				continue
			}
			writeFile(t, dir, name, content)
		}
		got, gotErr := ParseDirectory("c", dir)
		want, wantErr := parseDirectoryRoot("c", dir)
		if !reflect.DeepEqual(got, want) || fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
			t.Fatalf("round %d: ParseDirectory differs from the os.Root reader\n got: %v, %+v\nwant: %v, %+v", round, gotErr, got, wantErr, want)
		}
		if gotErr == nil {
			parsed++
		}
	}
	if parsed < 100 {
		t.Fatalf("only %d of 400 generated directories parsed; the comparison proves little", parsed)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	_, gotErr := ParseDirectory("c", missing)
	_, wantErr := parseDirectoryRoot("c", missing)
	if gotErr == nil || fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
		t.Fatalf("ParseDirectory of a missing directory = %v, through os.Root = %v", gotErr, wantErr)
	}
}
