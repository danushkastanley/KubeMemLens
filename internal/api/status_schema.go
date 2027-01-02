package api

import "slices"

// statusView projects the read documents that are not a workload's snapshot:
// the collector's status, a Node's status, a Node analysis and a Pod's
// history. An older reader refuses a field it does not know, so each is given
// without what its schema cannot represent. ok is false for any other value.
// The caller has already returned for a reader at the current schema.
func statusView(value any, version int) (any, bool) {
	switch data := value.(type) {
	case DebugStore:
		return storeForSchema(data, version), true
	case ClusterStatus:
		data.Store = storeForSchema(data.Store, version)
		return data, true
	case NodeSnapshotStatus:
		data.Pressure = nil
		return data, true
	case []NodeSnapshotStatus:
		items := slices.Clone(data)
		for index := range items {
			items[index].Pressure = nil
		}
		return items, true
	case NodeMemory:
		data.Snapshot.Pressure = nil
		return data, true
	case NodeMemoryList:
		data.Items = slices.Clone(data.Items)
		for index := range data.Items {
			data.Items[index].Snapshot.Pressure = nil
		}
		return data, true
	case NodeMemoryAnalysis:
		data.Analysis = data.Analysis.WithoutResourcePressure()
		return data, true
	case PodMemoryHistory:
		if version < HistoryReplaySnapshotSchemaVersion {
			// The reader is given no replayed point, and does not know the
			// block that counts them.
			data.Reliability.Replay = nil
		}
		return data, true
	}
	return nil, false
}

// storeForSchema leaves out the removed-record and history replay blocks for
// a reader from before history replay (ADRs 0038 and 0039). Both came to the
// status after snapshot schema 9 and before schema 10 was released, so schema
// 10 is the first whose readers all know them.
func storeForSchema(store DebugStore, version int) DebugStore {
	if version < HistoryReplaySnapshotSchemaVersion {
		store.Removed, store.Reliability.History.Replay = nil, nil
	}
	return store
}
