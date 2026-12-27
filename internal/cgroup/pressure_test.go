package cgroup

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

// Read on 27 December 2026 from the root cgroup of a Linux 7.0.14 node.
// /proc/pressure/cpu gave the same averages. The memory averages are filled
// in: the node reported zeros.
const (
	rootCPUPressure    = "some avg10=5.19 avg60=1.02 avg300=0.21 total=778225\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"
	rootIOPressure     = "some avg10=10.34 avg60=2.07 avg300=0.44 total=1359245\nfull avg10=7.10 avg60=1.43 avg300=0.30 total=961191\n"
	rootMemoryPressure = "some avg10=0.50 avg60=0.10 avg300=0.02 total=16\nfull avg10=0.25 avg60=0.05 avg300=0.01 total=13\n"
)

// refusingFS is a cgroup whose files exist and may not be opened.
type refusingFS struct{}

func (refusingFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }

func pressureFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func TestParseCPUPressure(t *testing.T) {
	got, err := ParseCPUPressure([]byte(rootCPUPressure))
	want := model.PSIReading{State: model.IOAvailable, Some: model.PSIWindow{Avg10: 5.19, Avg60: 1.02, Avg300: 0.21, TotalMicros: 778225}}
	if err != nil || got != want {
		t.Fatalf("ParseCPUPressure = %+v, %v; want %+v", got, err, want)
	}
	// Kernels before 5.13 wrote the some line only, with or without a newline.
	for _, older := range []string{"some avg10=1.50 avg60=0.40 avg300=0.10 total=4200\n", "some avg10=1.50 avg60=0.40 avg300=0.10 total=4200"} {
		got, err := ParseCPUPressure([]byte(older))
		if err != nil || got.State != model.IOAvailable || got.Some.Avg10 != 1.5 || got.Some.TotalMicros != 4200 || got.Full != (model.PSIWindow{}) {
			t.Fatalf("some-only cpu.pressure %q = %+v, %v", older, got, err)
		}
	}
	for name, input := range map[string]string{
		"empty":               "",
		"full only":           "full avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
		"two some lines":      "some avg10=1 avg60=1 avg300=1 total=1\nsome avg10=1 avg60=1 avg300=1 total=1\n",
		"an average over 100": "some avg10=101.00 avg60=0.00 avg300=0.00 total=1\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
		"not a number":        "some avg10=NaN avg60=0.00 avg300=0.00 total=1\n",
		"an unknown field":    "some avg10=1.00 avg60=0.00 avg300=0.00 total=1 path=/etc\n",
		"an unknown class":    "most avg10=1.00 avg60=0.00 avg300=0.00 total=1\n",
		"a missing field":     "some avg10=1.00 avg60=0.00 total=1\n",
		"too large":           rootCPUPressure + strings.Repeat("\n", maxIOPressureBytes),
	} {
		if got, err := ParseCPUPressure([]byte(input)); err == nil || got != (model.PSIReading{}) {
			t.Errorf("%s: accepted as %+v", name, got)
		} else if strings.Contains(err.Error(), "/etc") || err.Error() != "invalid cpu.pressure sample" {
			t.Errorf("%s: error %q carries input or is not the fixed text", name, err)
		}
	}
	// The order of the two lines does not matter.
	if got, err := ParseCPUPressure([]byte("full avg10=0.00 avg60=0.00 avg300=0.00 total=0\nsome avg10=5.19 avg60=1.02 avg300=0.21 total=778225\n")); err != nil || got != want {
		t.Fatalf("full line first = %+v, %v", got, err)
	}
	// The caller's buffer is never written to, including its spare capacity.
	for _, text := range []string{"some avg10=1.50 avg60=0.40 avg300=0.10 total=4200", "some avg10=1.50 avg60=0.40 avg300=0.10 total=4200\n"} {
		buffer := []byte(text + strings.Repeat("#", 128))
		before := string(buffer)
		if _, err := ParseCPUPressure(buffer[:len(text)]); err != nil || string(buffer) != before {
			t.Fatalf("the caller's buffer was changed for %q (%v)", text, err)
		}
	}
}

