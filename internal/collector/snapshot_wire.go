package collector

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Typed snapshot fields nest about ten levels; anything deeper is not a snapshot.
const maxSnapshotWireDepth = 64

var (
	ErrSnapshotWire           = errors.New("invalid snapshot JSON")
	ErrSnapshotContainerLimit = errors.New("containers exceeds maximum")

	ErrSnapshotReplayLimit = errors.New("replay exceeds maximum")

	// Both lists of container records are bounded: a NotRunning entry is
	// smaller than a container but still a typed record per element.
	containerKeys = [][]byte{[]byte("containers"), []byte("notRunning")}
	// A replay page (ADR 0039) is a list of series, each a list of points.
	seriesKey = []byte("series")
	pointsKey = []byte("points")
	// It may also list removed-container records, each a whole container.
	removedKey = []byte("removed")
)

// WireLimits bounds the arrays of an ingest request that decode to large
// typed records. A zero ReplaySeries or ReplayPoints refuses any element.
type WireLimits struct {
	Containers   int
	ReplaySeries int
	ReplayPoints int
	// ReplayRemoved bounds every array under "removed"; zero refuses any.
	ReplayRemoved int
}

type wireFrame struct {
	array       bool
	bounded     bool
	expectValue bool
	count       int
	limit       int
	exceeded    error
}

// BoundSnapshotWire checks the container count on the wire form. A few bytes
// per array element decode to a large typed cgroup record, so the limit must
// hold before any typed decode. encoding/json matches field names
// case-insensitively and decodes every duplicate, so each array under any
// spelling of "containers" or "notRunning" is bounded at any depth. The two
// lists together are held to the same limit after decoding.
//
// This is a single pass over the bytes because it runs on every ingest. It
// only has to count correctly for valid JSON: the typed decoder validates
// syntax before it allocates, and still classifies malformed documents.
func BoundSnapshotWire(data []byte, maxContainers int) error {
	return BoundIngestWire(data, WireLimits{Containers: maxContainers})
}

// BoundIngestWire is BoundSnapshotWire for a request that may carry a replay
// page: every array under any spelling of "series" or "points" is bounded as
// well, at any depth, because a three-byte element decodes to a typed history
// point of a few hundred bytes.
func BoundIngestWire(data []byte, limits WireLimits) error {
	var frames [maxSnapshotWireDepth]wireFrame
	depth := 0
	var lastString []byte
	var next wireFrame

	for index := 0; index < len(data); index++ {
		char := data[index]
		switch char {
		case ' ', '\t', '\r', '\n':
			continue
		case ':':
			next = wireFrame{}
			if depth > 0 && !frames[depth-1].array {
				next = limits.frameFor(lastString)
			}
			continue
		case ',':
			if depth > 0 {
				frames[depth-1].expectValue = true
			}
		case '}', ']':
			if depth == 0 {
				return ErrSnapshotWire
			}
			depth--
		default:
			if depth > 0 && frames[depth-1].array && frames[depth-1].expectValue {
				frame := &frames[depth-1]
				frame.expectValue = false
				frame.count++
				if frame.bounded && frame.count > frame.limit {
					return fmt.Errorf("%w of %d", frame.exceeded, frame.limit)
				}
			}
			switch char {
			case '"':
				end := stringEnd(data, index)
				if end < 0 {
					return ErrSnapshotWire
				}
				lastString = data[index+1 : end]
				index = end
			case '{', '[':
				if depth == maxSnapshotWireDepth {
					return ErrSnapshotWire
				}
				frames[depth] = wireFrame{array: char == '[', bounded: char == '[' && next.bounded, expectValue: true, limit: next.limit, exceeded: next.exceeded}
				depth++
			default:
				index = scalarEnd(data, index)
			}
		}
		next = wireFrame{}
	}
	if depth != 0 {
		return ErrSnapshotWire
	}
	return nil
}

// stringEnd returns the index of the closing quote of the string that opens
// at start, or -1 when the string is not terminated.
func stringEnd(data []byte, start int) int {
	for index := start + 1; index < len(data); index++ {
		switch data[index] {
		case '\\':
			index++
		case '"':
			return index
		}
	}
	return -1
}

// scalarEnd returns the index of the last byte of the number or literal that
// begins at start.
func scalarEnd(data []byte, start int) int {
	for index := start + 1; index < len(data); index++ {
		switch data[index] {
		case ' ', '\t', '\r', '\n', ',', ':', '"', '{', '}', '[', ']':
			return index - 1
		}
	}
	return len(data) - 1
}

// frameFor returns the bound for the array that follows an object key.
func (l WireLimits) frameFor(raw []byte) wireFrame {
	for _, key := range containerKeys {
		if isKey(raw, key) {
			return wireFrame{bounded: true, limit: l.Containers, exceeded: ErrSnapshotContainerLimit}
		}
	}
	if isKey(raw, seriesKey) {
		return wireFrame{bounded: true, limit: l.ReplaySeries, exceeded: ErrSnapshotReplayLimit}
	}
	if isKey(raw, pointsKey) {
		return wireFrame{bounded: true, limit: l.ReplayPoints, exceeded: ErrSnapshotReplayLimit}
	}
	if isKey(raw, removedKey) {
		return wireFrame{bounded: true, limit: l.ReplayRemoved, exceeded: ErrSnapshotReplayLimit}
	}
	return wireFrame{}
}

func isKey(raw, name []byte) bool {
	// Neither case folding nor escaping makes a spelling shorter than the name.
	if len(raw) < len(name) {
		return false
	}
	if bytes.IndexByte(raw, '\\') < 0 {
		return bytes.EqualFold(raw, name)
	}
	// An escaped spelling such as "cont\u0061iners" names the same field.
	quoted := make([]byte, 0, len(raw)+2)
	quoted = append(append(append(quoted, '"'), raw...), '"')
	var key string
	return json.Unmarshal(quoted, &key) == nil && bytes.EqualFold([]byte(key), name)
}
