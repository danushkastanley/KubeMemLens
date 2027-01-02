package collector

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/aggregate"
	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/nodecontext"
	"github.com/danushkastanley/kube-memlens/internal/podhistory"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
)

var ErrSnapshotOutOfOrder = errors.New("snapshot is older than the latest snapshot for this node")

// ErrSnapshotAlreadyStored reports that nothing was stored: the node already
// has a snapshot with this capture time, and the store does not compare content.
var ErrSnapshotAlreadyStored = errors.New("a snapshot with this capture time is already stored for this node")
var ErrStoreCapacity = errors.New("snapshot would exceed collector storage capacity")

type StoreLimits struct {
	MaxNodes      int
	MaxContainers int
	// MaxRemoved bounds the removed records, apart from MaxContainers, so
	// retention can never cause a live snapshot to be refused (ADR 0038).
	MaxRemoved int
	// MaxRemovedBytes bounds the estimated heap the removed records hold. The
	// count alone does not: a record is as large as its labels.
	MaxRemovedBytes int
}

func DefaultStoreLimits() StoreLimits {
	return StoreLimits{MaxNodes: 5000, MaxContainers: 100000, MaxRemoved: 2000, MaxRemovedBytes: 8 << 20}
}

type Store struct {
	mu                    sync.RWMutex
	nodes                 map[string]nodeSnapshot
	ingestionResults      map[string]uint64
	lastIngestionDuration time.Duration
	history               *historyStore
	removed               *removedrecords.Store
	limits                StoreLimits
	containerCount        int
	startedAt             time.Time
	firstSnapshotAt       time.Time
	lastSnapshotAt        time.Time
	lastReceivedAt        time.Time
	transitionedAt        time.Time
	state                 api.CollectorState
	generation            string
	now                   func() time.Time
	expectedNodes         map[string]struct{}
	expectedNodeUIDs      map[string]string
	nodeContext           *nodeContextStore
	volumes               *volumeStore
	nodeContextEnabled    bool
	replicasEnabled       bool
	inventoryKnown        bool
	inventoryUpdatedAt    time.Time
}

type nodeSnapshot struct {
	uid        string
	capturedAt time.Time
	// receivedAt is this collector's clock when the snapshot was stored.
	receivedAt  time.Time
	environment api.NodeEnvironment
	containers  []api.ContainerSnapshot
	// notRunning is the schema 9 list of containers that are not running and
	// were not measured. It is never summed, stored in history or exported.
	notRunning []api.NotRunningContainer
	// firstCapturedAt is the capture time of the first snapshot this
	// generation stored for the node. A replayed history point must be older.
	firstCapturedAt time.Time
	// replayed says this generation took replayed history from the node.
	replayed bool
	// pressure is the Node's own pressure as this snapshot read it (ADR 0042).
	pressure model.NodePressure
}

// records is what the node holds against the store's container capacity.
func (n nodeSnapshot) records() int {
	return len(n.containers) + len(n.notRunning)
}

func NewStore() *Store {
	return newStore(DefaultHistoryOptions(), DefaultStoreLimits())
}

func newStore(historyOpts HistoryOptions, limits StoreLimits) *Store {
	defaults := DefaultStoreLimits()
	if limits.MaxNodes <= 0 {
		limits.MaxNodes = defaults.MaxNodes
	}
	if limits.MaxContainers <= 0 {
		limits.MaxContainers = defaults.MaxContainers
	}
	if limits.MaxRemoved <= 0 {
		limits.MaxRemoved = defaults.MaxRemoved
	}
	if limits.MaxRemovedBytes <= 0 {
		limits.MaxRemovedBytes = defaults.MaxRemovedBytes
	}
	startedAt := time.Now().UTC()
	history := newHistoryStore(historyOpts)
	history.resetAt = startedAt
	return &Store{
		nodes:            map[string]nodeSnapshot{},
		ingestionResults: map[string]uint64{},
		history:          history,
		removed:          removedrecords.NewStore(limits.MaxRemoved, limits.MaxRemovedBytes),
		limits:           limits,
		startedAt:        startedAt,
		transitionedAt:   startedAt,
		state:            api.CollectorRebuilding,
		generation:       newGeneration(startedAt),
		now:              func() time.Time { return time.Now().UTC() },
		expectedNodes:    map[string]struct{}{},
		expectedNodeUIDs: map[string]string{},
		nodeContext:      newNodeContextStore(),
		volumes:          newVolumeStore(),
	}
}

