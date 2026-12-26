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

// MaxHistoryReplayRemoved is the most removed-container records one replay
// page may carry.
const MaxHistoryReplayRemoved = 20

// HistoryReplayPage is one page of what an agent buffered for its node: Pod
// history, and the last entry of containers it stopped reporting. Everything
// in it is for the node the request is bound to.
type HistoryReplayPage struct {
	Series []PodHistory `json:"series"`
	// Removed is part of schema 10 as first released; a collector built from
	// an unreleased commit between the two refuses a page that carries it.
	Removed []ReplayedRemoval `json:"removed,omitempty"`
}

// ReplayedRemoval is the last entry an agent held for a container its node no
// longer lists (ADR 0038), as the agent recorded it. Exactly one of Container
// and NotRunning is set.
type ReplayedRemoval struct {
	// RemovedAt is the capture time of the first snapshot without it.
	RemovedAt time.Time `json:"removedAt"`
	// LastSeenAt is the capture time of the last snapshot that listed it.
	LastSeenAt time.Time            `json:"lastSeenAt"`
	Container  *ContainerSnapshot   `json:"container,omitempty"`
	NotRunning *NotRunningContainer `json:"notRunning,omitempty"`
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
