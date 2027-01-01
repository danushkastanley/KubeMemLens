package cgroup

import (
	"io/fs"
	"os"
	"path/filepath"
)

// walkDirectories calls visit for root and for every directory below it, in
// the order filepath.WalkDir reaches them. A directory that cannot be listed
// is reported as WalkDir reports it, by a second call that carries the error,
// and whatever could be listed is still walked.
//
// It differs from WalkDir in one way: anything that is not a directory is
// visited with an empty path. A cgroup directory holds about seventy
// interface files and the walk wants none of them; building and cleaning a
// path for each was a third of what a scan allocated on a node with 1,700
// containers. The call itself stays, so a visit function that stops the walk
// stops it at the same entry as before.
//
// visit must not return fs.SkipDir or fs.SkipAll.
func walkDirectories(root string, visit fs.WalkDirFunc) error {
	info, err := os.Lstat(root)
	if err != nil {
		return visit(root, nil, err)
	}
	return walkDirectory(root, fs.FileInfoToDirEntry(info), visit)
}

func walkDirectory(path string, entry fs.DirEntry, visit fs.WalkDirFunc) error {
	if err := visit(path, entry, nil); err != nil || !entry.IsDir() {
		return err
	}
	children, err := os.ReadDir(path)
	if err != nil {
		if err := visit(path, entry, err); err != nil {
			return err
		}
	}
	for _, child := range children {
		if !child.IsDir() {
			if err := visit("", child, nil); err != nil {
				return err
			}
			continue
		}
		if err := walkDirectory(filepath.Join(path, child.Name()), child, visit); err != nil {
			return err
		}
	}
	return nil
}
