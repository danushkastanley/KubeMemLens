package cgroup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

// The walk used to be filepath.WalkDir. walkDirectories must reach the same
// entries in the same order and report the same errors; the one approved
// difference is that it gives no path for an entry that is not a directory,
// which the walker's visit function never used. These tests keep WalkDir as
// the reference.

type walkCall struct {
	Path     string
	NilEntry bool
	IsDir    bool
	Err      string
}

var errStopWalk = errors.New("stop")

// recordWalk runs walk over root and records its calls. With blankFiles it
// drops the path of every entry below root that is not a directory, which is
// the approved difference. stopAt, when positive, makes the visit function
// fail at that call.
func recordWalk(walk func(string, fs.WalkDirFunc) error, root string, blankFiles bool, stopAt int) ([]walkCall, error) {
	var calls []walkCall
	err := walk(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if blankFiles && entry != nil && !entry.IsDir() && walkErr == nil && path != root {
			path = ""
		}
		call := walkCall{Path: path, NilEntry: entry == nil}
		if entry != nil {
			call.IsDir = entry.IsDir()
		}
		if walkErr != nil {
			call.Err = walkErr.Error()
		}
		calls = append(calls, call)
		if stopAt > 0 && len(calls) == stopAt {
			return errStopWalk
		}
		return nil
	})
	return calls, err
}

func requireSameWalk(t *testing.T, root string) int {
	t.Helper()
	want, wantErr := recordWalk(filepath.WalkDir, root, true, 0)
	got, gotErr := recordWalk(walkDirectories, root, false, 0)
	if !reflect.DeepEqual(got, want) || fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
		t.Fatalf("walkDirectories(%q) differs from filepath.WalkDir\n got: %v, %+v\nwant: %v, %+v", root, gotErr, got, wantErr, want)
	}
	for _, stopAt := range []int{1, 2, len(want) / 2, len(want)} {
		if stopAt < 1 {
			continue
		}
		want, wantErr := recordWalk(filepath.WalkDir, root, true, stopAt)
		got, gotErr := recordWalk(walkDirectories, root, false, stopAt)
		if !reflect.DeepEqual(got, want) || !errors.Is(gotErr, errStopWalk) != !errors.Is(wantErr, errStopWalk) {
			t.Fatalf("walkDirectories(%q) stopped at call %d differs from filepath.WalkDir\n got: %v, %+v\nwant: %v, %+v", root, stopAt, gotErr, got, wantErr, want)
		}
	}
	directories := 0
	for _, call := range want {
		if call.IsDir {
			directories++
		}
	}
	return directories
}

// walkerResult runs a whole Walker with the given walk. The parse function
// stands in for reading a cgroup: it records the order of its calls, fails
// for some directories as a vanished or an unreadable cgroup does, and can
// cancel the walk part of the way through.
func walkerResult(root string, walk func(string, fs.WalkDirFunc) error, cancelAt int) ([]Entry, string, []string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var parsed []string
	parse := func(name, dir string) (model.MemoryBreakdown, error) {
		parsed = append(parsed, dir)
		if cancelAt > 0 && len(parsed) == cancelAt {
			cancel()
		}
		switch len(dir) % 5 {
		case 0:
			return model.MemoryBreakdown{}, fmt.Errorf("read memory.current: %w", fs.ErrNotExist)
		case 1:
			return model.MemoryBreakdown{}, errors.New("unreadable")
		}
		return model.MemoryBreakdown{Name: name}, nil
	}
	entries, err := Walker{Root: root, parse: parse, walk: walk}.WalkContext(ctx)
	return entries, fmt.Sprint(err), parsed
}

func requireSameWalker(t *testing.T, root string) {
	t.Helper()
	for _, cancelAt := range []int{0, 1, 3} {
		wantEntries, wantErr, wantParsed := walkerResult(root, filepath.WalkDir, cancelAt)
		gotEntries, gotErr, gotParsed := walkerResult(root, nil, cancelAt)
		if !reflect.DeepEqual(gotEntries, wantEntries) || gotErr != wantErr || !reflect.DeepEqual(gotParsed, wantParsed) {
			t.Fatalf("Walker over %q (cancel at parse %d) differs from the filepath.WalkDir walker\n got: %d entries, %d parsed, error %s\nwant: %d entries, %d parsed, error %s",
				root, cancelAt, len(gotEntries), len(gotParsed), gotErr, len(wantEntries), len(wantParsed), wantErr)
		}
	}
}

