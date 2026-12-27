package model

import "errors"

// PSIReading is one cgroup's pressure stall file: memory.pressure,
// cpu.pressure or io.pressure. The shape was first written for I/O, so it
// keeps that type; this is its name wherever the resource is not I/O.
type PSIReading = IOPressure

// NodePressure is the root cgroup's three pressure files, which report for
// the whole Node what /proc/pressure does (ADR 0042). Each resource has its
// own state: one file can be missing or unreadable while the others are read.
// The zero value means nothing was read. At Node level the kernel reports no
// full stall for CPU, so CPU.Full is zero and proves nothing.
type NodePressure struct {
	Memory PSIReading `json:"memory,omitzero"`
	CPU    PSIReading `json:"cpu,omitzero"`
	IO     PSIReading `json:"io,omitzero"`
}

func (p NodePressure) Validate() error {
	for _, reading := range []PSIReading{p.Memory, p.CPU, p.IO} {
		if reading.Validate() != nil {
			return errors.New("invalid Node pressure observation")
		}
	}
	return nil
}

// Known reports whether any of the three files was read.
func (p NodePressure) Known() bool {
	return p.Memory.State == IOAvailable || p.CPU.State == IOAvailable || p.IO.State == IOAvailable
}
