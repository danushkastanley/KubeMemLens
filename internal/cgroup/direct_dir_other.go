//go:build !linux

package cgroup

// openDirectDir has no implementation off Linux, where there is no cgroup
// file system to read; ParseDirectory reads through os.Root instead.
func openDirectDir(string) (cgroupDir, bool) {
	return nil, false
}