func TestReadNodePressureReadsEachFileOrSaysWhyNot(t *testing.T) {
	whole := ReadNodePressure(pressureFS(map[string]string{"cpu.pressure": rootCPUPressure, "io.pressure": rootIOPressure, "memory.pressure": rootMemoryPressure}))
	if whole.CPU.Some.Avg10 != 5.19 || whole.CPU.Full != (model.PSIWindow{}) || whole.IO.Full.Avg10 != 7.10 || whole.IO.Some.TotalMicros != 1359245 ||
		whole.Memory.Some.Avg10 != 0.5 || whole.Memory.Full.TotalMicros != 13 || !whole.Known() || whole.Validate() != nil {
		t.Fatalf("root cgroup read = %+v", whole)
	}
	for _, state := range []model.IOState{whole.Memory.State, whole.CPU.State, whole.IO.State} {
		if state != model.IOAvailable {
			t.Fatalf("a file that was read has state %q", state)
		}
	}

	// One file missing, one that does not parse: each has its own state and the
	// third is still read. Nothing unread is zero-and-available.
	mixed := ReadNodePressure(pressureFS(map[string]string{"cpu.pressure": rootCPUPressure, "io.pressure": "some avg10=oops\n"}))
	if mixed.Memory != (model.PSIReading{State: model.IOUnreported}) || mixed.IO != (model.PSIReading{State: model.IOInvalid}) ||
		mixed.CPU.State != model.IOAvailable || !mixed.Known() || mixed.Validate() != nil {
		t.Fatalf("mixed read = %+v", mixed)
	}
	// A memory.pressure without its full line is not relaxed as cpu.pressure is.
	if strict := ReadNodePressure(pressureFS(map[string]string{"memory.pressure": "some avg10=1.00 avg60=0.00 avg300=0.00 total=1\n"})); strict.Memory.State != model.IOInvalid {
		t.Fatalf("a some-only memory.pressure has state %q", strict.Memory.State)
	}

	// An older kernel's some-only cpu.pressure is read at Node level too.
	if older := ReadNodePressure(pressureFS(map[string]string{"cpu.pressure": "some avg10=1.50 avg60=0.40 avg300=0.10 total=4200\n"})); older.CPU.State != model.IOAvailable || older.CPU.Some.Avg10 != 1.5 {
		t.Fatalf("a some-only cpu.pressure at Node level = %+v", older.CPU)
	}

	none := ReadNodePressure(pressureFS(nil))
	unreported := model.PSIReading{State: model.IOUnreported}
	if none != (model.NodePressure{Memory: unreported, CPU: unreported, IO: unreported}) || none.Known() || none.Validate() != nil {
		t.Fatalf("a cgroup with no pressure files = %+v", none)
	}
	if (model.NodePressure{}).Known() || (model.NodePressure{}).Validate() != nil {
		t.Fatal("the zero value is known or invalid")
	}

	// A file that exists and cannot be read is unavailable, not unreported.
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "cpu.pressure"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := readCPUPressure(os.DirFS(dir)); got != (model.PSIReading{State: model.IOUnavailable}) {
		t.Fatalf("an unreadable cpu.pressure = %+v", got)
	}
	if got := readCPUPressure(refusingFS{}); got != (model.PSIReading{State: model.IOUnavailable}) {
		t.Fatalf("a cpu.pressure that may not be opened = %+v", got)
	}
	if got := readCPUPressure(pressureFS(map[string]string{"cpu.pressure": rootCPUPressure + strings.Repeat("\n", maxIOPressureBytes)})); got != (model.PSIReading{State: model.IOInvalid}) {
		t.Fatalf("an oversized cpu.pressure = %+v", got)
	}
}

