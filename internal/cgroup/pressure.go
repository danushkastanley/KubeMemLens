package cgroup

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"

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

// readCPUPressureIfPresent is readCPUPressure for a container or a Pod: a
// cgroup with no cpu.pressure file carries no reading at all, so evidence
// from a kernel without PSI, and from a cgroup that has just gone, stays as
// it was before the file was read.
func readCPUPressureIfPresent(fsys fs.FS) model.PSIReading {
	reading := readCPUPressure(fsys)
	if reading.State == model.IOUnreported {
		return model.PSIReading{}
	}
	return reading
}

// ReadNodePressureDirectory reads the Node's pressure from the cgroup root at
// dir. A root that cannot be opened, or that has none of the three files,
// gives the zero value: nothing was read.
func ReadNodePressureDirectory(dir string) model.NodePressure {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return model.NodePressure{}
	}
	defer root.Close()
	pressure := ReadNodePressure(root.FS())
	unreported := model.PSIReading{State: model.IOUnreported}
	if pressure == (model.NodePressure{Memory: unreported, CPU: unreported, IO: unreported}) {
		return model.NodePressure{}
	}
	return pressure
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