// ReplaceNodeSnapshot atomically replaces everything previously reported by a
// node. This prevents terminated containers and old container IDs from being
// carried into the next successful observation. An empty snapshot deliberately
// clears the node; a missing observation retains the bounded last-known state.
func (s *Store) ReplaceNodeSnapshot(snapshot api.AgentSnapshot) (int, error) {
	return s.ReplaceAuthenticatedNodeSnapshot(snapshot, "")
}

func (s *Store) ReplaceAuthenticatedNodeSnapshot(snapshot api.AgentSnapshot, uid string) (int, error) {
	if snapshot.NodeContext != nil || len(snapshot.VolumeBatch) > 0 || len(snapshot.Topology) > 0 {
		return 0, nodecontext.ErrInvalidObservation
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if expected := s.expectedNodeUIDs[snapshot.NodeName]; uid != "" && expected != "" && expected != uid {
		return 0, ErrNodeIdentityUnavailable
	}
	previousNode := s.nodes[snapshot.NodeName]
	replacedNode := previousNode
	if previousNode.capturedAt.IsZero() && s.nodeRecordCountLocked(snapshot.NodeName) >= s.limits.MaxNodes {
		return 0, ErrStoreCapacity
	}
	projectedContainers := s.containerCount - previousNode.records() + len(snapshot.Containers) + len(snapshot.NotRunning)
	if projectedContainers > s.limits.MaxContainers {
		return 0, ErrStoreCapacity
	}
	if uid != "" && previousNode.uid != "" && uid != previousNode.uid {
		previousNode = nodeSnapshot{}
	}
	if !previousNode.capturedAt.IsZero() {
		if snapshot.CapturedAt.Before(previousNode.capturedAt) {
			return 0, ErrSnapshotOutOfOrder
		}
		if snapshot.CapturedAt.Equal(previousNode.capturedAt) {
			return 0, ErrSnapshotAlreadyStored
		}
	}
	containers, notRunning := podhistory.Stored(snapshot, previousNode.containers, previousNode.notRunning, previousNode.capturedAt)
	// previousNode is empty for a node this generation has not seen, and for
	// a node replaced under the same name, whose agent has a new buffer.
	firstCapturedAt := previousNode.firstCapturedAt
	if firstCapturedAt.IsZero() {
		firstCapturedAt = snapshot.CapturedAt
	}
	s.nodes[snapshot.NodeName] = nodeSnapshot{
		uid:             uid,
		capturedAt:      snapshot.CapturedAt,
		receivedAt:      s.now(),
		environment:     snapshot.Environment,
		containers:      containers,
		notRunning:      notRunning,
		firstCapturedAt: firstCapturedAt,
		replayed:        previousNode.replayed,
		pressure:        snapshot.NodePressure,
	}
	s.containerCount = projectedContainers
	stored := s.nodes[snapshot.NodeName]
	s.removed.Replace(replacedNode.listing(), stored.listing(), stored.receivedAt)
	if s.firstSnapshotAt.IsZero() || snapshot.CapturedAt.Before(s.firstSnapshotAt) {
		s.firstSnapshotAt = snapshot.CapturedAt
	}
	if snapshot.CapturedAt.After(s.lastSnapshotAt) {
		s.lastSnapshotAt = snapshot.CapturedAt
	}
	s.lastReceivedAt = s.now()
	historyUID := ""
	if s.replicasEnabled && nodeCompleteness(s.nodes[snapshot.NodeName]) == api.EvidenceComplete {
		historyUID = uid
	}
	s.history.record(snapshot.CapturedAt, containers, historyUID)
	return len(containers), nil
}

func NewStoreWithHistory(opts HistoryOptions) *Store {
	return newStore(opts, DefaultStoreLimits())
}

func NewStoreWithHistoryAndLimits(historyOpts HistoryOptions, limits StoreLimits) *Store {
	return newStore(historyOpts, limits)
}

// ListPodHistory returns the points this collector saw arrive live.
func (s *Store) ListPodHistory(namespace, podName, nodeName string, now time.Time) []api.PodHistory {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.history.list(namespace, podName, nodeName, now, false)
}

// ListPodHistoryWithReliability returns a Pod's series for a reader at the
// given snapshot schema. A reader at schema 10 or later also gets the points
// agents replayed, each marked; an older reader gets live points only.
func (s *Store) ListPodHistoryWithReliability(namespace, podName, nodeName string, now time.Time, schema int) ([]api.PodHistory, api.HistoryReliability) {
	s.mu.Lock()
	defer s.mu.Unlock()
	replayed := schema >= api.HistoryReplaySnapshotSchemaVersion
	series := s.history.list(namespace, podName, nodeName, now, replayed)
	reliability := s.history.scopedReliability(namespace, podName, nodeName, now)
	if !replayed {
		// The reader is given no replayed point, and does not know the block
		// that counts them.
		reliability.Replay = nil
	}
	return series, reliability
}

func (s *Store) ListContainers(now time.Time, ttl time.Duration) []api.ContainerSnapshot {
	return s.ListContainersScoped(ReadScope{}, now, ttl)
}

func (s *Store) ListPods(now time.Time, ttl time.Duration) []api.PodSnapshot {
	return aggregate.Pods(s.ListContainers(now, ttl))
}

func (s *Store) ListNamespaces(now time.Time, ttl time.Duration) []api.NamespaceSnapshot {
	return aggregate.Namespaces(s.ListPods(now, ttl))
}

func (s *Store) Debug(now time.Time, ttl time.Duration) api.StoreDebug {
	shards := s.readShards(now, ttl)
	totalContainers := 0
	staleContainers := 0
	pods := make(map[digestKey]struct{})
	namespaces := make(map[string]struct{})
	hasher := identityBuffer{}
	visitScopedShards(shards, ReadScope{}, func(container api.ContainerSnapshot) {
		totalContainers++
		if container.Freshness == api.EvidenceFreshnessStale {
			staleContainers++
		}
		if key, ok := hasher.pod(container); ok {
			pods[key] = struct{}{}
		}
		if container.Namespace != "" {
			namespaces[container.Namespace] = struct{}{}
		}
	})

	return s.debugWithCounts(now, ttl, totalContainers, staleContainers, len(pods), len(namespaces))
}

func (s *Store) debugWithCounts(now time.Time, ttl time.Duration, totalContainers, staleContainers, pods, namespaces int) api.StoreDebug {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history.prune(now)
	historySeries, historyPoints := s.history.stats()
	var nodeDebug *api.NodeContextDebug
	if s.nodeContextEnabled {
		value := s.nodeContextDebugLocked(now)
		nodeDebug = &value
	}
	return api.StoreDebug{
		NodeContext:     nodeDebug,
		TotalContainers: totalContainers, StaleContainers: staleContainers, NodeRecords: len(s.nodes),
		MaxNodes: s.limits.MaxNodes, MaxContainers: s.limits.MaxContainers,
		Pods: pods, Namespaces: namespaces, HistorySeries: historySeries, HistoryPoints: historyPoints,
		Reliability: s.reliabilityLocked(now, ttl),
		Removed:     s.removedDebugLocked(now),
	}
}

func (s *Store) LatestByNode(_ time.Time) map[string]time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()

	latest := map[string]time.Time{}
	for node, snapshot := range s.nodes {
		if node == "" || snapshot.capturedAt.IsZero() {
			continue
		}
		latest[node] = snapshot.capturedAt
	}
	return latest
}

