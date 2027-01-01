package cgroup

import "io/fs"

// cgroupDir is one open cgroup directory.
type cgroupDir interface {
	fs.FS
	Close() error
}
