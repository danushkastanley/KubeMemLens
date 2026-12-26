package collector

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

func TestBoundSnapshotWire(t *testing.T) {
	deep := strings.Repeat(`{"a":`, maxSnapshotWireDepth+1) + `1` + strings.Repeat(`}`, maxSnapshotWireDepth+1)
	tests := map[string]struct {
		body string
		want error
	}{
		"no containers":           {body: `{"schemaVersion":1,"nodeName":"node-a"}`},
		"null containers":         {body: `{"containers":null}`},
		"at the limit":            {body: `{"containers":[{},{}]}`},
		"nested at the limit":     {body: `{"snapshot":{"containers":[{},{}]}}`},
		"other arrays unbounded":  {body: `{"environment":{"containerRuntimes":["a","b","c"]}}`},
		"scalar document":         {body: `null`},
		"over the limit":          {body: `{"containers":[{},{},{}]}`, want: ErrSnapshotContainerLimit},
		"nested over the limit":   {body: `{"snapshot":{"containers":[{},{},{}]}}`, want: ErrSnapshotContainerLimit},
		"case-insensitive alias":  {body: `{"CONTAINERS":[{},{},{}]}`, want: ErrSnapshotContainerLimit},
		"later duplicate bounded": {body: `{"containers":[],"Containers":[{},{},{}]}`, want: ErrSnapshotContainerLimit},
		"escaped key":             {body: `{"cont\u0061iners":[{},{},{}]}`, want: ErrSnapshotContainerLimit},
		"folded key":              {body: `{"containerſ":[{},{},{}]}`, want: ErrSnapshotContainerLimit},
		"null elements":           {body: `{"containers":[null,null,null]}`, want: ErrSnapshotContainerLimit},
		"scalar elements":         {body: `{"containers":[0, 0 ,0]}`, want: ErrSnapshotContainerLimit},
		"spaced over the limit":   {body: "{ \"containers\" :\n[ {} ,\t{} , {} ] }", want: ErrSnapshotContainerLimit},
		"brackets inside strings": {body: `{"nodeName":"a\"],[{","containers":[{"podName":"a,b,c"},{}]}`},
		"nested arrays uncounted": {body: `{"containers":[{"labels":[1,2,3,4]},{}]}`},
		"containers as a value":   {body: `{"nodeName":"containers","environment":{"containerRuntimes":["a","b","c"]}}`},
		"truncated":               {body: `{"containers":[{}`, want: ErrSnapshotWire},
		"unterminated string":     {body: `{"containers`, want: ErrSnapshotWire},
		"unbalanced close":        {body: `]`, want: ErrSnapshotWire},
		"nested too deeply":       {body: deep, want: ErrSnapshotWire},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if err := BoundSnapshotWire([]byte(test.body), 2); !errors.Is(err, test.want) {
				t.Fatalf("BoundSnapshotWire = %v, want %v", err, test.want)
			}
		})
	}
}

func TestBoundIngestWireBoundsAReplayPage(t *testing.T) {
	limits := WireLimits{Containers: 2, ReplaySeries: 2, ReplayPoints: 3}
	tests := map[string]struct {
		body string
		want error
	}{
		"no replay":                {body: `{"snapshot":{"containers":[{}]}}`},
		"null replay":              {body: `{"replay":null}`},
		"at both limits":           {body: `{"replay":{"series":[{"points":[{},{},{}]},{"points":[{},{},{}]}]}}`},
		"too many series":          {body: `{"replay":{"series":[{},{},{}]}}`, want: ErrSnapshotReplayLimit},
		"too many points":          {body: `{"replay":{"series":[{"points":[{},{},{},{}]}]}}`, want: ErrSnapshotReplayLimit},
		"points in a later series": {body: `{"replay":{"series":[{"points":[{}]},{"points":[0,0,0,0]}]}}`, want: ErrSnapshotReplayLimit},
		"case-insensitive series":  {body: `{"replay":{"SERIES":[{},{},{}]}}`, want: ErrSnapshotReplayLimit},
		"escaped points":           {body: `{"replay":{"series":[{"po\u0069nts":[{},{},{},{}]}]}}`, want: ErrSnapshotReplayLimit},
		"duplicate series key":     {body: `{"replay":{"series":[],"Series":[{},{},{}]}}`, want: ErrSnapshotReplayLimit},
		"series outside replay":    {body: `{"snapshot":{"series":[{},{},{}]}}`, want: ErrSnapshotReplayLimit},
		"containers still bound":   {body: `{"snapshot":{"containers":[{},{},{}]},"replay":{"series":[]}}`, want: ErrSnapshotContainerLimit},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if err := BoundIngestWire([]byte(test.body), limits); !errors.Is(err, test.want) {
				t.Fatalf("BoundIngestWire = %v, want %v", err, test.want)
			}
		})
	}
	if err := BoundSnapshotWire([]byte(`{"replay":{"series":[{}]}}`), 2); !errors.Is(err, ErrSnapshotReplayLimit) {
		t.Fatalf("a caller that gives no replay limits accepted a replay series: %v", err)
	}
}