// buildWalkTree writes a random tree shaped like a kubelet cgroup hierarchy,
// with what a real one adds: many files per directory, files named like
// directories, symbolic links to directories, directories without memory
// files, and directories that cannot be listed.
func buildWalkTree(t *testing.T, rng *rand.Rand, dir string, depth int, locked *[]string) {
	t.Helper()
	hex := func(n int) string {
		const digits = "0123456789abcdef"
		b := make([]byte, n)
		for i := range b {
			b[i] = digits[rng.Intn(len(digits))]
		}
		return string(b)
	}
	names := []string{
		"kubepods.slice", "kubelet.slice", "kubelet-kubepods-burstable.slice", "system.slice", "init.scope", "zz",
		"kubelet-kubepods-burstable-pod" + hex(8) + "_" + hex(4) + "_" + hex(4) + "_" + hex(4) + "_" + hex(12) + ".slice",
		"pod" + hex(32), "cri-containerd-" + hex(64) + ".scope", hex(64), "docker-" + hex(64) + ".scope",
	}
	if rng.Intn(4) > 0 {
		writeFile(t, dir, "memory.current", "1\n")
		if rng.Intn(6) > 0 {
			writeFile(t, dir, "memory.stat", "anon 1\n")
		} else if rng.Intn(2) == 0 {
			if err := os.Mkdir(filepath.Join(dir, "memory.stat"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := rng.Intn(6); i > 0; i-- {
		writeFile(t, dir, fmt.Sprintf("cpu.stat.%d", i), "x\n")
	}
	if rng.Intn(5) == 0 {
		writeFile(t, dir, "cri-containerd-"+hex(64)+".scope.file", "not a directory\n")
	}
	var children []string
	if depth > 0 {
		rng.Shuffle(len(names), func(i, j int) { names[i], names[j] = names[j], names[i] })
		for _, name := range names[:rng.Intn(4)] {
			child := filepath.Join(dir, name)
			if err := os.Mkdir(child, 0o755); err != nil {
				t.Fatal(err)
			}
			children = append(children, child)
			buildWalkTree(t, rng, child, depth-1, locked)
		}
	}
	if len(children) > 0 && rng.Intn(3) == 0 {
		if err := os.Symlink(children[0], filepath.Join(dir, "link-"+hex(64))); err != nil {
			t.Fatal(err)
		}
	}
	if len(children) > 0 && rng.Intn(6) == 0 && os.Geteuid() != 0 {
		*locked = append(*locked, children[len(children)-1])
	}
}

func TestWalkDirectoriesMatchesWalkDir(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	directories := 0
	for tree := 0; tree < 150; tree++ {
		root := filepath.Join(t.TempDir(), "root")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		var locked []string
		buildWalkTree(t, rng, root, 5, &locked)
		for _, dir := range locked {
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		}
		directories += requireSameWalk(t, root)
		requireSameWalk(t, root+string(os.PathSeparator))
		requireSameWalker(t, root)
	}
	if directories < 1000 {
		t.Fatalf("the generated trees held only %d directories; the comparison proves little", directories)
	}
}

func TestWalkDirectoriesMatchesWalkDirForUnusualRoots(t *testing.T) {
	base := t.TempDir()
	tree := filepath.Join(base, "tree")
	writeCgroupFiles(t, filepath.Join(tree, "kubepods", "pod"+testPodUID, testContainerID), 100, 60)
	writeCgroupFiles(t, filepath.Join(tree, "other", strings.Repeat("ab", 32)), 100, 60)
	file := filepath.Join(base, "file")
	writeFile(t, base, "file", "x")
	link := filepath.Join(base, "link")
	if err := os.Symlink(tree, link); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{tree, file, link, filepath.Join(base, "missing"), filepath.Join(tree, "other")} {
		requireSameWalk(t, root)
		requireSameWalker(t, root)
	}
	t.Chdir(tree)
	for _, root := range []string{".", "kubepods", "./other"} {
		requireSameWalk(t, root)
		requireSameWalker(t, root)
	}
}
