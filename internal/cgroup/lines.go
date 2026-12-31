package cgroup

import (
	"bufio"
	"bytes"
)

// lines walks the lines of a cgroup interface file that is already in memory.
// It splits exactly as bufio.Scanner with bufio.ScanLines does, including its
// 64 KiB line limit, without allocating a buffer for each file: an agent
// parses about fifteen small files per cgroup on every scan.
type lines struct {
	rest []byte
}

// next returns the next line without its line ending. It reports false at the
// end of the data, and bufio.ErrTooLong for a line the scanner would refuse.
func (l *lines) next() ([]byte, bool, error) {
	if len(l.rest) == 0 {
		return nil, false, nil
	}
	line := l.rest
	if end := bytes.IndexByte(l.rest, '\n'); end >= 0 {
		line, l.rest = l.rest[:end], l.rest[end+1:]
	} else {
		l.rest = nil
	}
	if len(line) >= bufio.MaxScanTokenSize {
		l.rest = nil
		return nil, false, bufio.ErrTooLong
	}
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	return line, true, nil
}