// CaptureSkewByNode returns, for each node, the collector's receive time minus
// the agent's capture time for the newest stored snapshot. It combines clock
// difference and delivery delay: a node whose clock is behind shows a large
// positive value and is reported stale although it posts on time.
func (s *Store) CaptureSkewByNode() map[string]time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()

	skew := map[string]time.Duration{}
	for node, snapshot := range s.nodes {
		if node == "" || snapshot.capturedAt.IsZero() || snapshot.receivedAt.IsZero() {
			continue
		}
		skew[node] = snapshot.receivedAt.Sub(snapshot.capturedAt)
	}
	return skew
}

func (s *Store) ListNodes(now time.Time, ttl time.Duration) []api.NodeSnapshotStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	nodes := make([]api.NodeSnapshotStatus, 0, max(len(s.nodes), len(s.expectedNodes)))
	seen := make(map[string]struct{}, len(s.nodes))
	for node, snapshot := range s.nodes {
		if node == "" || snapshot.capturedAt.IsZero() {
			continue
		}
		nodes = append(nodes, api.NodeSnapshotStatus{
			NodeName:       node,
			CapturedAt:     snapshot.capturedAt,
			ContainerCount: len(snapshot.containers),
			Stale:          isStale(snapshot.capturedAt, now, ttl),
			Freshness:      freshness(snapshot.capturedAt, now, ttl),
			Completeness:   nodeCompleteness(snapshot),
			Environment:    snapshot.environment,
			Pressure:       statusPressure(snapshot, now, ttl),
		})
		seen[node] = struct{}{}
	}
	for node := range s.expectedNodes {
		if _, exists := seen[node]; exists {
			continue
		}
		nodes = append(nodes, api.NodeSnapshotStatus{
			NodeName: node, Freshness: api.EvidenceFreshnessMissing, Completeness: api.EvidencePartial,
		})
	}
	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].NodeName < nodes[j].NodeName
	})
	return nodes
}