// Any valid document the bound accepts must not decode to more containers, or
// more not-running containers, than the limit, in either the legacy or the
// authenticated envelope.
func FuzzBoundSnapshotWire(f *testing.F) {
	f.Add([]byte(`{"containers":[{},{}]}`), uint8(2))
	f.Add([]byte(`{"snapshot":{"containers":[{},{},{}]}}`), uint8(2))
	f.Add([]byte(`{"containers":[],"Containers":[{},{},{}]}`), uint8(1))
	f.Add([]byte(`{"containers":[{}`), uint8(4))
	f.Add([]byte(`{"cont\u0061iners":[null,0,{}],"nodeName":"a\"],["}`), uint8(2))
	f.Add([]byte(`{"notRunning":[{},{}],"NotRunning":[{},{},{}]}`), uint8(2))
	f.Add([]byte(`{"snapshot":{"notRunn\u0069ng":[{},null,0]}}`), uint8(2))
	f.Add([]byte(`{"replay":{"series":[{"points":[{},{},{}]},{"points":[{}]}]}}`), uint8(2))
	f.Add([]byte(`{"replay":{"Series":[{"po\u0069nts":[null,0,{}]}],"series":[{},{},{}]}}`), uint8(2))
	f.Fuzz(func(t *testing.T, data []byte, rawLimit uint8) {
		limit := int(rawLimit % 8)
		if len(data) > maxFuzzSnapshotBytes || BoundIngestWire(data, WireLimits{Containers: limit, ReplaySeries: limit, ReplayPoints: limit}) != nil {
			return
		}
		if !json.Valid(data) {
			return
		}
		// Type errors do not stop encoding/json from allocating elements, so
		// the count is checked whether or not the typed decode succeeds.
		var legacy api.AgentSnapshot
		_ = json.Unmarshal(data, &legacy)
		if len(legacy.Containers) > limit || len(legacy.NotRunning) > limit {
			t.Fatalf("accepted %d legacy containers and %d not running with a limit of %d", len(legacy.Containers), len(legacy.NotRunning), limit)
		}
		var authenticated api.NodeSnapshotRequest
		_ = json.Unmarshal(data, &authenticated)
		if len(authenticated.Snapshot.Containers) > limit || len(authenticated.Snapshot.NotRunning) > limit {
			t.Fatalf("accepted %d authenticated containers and %d not running with a limit of %d",
				len(authenticated.Snapshot.Containers), len(authenticated.Snapshot.NotRunning), limit)
		}
		if authenticated.Replay != nil {
			if len(authenticated.Replay.Series) > limit {
				t.Fatalf("accepted %d replay series with a limit of %d", len(authenticated.Replay.Series), limit)
			}
			for _, series := range authenticated.Replay.Series {
				if len(series.Points) > limit {
					t.Fatalf("accepted a replay series of %d points with a limit of %d", len(series.Points), limit)
				}
			}
		}
	})
}

func TestBoundIngestWireBoundsReplayedRemovedRecords(t *testing.T) {
	limits := WireLimits{Containers: 4, ReplaySeries: 2, ReplayPoints: 3, ReplayRemoved: 2}
	within := []byte(`{"replay":{"series":[],"removed":[{"container":{}},{"notRunning":{}}]}}`)
	if err := BoundIngestWire(within, limits); err != nil {
		t.Fatalf("two removed records under a limit of two: %v", err)
	}
	for _, body := range []string{
		`{"replay":{"series":[],"removed":[{},{},{}]}}`,
		`{"replay":{"series":[],"REMOVED":[0,0,0]}}`,
		`{"replay":{"series":[],"remov\u0065d":[null,null,null]}}`,
	} {
		if err := BoundIngestWire([]byte(body), limits); !errors.Is(err, ErrSnapshotReplayLimit) {
			t.Errorf("%s: got %v, want the replay limit", body, err)
		}
	}
	if err := BoundSnapshotWire([]byte(`{"replay":{"removed":[{}]}}`), 4); !errors.Is(err, ErrSnapshotReplayLimit) {
		t.Errorf("a path that takes no replay accepted a removed record: %v", err)
	}
}
