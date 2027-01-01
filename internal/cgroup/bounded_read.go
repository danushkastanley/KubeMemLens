package cgroup

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"sync"
)

// maxCgroupFileBytes bounds one cgroup interface file. memory.stat is the
// largest the agent reads and is a few kilobytes.
const maxCgroupFileBytes = 256 << 10

// readBounded reads a cgroup interface file of at most maxCgroupFileBytes. A
// larger file is an error, not a truncated read: parsing a prefix would report
// part of the evidence as the whole.
func readBounded(fsys fs.FS, name string) ([]byte, error) {
	data, _, err := readWhole(fsys, name, maxCgroupFileBytes+1)
	if err != nil {
		return nil, err
	}
	if len(data) > maxCgroupFileBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", name, maxCgroupFileBytes)
	}
	return data, nil
}

// wholeFileReader is a file system that reads a small file in one step,
// without an fs.File in between.
type wholeFileReader interface {
	readWhole(name string, limit int64) (data []byte, opened bool, err error)
}

// readWhole returns up to limit bytes of the file name in fsys. opened is
// false when the file could not be opened, so a caller can tell a missing
// file from one that failed while it was read.
func readWhole(fsys fs.FS, name string, limit int64) (data []byte, opened bool, err error) {
	if direct, ok := fsys.(wholeFileReader); ok {
		return direct.readWhole(name, limit)
	}
	return readWholeFS(fsys, name, limit)
}

func readWholeFS(fsys fs.FS, name string, limit int64) ([]byte, bool, error) {
	file, err := fsys.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	data, err := readAtMost(file, limit)
	return data, true, err
}

// readScratchBytes holds every interface file the agent reads in one piece;
// memory.stat, the largest, is a few kilobytes.
const readScratchBytes = 16 << 10

var readScratch = sync.Pool{New: func() any {
	buffer := make([]byte, readScratchBytes)
	return &buffer
}}

// readAtMost returns up to limit bytes of r, as io.ReadAll of an
// io.LimitReader does. It reads into a pooled buffer and returns a copy of
// exactly the bytes read, so a small file costs one allocation of its own
// size and not a chain of growing buffers.
func readAtMost(r io.Reader, limit int64) ([]byte, error) {
	limited := io.LimitReader(r, limit)
	scratch := readScratch.Get().(*[]byte)
	defer readScratch.Put(scratch)
	buffer := *scratch
	read := 0
	for read < len(buffer) {
		n, err := limited.Read(buffer[read:])
		read += n
		if err == io.EOF {
			return bytes.Clone(buffer[:read:read]), nil
		}
		if err != nil {
			return nil, err
		}
	}
	// Larger than the scratch buffer: finish as io.ReadAll would.
	rest, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	return append(bytes.Clone(buffer[:read]), rest...), nil
}
