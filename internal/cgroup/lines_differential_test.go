package cgroup

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// The parsers below are the bufio.Scanner versions that shipped up to 1.0.6.
// They are the reference: parsing without a scanner per file must give the
// same values and the same error for every input. Approved differences: none.

func referenceKeyValues(data []byte, known map[string]struct{}) (map[string]uint64, map[string]uint64, error) {
	values := make(map[string]uint64)
	unknown := make(map[string]uint64)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, nil, fmt.Errorf("line %d: expected key/value pair", lineNo)
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return nil, nil, fmt.Errorf("line %d: invalid value for %s: %w", lineNo, fields[0], err)
		}
		if _, ok := known[fields[0]]; ok {
			values[fields[0]] = value
			continue
		}
		unknown[fields[0]] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	return values, unknown, nil
}

func referenceMemoryPressure(data []byte) (memoryPressure, error) {
	var pressure memoryPressure
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for lineNo := 1; scanner.Scan(); lineNo++ {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		if fields[0] != "some" && fields[0] != "full" {
			return memoryPressure{}, fmt.Errorf("line %d: unknown pressure class %q", lineNo, fields[0])
		}
		if seen[fields[0]] {
			return memoryPressure{}, fmt.Errorf("line %d: duplicate pressure class %q", lineNo, fields[0])
		}
		seen[fields[0]] = true
		sample, err := parsePressureSample(fields[1:])
		if err != nil {
			return memoryPressure{}, fmt.Errorf("line %d: %w", lineNo, err)
		}
		if fields[0] == "some" {
			pressure.Some = sample
		} else {
			pressure.Full = sample
		}
	}
	if err := scanner.Err(); err != nil {
		return memoryPressure{}, err
	}
	if !seen["some"] || !seen["full"] {
		return memoryPressure{}, errors.New("expected some and full pressure lines")
	}
	return pressure, nil
}

var differentialKnownKeys = map[string]struct{}{"anon": {}, "file": {}, "oom_kill": {}}

func errorText(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// requireSameLines compares the walker with the scanner line by line, so a
// difference the parsers happen to tolerate, such as a kept carriage return,
// is still a failure.
func requireSameLines(t *testing.T, data []byte) {
	t.Helper()
	scanner := bufio.NewScanner(bytes.NewReader(data))
	reader := lines{rest: data}
	for index := 1; ; index++ {
		wantOK := scanner.Scan()
		got, gotOK, gotErr := reader.next()
		if !wantOK {
			if gotOK || errorText(gotErr) != errorText(scanner.Err()) {
				t.Fatalf("line %d of %d bytes %.80q: walker ok=%t err=%s, scanner stopped with err=%s", index, len(data), data, gotOK, errorText(gotErr), errorText(scanner.Err()))
			}
			return
		}
		if !gotOK || gotErr != nil || !bytes.Equal(got, scanner.Bytes()) {
			t.Fatalf("line %d of %d bytes %.80q: walker %.60q ok=%t err=%s, scanner %.60q", index, len(data), data, got, gotOK, errorText(gotErr), scanner.Bytes())
		}
	}
}

func requireSameParse(t *testing.T, data []byte) {
	t.Helper()
	requireSameLines(t, data)
	wantValues, wantUnknown, wantErr := referenceKeyValues(data, differentialKnownKeys)
	gotValues, gotUnknown, gotErr := parseKeyValues(data, differentialKnownKeys)
	if errorText(gotErr) != errorText(wantErr) || !reflect.DeepEqual(gotValues, wantValues) || !reflect.DeepEqual(gotUnknown, wantUnknown) {
		t.Fatalf("parseKeyValues differs from the scanner reference for %d bytes %.80q:\n got %v %v %s\nwant %v %v %s",
			len(data), data, gotValues, gotUnknown, errorText(gotErr), wantValues, wantUnknown, errorText(wantErr))
	}
	wantPressure, wantErr := referenceMemoryPressure(data)
	gotPressure, gotErr := ParseMemoryPressure(data)
	if errorText(gotErr) != errorText(wantErr) || !reflect.DeepEqual(gotPressure, wantPressure) {
		t.Fatalf("ParseMemoryPressure differs from the scanner reference for %d bytes %.80q:\n got %+v %s\nwant %+v %s",
			len(data), data, gotPressure, errorText(gotErr), wantPressure, errorText(wantErr))
	}
}

// differentialSeeds are the inputs where a line splitter can go wrong: line
// endings, a missing final newline, and the scanner's 64 KiB line limit.
func differentialSeeds() [][]byte {
	psi := "some avg10=0.10 avg60=0.20 avg300=0.30 total=4\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=5\n"
	long := func(n int) string { return strings.Repeat("9", n) }
	return [][]byte{
		{}, []byte("\n"), []byte("\r\n"), []byte("\r"), []byte("\n\n\n"),
		[]byte("anon 1\nfile 2\n"), []byte("anon 1\nfile 2"), []byte("anon 1\r\nfile 2\r\n"), []byte("anon 1\r\r\nfile 2\r"),
		[]byte("anon 1\rfile 2\n"), []byte("  anon\t1  \n\n future 3\n"), []byte("anon\n"), []byte("anon 1 2\n"), []byte("anon x\nfile 2\n"),
		[]byte("anon 1\nanon 2\n"), []byte("anon 18446744073709551616\n"), []byte("anon -1\n"), []byte("\x00anon 1\n"), []byte("anon\u00a01\n"),
		[]byte(psi), []byte(strings.ReplaceAll(psi, "\n", "\r\n")), []byte(strings.TrimSuffix(psi, "\n")), []byte(psi + psi), []byte("some avg10=0.10\n"),
		[]byte("other avg10=0 avg60=0 avg300=0 total=0\n" + psi), []byte("\n" + psi + "\n\n"),
		[]byte("anon " + long(65530)), []byte("anon " + long(65530) + "\n"), []byte("anon " + long(65531)), []byte("anon " + long(65531) + "\n"),
		[]byte("anon " + long(65532) + "\n"), []byte("anon 1\nfile " + long(70000) + "\nanon 2\n"), []byte("anon x\nfile " + long(70000) + "\n"),
		[]byte(long(65535)), []byte(long(65536)), []byte(long(65535) + "\r\n"), []byte(long(65536) + "\r\n"), []byte(strings.Repeat(" ", 65536) + "\nanon 1\n"),
		[]byte("anon 1\n" + strings.Repeat("\r", 65536)), []byte(strings.Repeat("anon 1\n", 20000)),
	}
}

func TestLineParsersMatchScannerReference(t *testing.T) {
	for _, seed := range differentialSeeds() {
		requireSameParse(t, seed)
	}
	// Generated inputs: fragments that are valid, nearly valid and hostile,
	// joined with every kind of line ending.
	fragments := []string{"anon 1", "file 22", "future 3", "oom_kill 0", "anon", "anon x", "anon 1 2", "", " ", "\t", "some avg10=0.10 avg60=0.20 avg300=0.30 total=4",
		"full avg10=0.00 avg60=0.00 avg300=0.00 total=5", "some avg10=1", "full", "x=1", "\x00", "é 1", strings.Repeat("7", 300)}
	endings := []string{"\n", "\r\n", "\r", "", " \n", "\n\n"}
	random := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		var input strings.Builder
		for line := random.Intn(6); line >= 0; line-- {
			input.WriteString(fragments[random.Intn(len(fragments))])
			input.WriteString(endings[random.Intn(len(endings))])
		}
		requireSameParse(t, []byte(input.String()))
	}
}

