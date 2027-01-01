//go:build linux

package cgroup

import (
	"bytes"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

// directDir reads the interface files of one cgroup directory with plain
// system calls: open, read, close.
//
// os.File does more for every file. A cgroup file can be polled, so the
// runtime registers each one with its network poller when it is opened, sets
// it non-blocking and deregisters it when it is closed. The agent reads each
// file once, to the end, and never waits on one. On a node with 1,700
// containers those extra calls were about a sixth of the agent's CPU time.
//
// Only the ordinary case is handled here: a file that opens, fits the scratch
// buffer and reads to its end, or a file that does not exist. Anything else
// is read again through os.Root, so every other result, and every error, is
// the one os.Root gives.
type directDir struct {
	path string
	fd   int
	root *os.Root
}

// openDirectDir opens dir for direct reads. It reports false when dir cannot
// be opened, and the caller then takes the os.Root path and returns its error.
func openDirectDir(dir string) (cgroupDir, bool) {
	fd, err := retryInterrupted(func() (int, error) {
		return syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	})
	if err != nil {
		return nil, false
	}
	return &directDir{path: dir, fd: fd}, true
}

func (d *directDir) Close() error {
	err := syscall.Close(d.fd)
	if d.root != nil {
		if rootErr := d.root.Close(); err == nil {
			err = rootErr
		}
	}
	return err
}

// Open opens name through os.Root. It makes directDir an fs.FS for any
// reader that does not go through readWhole.
func (d *directDir) Open(name string) (fs.File, error) {
	root, err := d.viaRoot()
	if err != nil {
		return nil, err
	}
	return root.FS().Open(name)
}

// viaRoot opens the directory as an os.Root on first use. It is opened by
// path, as ParseDirectory always opened it.
func (d *directDir) viaRoot() (*os.Root, error) {
	if d.root == nil {
		root, err := os.OpenRoot(d.path)
		if err != nil {
			return nil, err
		}
		d.root = root
	}
	return d.root, nil
}

func (d *directDir) readWhole(name string, limit int64) ([]byte, bool, error) {
	if limit <= 0 || name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return d.readWholeViaRoot(name, limit)
	}
	// O_NOFOLLOW: a symbolic link is left to os.Root, which follows one only
	// when it stays inside the directory.
	fd, err := retryInterrupted(func() (int, error) {
		return syscall.Openat(d.fd, name, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	})
	if err == syscall.ENOENT {
		return nil, false, &fs.PathError{Op: "openat", Path: name, Err: err}
	}
	if err != nil {
		return d.readWholeViaRoot(name, limit)
	}
	defer syscall.Close(fd)

	scratch := readScratch.Get().(*[]byte)
	defer readScratch.Put(scratch)
	buffer := *scratch
	if int64(len(buffer)) > limit {
		buffer = buffer[:limit]
	}
	read := 0
	for read < len(buffer) {
		n, err := retryInterrupted(func() (int, error) { return syscall.Read(fd, buffer[read:]) })
		if err != nil {
			return d.readWholeViaRoot(name, limit)
		}
		if n == 0 {
			return bytes.Clone(buffer[:read:read]), true, nil
		}
		read += n
	}
	if int64(read) == limit {
		return bytes.Clone(buffer[:read:read]), true, nil
	}
	// Larger than the scratch buffer.
	return d.readWholeViaRoot(name, limit)
}

func (d *directDir) readWholeViaRoot(name string, limit int64) ([]byte, bool, error) {
	root, err := d.viaRoot()
	if err != nil {
		return nil, false, err
	}
	return readWholeFS(root.FS(), name, limit)
}

func retryInterrupted(call func() (int, error)) (int, error) {
	for {
		n, err := call()
		if err != syscall.EINTR {
			return n, err
		}
	}
}
