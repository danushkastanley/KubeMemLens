package api

import "time"

// HistoryReplaySnapshotSchemaVersion lets an agent's snapshot post carry a
// page of its node's Pod history for a new collector generation (ADR 0039).
// The page travels beside the snapshot, in NodeSnapshotRequest.Replay; an
// agent sends it only to a collector that negotiated this schema, because an
// older collector refuses a request with a field it does not know.
const HistoryReplaySnapshotSchemaVersion = 10

// MaxHistoryReplaySeries is the most Pod series one replay page may carry.
const MaxHistoryReplaySeries = 20

// HistoryReplayPage is one page of an agent's buffered Pod history. Every
// series is for the node the request is bound to.
type HistoryReplayPage struct {
	Series []PodHistory `json:"series"`
}

// HistoryReplay summarises replayed history for the scope it is reported in:
// the whole collector in status, one Pod's series in a Pod history read.
type HistoryReplay struct {
	// NodesReplayed of NodesExpected reporting nodes gave history back.
	NodesReplayed int `json:"nodesReplayed"`
	NodesExpected int `json:"nodesExpected"`
	// ReplayedFrom is the earliest replayed point still held.
	ReplayedFrom time.Time `json:"replayedFrom,omitempty"`
	// PointsAccepted and PointsRejected count replayed points. For the whole
	// collector they cover this generation; for one Pod, PointsAccepted is the
	// replayed points held for it and PointsRejected is not known.
	PointsAccepted uint64 `json:"pointsAccepted"`
	PointsRejected uint64 `json:"pointsRejected"`
}