func (s *Store) RecordIngestion(result string, duration time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ingestionResults[result]++
	s.lastIngestionDuration = duration
}

func (s *Store) IngestionStats() api.CollectorIngestionStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	results := make(map[string]uint64, len(s.ingestionResults))
	for result, count := range s.ingestionResults {
		results[result] = count
	}
	return api.CollectorIngestionStats{
		Results:             results,
		LastDurationSeconds: s.lastIngestionDuration.Seconds(),
	}
}

func (s *Store) MaxNodes() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.limits.MaxNodes
}

func isStale(capturedAt time.Time, now time.Time, ttl time.Duration) bool {
	if ttl <= 0 {
		return false
	}
	if capturedAt.IsZero() {
		return true
	}
	return capturedAt.Add(ttl).Before(now)
}

func countPods(containers []api.ContainerSnapshot) int {
	pods := map[string]struct{}{}
	for _, container := range containers {
		if container.Namespace == "" || container.PodName == "" {
			continue
		}
		key := strings.Join([]string{container.Namespace, container.PodUID, container.PodName, container.NodeName}, "\x00")
		pods[key] = struct{}{}
	}
	return len(pods)
}

func countNamespaces(containers []api.ContainerSnapshot) int {
	namespaces := map[string]struct{}{}
	for _, container := range containers {
		if container.Namespace != "" {
			namespaces[container.Namespace] = struct{}{}
		}
	}
	return len(namespaces)
}

func sortContainers(items []api.ContainerSnapshot) {
	sort.Slice(items, func(i, j int) bool {
		left := items[i]
		right := items[j]
		if left.Namespace != right.Namespace {
			return left.Namespace < right.Namespace
		}
		if left.PodName != right.PodName {
			return left.PodName < right.PodName
		}
		if left.ContainerName != right.ContainerName {
			return left.ContainerName < right.ContainerName
		}
		return left.ContainerID < right.ContainerID
	})
}

func sortNotRunning(items []api.NotRunningContainer) {
	sort.Slice(items, func(i, j int) bool {
		left, right := items[i], items[j]
		if left.Namespace != right.Namespace {
			return left.Namespace < right.Namespace
		}
		if left.PodName != right.PodName {
			return left.PodName < right.PodName
		}
		if left.ContainerName != right.ContainerName {
			return left.ContainerName < right.ContainerName
		}
		return left.ContainerID < right.ContainerID
	})
}