func TestNodePressureValidateRefusesAnInvalidReading(t *testing.T) {
	good := model.PSIReading{State: model.IOAvailable, Some: model.PSIWindow{Avg10: 5}}
	for name, pressure := range map[string]model.NodePressure{
		"memory over 100":     {Memory: model.PSIReading{State: model.IOAvailable, Some: model.PSIWindow{Avg10: 101}}, CPU: good, IO: good},
		"cpu unknown state":   {Memory: good, CPU: model.PSIReading{State: "guessed"}, IO: good},
		"io values unread":    {Memory: good, CPU: good, IO: model.PSIReading{State: model.IOUnreported, Some: model.PSIWindow{Avg10: 1}}},
		"cpu without a state": {CPU: model.PSIReading{Some: model.PSIWindow{Avg10: 1}}},
	} {
		if pressure.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if (model.NodePressure{Memory: good, CPU: good, IO: good}).Validate() != nil {
		t.Fatal("three valid readings were refused")
	}
}

func FuzzParseCPUPressure(f *testing.F) {
	f.Add([]byte(rootCPUPressure))
	f.Add([]byte("some avg10=1.50 avg60=0.40 avg300=0.10 total=4200"))
	f.Add([]byte("full avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"))
	f.Add([]byte("some avg10=NaN avg60=0 avg300=0 total=0\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		before := string(data)
		value, err := ParseCPUPressure(data)
		if string(data) != before {
			t.Fatal("the parser changed its input")
		}
		if err != nil {
			if value != (model.PSIReading{}) {
				t.Fatalf("an error came with a value: %+v", value)
			}
			return
		}
		if value.State != model.IOAvailable || value.Validate() != nil || value.DeltaKnown || value.CounterReset {
			t.Fatalf("the parser produced an invalid observation: %+v", value)
		}
	})
}

// A container and a Pod cgroup carry cpu.pressure only when the file is
// there: a kernel without PSI, or a cgroup that has gone, leaves the evidence
// as it was. A file that is there and cannot be parsed is said to be invalid.
func TestMemoryReadsCarryCPUPressureOnlyWhenTheFileIsThere(t *testing.T) {
	container := statFS("anon 4096")
	if memory, err := ParseFS("container", container); err != nil || memory.CPUPressure != (model.PSIReading{}) {
		t.Fatalf("without cpu.pressure: %+v (%v)", memory.CPUPressure, err)
	}
	container["cpu.pressure"] = &fstest.MapFile{Data: []byte(rootCPUPressure)}
	memory, err := ParseFS("container", container)
	if err != nil || memory.TotalBytes != 1048576 || memory.CPUPressure.State != model.IOAvailable || memory.CPUPressure.Some.Avg10 != 5.19 || memory.CPUPressure.DeltaKnown {
		t.Fatalf("container read = total %d, pressure %+v (%v)", memory.TotalBytes, memory.CPUPressure, err)
	}
	container["cpu.pressure"] = &fstest.MapFile{Data: []byte("some avg10=oops\n")}
	if memory, err := ParseFS("container", container); err != nil || memory.TotalBytes != 1048576 || memory.CPUPressure != (model.PSIReading{State: model.IOInvalid}) {
		t.Fatalf("with a broken cpu.pressure: total %d, %+v (%v)", memory.TotalBytes, memory.CPUPressure, err)
	}

	pod := pressureFS(map[string]string{"memory.current": "300\n"})
	if got, err := readPodCgroupFS(pod); err != nil || got.CPUPressure != (model.PSIReading{}) {
		t.Fatalf("Pod cgroup without cpu.pressure: %+v (%v)", got.CPUPressure, err)
	}
	pod["cpu.pressure"] = &fstest.MapFile{Data: []byte(rootCPUPressure)}
	if got, err := readPodCgroupFS(pod); err != nil || !got.CurrentKnown || got.CPUPressure.Some.TotalMicros != 778225 {
		t.Fatalf("Pod cgroup read = %+v (%v)", got, err)
	}
	// A Pod cgroup with nothing in it is still the zero value.
	if got, err := readPodCgroupFS(pressureFS(nil)); err != nil || got != (model.PodCgroupMemory{}) {
		t.Fatalf("an empty Pod cgroup = %+v (%v)", got, err)
	}
}

func TestReadNodePressureDirectory(t *testing.T) {
	dir := t.TempDir()
	if got := ReadNodePressureDirectory(dir); got != (model.NodePressure{}) {
		t.Fatalf("a root with no pressure files = %+v", got)
	}
	if got := ReadNodePressureDirectory(filepath.Join(dir, "missing")); got != (model.NodePressure{}) {
		t.Fatalf("a root that cannot be opened = %+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.pressure"), []byte(rootMemoryPressure), 0o600); err != nil {
		t.Fatal(err)
	}
	got := ReadNodePressureDirectory(dir)
	unreported := model.PSIReading{State: model.IOUnreported}
	if got.Memory.Full.TotalMicros != 13 || got.CPU != unreported || got.IO != unreported || !got.Known() {
		t.Fatalf("a root with memory.pressure only = %+v", got)
	}
}
