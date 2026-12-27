package cgroup

import (
	"bytes"
	"errors"
	"io"
	"io/fs"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

// zeroFullLine stands in for the full line of a cpu.pressure file from a
// kernel before 5.13, which printed only the some line.
const zeroFullLine = "full avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"

// ParseCPUPressure parses cpu.pressure with the grammar of io.pressure. A file
// with a some line and no full line is accepted, because older kernels wrote
// it so; its full values are then zero, which the kernel also reports for the
// whole system on newer kernels. Nothing else is relaxed.
func ParseCPUPressure(data []byte) (model.PSIReading, error) {
	if !bytes.HasPrefix(data, []byte("full ")) && !bytes.Contains(data, []byte("\nfull ")) {
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(bytes.Clone(data), '\n')
		}
		data = append(bytes.Clone(data), zeroFullLine...)
	}
	value, err := ParseIOPressure(data)
	if err != nil {
		return model.PSIReading{}, errors.New("invalid cpu.pressure sample")
	}
	return value, nil
}

// readPressure reads one pressure file. Like readIOPressure it never fails
// the sample it belongs to: a missing file is unreported, an unreadable one
// unavailable, and one that does not parse invalid.
func readPressure(fsys fs.FS, name string, parse func([]byte) (model.PSIReading, error)) model.PSIReading {
	file, err := fsys.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return model.PSIReading{State: model.IOUnreported}
	}
	if err != nil {
		return model.PSIReading{State: model.IOUnavailable}
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxIOPressureBytes+1))
	if err != nil {
		return model.PSIReading{State: model.IOUnavailable}
	}
	value, err := parse(data)
	if err != nil {
		return model.PSIReading{State: model.IOInvalid}
	}
	return value
}

// readCPUPressure reads a cgroup's cpu.pressure.
func readCPUPressure(fsys fs.FS) model.PSIReading {
	return readPressure(fsys, "cpu.pressure", ParseCPUPressure)
}

// ReadNodePressure reads the three pressure files of the root cgroup, given
// as fsys. They carry the same values as /proc/pressure, through the mount
// the agent already has (ADR 0042).
func ReadNodePressure(fsys fs.FS) model.NodePressure {
	return model.NodePressure{
		Memory: readPressure(fsys, "memory.pressure", ParseIOPressure),
		CPU:    readCPUPressure(fsys),
		IO:     readPressure(fsys, "io.pressure", ParseIOPressure),
	}
}