func FuzzLineParsersMatchScannerReference(f *testing.F) {
	for _, seed := range differentialSeeds() {
		if len(seed) <= maxFuzzCgroupBytes {
			f.Add(seed)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxCgroupFileBytes {
			t.Skip()
		}
		requireSameParse(t, data)
	})
}

// chunkReader returns its data a few bytes at a time, with empty reads in
// between, as a pipe or a slow file can.
type chunkReader struct {
	data  []byte
	chunk int
	calls int
	fail  error
}

func (r *chunkReader) Read(p []byte) (int, error) {
	r.calls++
	if r.calls%3 == 0 {
		return 0, nil
	}
	if len(r.data) == 0 {
		if r.fail != nil {
			return 0, r.fail
		}
		return 0, io.EOF
	}
	n := min(len(p), r.chunk, len(r.data))
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

// readAtMost must return what io.ReadAll of an io.LimitReader returns, for
// sizes around the scratch buffer and the limit, and for a read that fails.
func TestReadAtMostMatchesReadAll(t *testing.T) {
	failure := errors.New("read failed")
	for _, size := range []int{0, 1, 511, 512, 4096, readScratchBytes - 1, readScratchBytes, readScratchBytes + 1, 3*readScratchBytes + 7} {
		data := make([]byte, size)
		for index := range data {
			data[index] = byte(index*31 + size)
		}
		for _, limit := range []int64{0, 1, int64(size) - 1, int64(size), int64(size) + 1, 1 << 20} {
			if limit < 0 {
				continue
			}
			for _, chunk := range []int{1, 7, 4096, 1 << 20} {
				for _, fail := range []error{nil, failure} {
					want, wantErr := io.ReadAll(io.LimitReader(&chunkReader{data: bytes.Clone(data), chunk: chunk, fail: fail}, limit))
					got, gotErr := readAtMost(&chunkReader{data: bytes.Clone(data), chunk: chunk, fail: fail}, limit)
					if errorText(gotErr) != errorText(wantErr) || (wantErr == nil && !bytes.Equal(got, want)) {
						t.Fatalf("size %d limit %d chunk %d fail %v: got %d bytes err %s, want %d bytes err %s", size, limit, chunk, fail, len(got), errorText(gotErr), len(want), errorText(wantErr))
					}
				}
			}
		}
	}
	// A returned slice must not alias the pooled buffer.
	first, _ := readAtMost(bytes.NewReader([]byte("first")), 64)
	_, _ = readAtMost(bytes.NewReader([]byte("SECOND")), 64)
	if string(first) != "first" {
		t.Fatalf("an earlier result changed after a later read: %q", first)
	}
}
