package api

import (
	"encoding/json"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
	"github.com/danushkastanley/kube-memlens/internal/nodecontext"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const CurrentSnapshotSchemaVersion = PressureSnapshotSchemaVersion
const CurrentIncidentSchemaVersion = 2
const CurrentExplanationSchemaVersion = 3
const CurrentRecommendationSchemaVersion = 1
const RestrictedExplanationSchemaVersion = 4
const RestrictedRecommendationSchemaVersion = 2
const MemoryAPIGroup = "memory.kubememlens.io"
const MemoryAPIVersion = "v1alpha1"

type AgentSnapshot struct {
	SchemaVersion int                      `json:"schemaVersion"`
	NodeName      string                   `json:"nodeName"`
	CapturedAt    time.Time                `json:"capturedAt"`
	Environment   NodeEnvironment          `json:"environment"`
	Containers    []ContainerSnapshot      `json:"containers"`
	NodeContext   *nodecontext.Observation `json:"nodeContext,omitempty"`
	// VolumeBatch is the explicitly private producer wire format. Node-only
	// responses and history use NodeContext and never include this batch.
	VolumeBatch json.RawMessage `json:"volumeBatch,omitempty"`
	Topology    json.RawMessage `json:"topology,omitempty"`
	// NotRunning lists containers Kubernetes reports on the Node that have no
	// cgroup in this scan; schema 9 only. They never appear in Containers.
	NotRunning []NotRunningContainer `json:"notRunning,omitempty"`
	// NodePressure is the Node's memory, CPU and I/O pressure from the root
	// cgroup; schema 13 only (ADR 0042).
	NodePressure model.NodePressure `json:"nodePressure,omitzero"`
}

type NodeEnvironment struct {
	CgroupVersion            string    `json:"cgroupVersion"`
	CgroupDriver             string    `json:"cgroupDriver"`
	ContainerRuntimes        []string  `json:"containerRuntimes"`
	CgroupReadErrors         int       `json:"cgroupReadErrors"`
	NodeContextAvailable     bool      `json:"nodeContextAvailable"`
	MemoryPressureStatus     string    `json:"memoryPressureStatus"`
	MemoryPressureSince      time.Time `json:"memoryPressureSince"`
	MemoryAllocatableBytes   uint64    `json:"memoryAllocatableBytes"`
	MemoryAllocatableKnown   bool      `json:"memoryAllocatableKnown"`
	WorkloadContextAvailable bool      `json:"workloadContextAvailable"`
	WorkloadContextErrors    int       `json:"workloadContextErrors"`
}

type ContainerSnapshot struct {
	Namespace        string                `json:"namespace"`
	PodName          string                `json:"podName"`
	PodUID           string                `json:"podUID"`
	ContainerName    string                `json:"containerName"`
	ContainerID      string                `json:"containerID"`
	NodeName         string                `json:"nodeName"`
	CgroupPath       string                `json:"cgroupPath"`
	CapturedAt       time.Time             `json:"capturedAt"`
	Freshness        EvidenceFreshness     `json:"freshness"`
	Completeness     EvidenceCompleteness  `json:"completeness"`
	DeltaStartedAt   time.Time             `json:"deltaStartedAt,omitempty"`
	DeltaWindowKnown bool                  `json:"deltaWindowKnown"`
	Context          ContainerContext      `json:"context"`
	Memory           model.MemoryBreakdown `json:"memory"`
	// PodCgroup duplicates the owning Pod's own cgroup on each of its mapped
	// containers, as Context.Resources.Pod does; schema 8 only.
	PodCgroup model.PodCgroupMemory `json:"podCgroup,omitzero"`
}

// ContainerPage is the bounded read contract used by current clients. Continue
// is opaque and should be supplied unchanged to the next request.
type ContainerPage struct {
	Items    []ContainerSnapshot `json:"items"`
	Continue string              `json:"continue,omitempty"`
	// NotRunning holds the not-running containers whose page key falls in this
	// page's range, so reading every page reads each one once; schema 9 only.
	// Pages are cut on Items alone.
	NotRunning []NotRunningContainer `json:"notRunning,omitempty"`
}

type ContainerContext struct {
	Resources model.ContainerMemoryResources `json:"resources,omitzero"`
	// CPU is the container's CPU request and limit; schema 12 only.
	CPU CPUResources `json:"cpu,omitzero"`

	MemoryRequestBytes         uint64            `json:"memoryRequestBytes"`
	MemoryRequestKnown         bool              `json:"memoryRequestKnown"`
	MemoryLimitBytes           uint64            `json:"memoryLimitBytes"`
	MemoryLimitKnown           bool              `json:"memoryLimitKnown"`
	QoSClass                   string            `json:"qosClass"`
	RestartCount               int32             `json:"restartCount"`
	LastTerminationKnown       bool              `json:"lastTerminationKnown"`
	LastTerminationReason      string            `json:"lastTerminationReason"`
	LastTerminationExitCode    int32             `json:"lastTerminationExitCode"`
	LastTerminationFinishedAt  time.Time         `json:"lastTerminationFinishedAt"`
	PodPhase                   string            `json:"podPhase"`
	PodCreatedAt               time.Time         `json:"podCreatedAt"`
	OwnerKind                  string            `json:"ownerKind"`
	OwnerName                  string            `json:"ownerName"`
	WorkloadKind               string            `json:"workloadKind"`
	WorkloadName               string            `json:"workloadName"`
	NodeMemoryPressure         string            `json:"nodeMemoryPressure"`
	NodeMemoryAllocatable      uint64            `json:"nodeMemoryAllocatable"`
	NodeMemoryAllocatableKnown bool              `json:"nodeMemoryAllocatableKnown"`
	RuntimeClassName           string            `json:"runtimeClassName"`
	MemoryEmptyDirCount        int               `json:"memoryEmptyDirCount"`
	MemoryEmptyDirLimited      int               `json:"memoryEmptyDirLimited"`
	MemoryEmptyDirLimitBytes   uint64            `json:"memoryEmptyDirLimitBytes"`
	Labels                     map[string]string `json:"labels,omitempty"`
	// PodDisruption is the Pod's eviction or disruption; schema 11 only.
	PodDisruption PodDisruption `json:"podDisruption,omitzero"`
}

type PodSnapshot struct {
	Namespace    string                `json:"namespace"`
	PodName      string                `json:"podName"`
	PodUID       string                `json:"podUID"`
	NodeName     string                `json:"nodeName"`
	CapturedAt   time.Time             `json:"capturedAt"`
	Freshness    EvidenceFreshness     `json:"freshness"`
	Completeness EvidenceCompleteness  `json:"completeness"`
	Containers   []ContainerSnapshot   `json:"containers"`
	Context      PodContext            `json:"context"`
	Memory       model.MemoryBreakdown `json:"memory"`
	// PodCgroup is the Pod's own cgroup, taken from its containers; schema 8
	// only. Use EffectiveLimit for the Pod-level limit.
	PodCgroup model.PodCgroupMemory `json:"podCgroup,omitzero"`
	// NotRunning lists the Pod's containers that are not running and were not
	// measured; schema 9 only. A Pod with NotRunning and no Containers has no
	// measured memory, and a summary carries NotRunning only for such a Pod:
	// see PodIsMeasured.
	NotRunning []NotRunningContainer `json:"notRunning,omitempty"`
}

type PodContext struct {
	Resources model.PodMemoryResources `json:"resources,omitzero"`

	MemoryRequestBytes         uint64            `json:"memoryRequestBytes"`
	MemoryRequestContainers    int               `json:"memoryRequestContainers"`
	MemoryLimitBytes           uint64            `json:"memoryLimitBytes"`
	MemoryLimitContainers      int               `json:"memoryLimitContainers"`
	QoSClass                   string            `json:"qosClass"`
	RestartCount               int32             `json:"restartCount"`
	LastTerminationKnown       bool              `json:"lastTerminationKnown"`
	LastTerminationReason      string            `json:"lastTerminationReason"`
	LastTerminationExitCode    int32             `json:"lastTerminationExitCode"`
	LastTerminationFinishedAt  time.Time         `json:"lastTerminationFinishedAt"`
	Phase                      string            `json:"phase"`
	CreatedAt                  time.Time         `json:"createdAt"`
	OwnerKind                  string            `json:"ownerKind"`
	OwnerName                  string            `json:"ownerName"`
	WorkloadKind               string            `json:"workloadKind"`
	WorkloadName               string            `json:"workloadName"`
	NodeMemoryPressure         string            `json:"nodeMemoryPressure"`
	NodeMemoryAllocatable      uint64            `json:"nodeMemoryAllocatable"`
	NodeMemoryAllocatableKnown bool              `json:"nodeMemoryAllocatableKnown"`
	RuntimeClassName           string            `json:"runtimeClassName"`
	MemoryEmptyDirCount        int               `json:"memoryEmptyDirCount"`
	MemoryEmptyDirLimited      int               `json:"memoryEmptyDirLimited"`
	MemoryEmptyDirLimitBytes   uint64            `json:"memoryEmptyDirLimitBytes"`
	Labels                     map[string]string `json:"labels,omitempty"`
	// Disruption is the Pod's eviction or disruption; schema 11 only.
	Disruption PodDisruption `json:"disruption,omitzero"`
}

type NodeContext struct {
	Available              bool      `json:"available"`
	NodeUID                string    `json:"-"`
	MemoryPressureStatus   string    `json:"memoryPressureStatus"`
	MemoryPressureSince    time.Time `json:"memoryPressureSince"`
	MemoryAllocatableBytes uint64    `json:"memoryAllocatableBytes"`
	MemoryAllocatableKnown bool      `json:"memoryAllocatableKnown"`
}

type NamespaceSnapshot struct {
	Namespace    string                `json:"namespace"`
	CapturedAt   time.Time             `json:"capturedAt"`
	Freshness    EvidenceFreshness     `json:"freshness"`
	Completeness EvidenceCompleteness  `json:"completeness"`
	PodCount     int                   `json:"podCount"`
	Memory       model.MemoryBreakdown `json:"memory"`
}

type WorkloadSnapshot struct {
	Namespace       string                `json:"namespace"`
	Kind            string                `json:"kind"`
	Name            string                `json:"name"`
	CapturedAt      time.Time             `json:"capturedAt"`
	Freshness       EvidenceFreshness     `json:"freshness"`
	Completeness    EvidenceCompleteness  `json:"completeness"`
	PodCount        int                   `json:"podCount"`
	LargestPodName  string                `json:"largestPodName"`
	LargestPodBytes uint64                `json:"largestPodBytes"`
	Pods            []PodSnapshot         `json:"pods"`
	Memory          model.MemoryBreakdown `json:"memory"`
}

type PodHistory struct {
	Namespace string               `json:"namespace"`
	PodName   string               `json:"podName"`
	PodUID    string               `json:"podUID"`
	NodeName  string               `json:"nodeName"`
	Points    []MemoryHistoryPoint `json:"points"`
}

type MemoryHistoryPoint struct {
	CapturedAt             time.Time `json:"capturedAt"`
	TotalBytes             uint64    `json:"totalBytes"`
	AnonBytes              uint64    `json:"anonBytes"`
	FileCacheBytes         uint64    `json:"fileCacheBytes"`
	ShmemBytes             uint64    `json:"shmemBytes"`
	SlabReclaimableBytes   uint64    `json:"slabReclaimableBytes"`
	SlabUnreclaimableBytes uint64    `json:"slabUnreclaimableBytes"`
	KernelBytes            uint64    `json:"kernelBytes"`
	SocketBytes            uint64    `json:"socketBytes"`
	PageTableBytes         uint64    `json:"pageTableBytes"`
	FileMappedBytes        uint64    `json:"fileMappedBytes"`
	AnonTHPBytes           uint64    `json:"anonTHPBytes"`
	FileTHPBytes           uint64    `json:"fileTHPBytes"`
	ShmemTHPBytes          uint64    `json:"shmemTHPBytes"`
	ResidualBytes          uint64    `json:"residualBytes"`
	SwapBytes              uint64    `json:"swapBytes"`
	PeakBytes              uint64    `json:"peakBytes"`
	PSISomeAvg10           float64   `json:"psiSomeAvg10"`
	PSIFullAvg10           float64   `json:"psiFullAvg10"`
	OOMEventsDelta         uint64    `json:"oomEventsDelta"`
	OOMKillEventsDelta     uint64    `json:"oomKillEventsDelta"`
	HighEventsDelta        uint64    `json:"highEventsDelta"`
	MaxEventsDelta         uint64    `json:"maxEventsDelta"`
	ReclaimDeltasKnown     bool      `json:"reclaimDeltasKnown"`
	RefaultAnonDelta       uint64    `json:"refaultAnonDelta"`
	RefaultFileDelta       uint64    `json:"refaultFileDelta"`
	PageScanDelta          uint64    `json:"pageScanDelta"`
	PageStealDelta         uint64    `json:"pageStealDelta"`
	MajorFaultsDelta       uint64    `json:"majorFaultsDelta"`
	// Replayed marks a point an agent replayed to this collector generation
	// (ADR 0039). The collector did not see it arrive live.
	Replayed bool `json:"replayed,omitempty"`
}

type IncidentBundle struct {
	SchemaVersion int                   `json:"schemaVersion"`
	CapturedAt    time.Time             `json:"capturedAt"`
	ToolVersion   string                `json:"toolVersion"`
	Redacted      bool                  `json:"redacted"`
	Partial       bool                  `json:"partial,omitempty"`
	Caveats       []string              `json:"caveats,omitempty"`
	Reliability   *CollectorReliability `json:"reliability,omitempty"`
	Pods          []PodSnapshot         `json:"pods"`
	Nodes         []NodeSnapshotStatus  `json:"nodes"`
	Histories     []PodHistory          `json:"histories,omitempty"`
}

type NodeSnapshotStatus struct {
	NodeName       string               `json:"nodeName"`
	CapturedAt     time.Time            `json:"capturedAt"`
	ContainerCount int                  `json:"containerCount"`
	Stale          bool                 `json:"stale"`
	Freshness      EvidenceFreshness    `json:"freshness"`
	Completeness   EvidenceCompleteness `json:"completeness"`
	Environment    NodeEnvironment      `json:"environment"`
	// Pressure names each resource the Node's agent read as under pressure in
	// this snapshot, with no numbers (ADR 0042). Absent for a calm Node, a
	// stale snapshot, and a collector or agent from before schema 13.
	Pressure []nodeanalysis.PressureSummary `json:"pressure,omitempty"`
}

type SnapshotPostResponse struct {
	OK         bool `json:"ok"`
	Containers int  `json:"containers"`
}

type IngestionEpoch struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Epoch             string `json:"epoch"`
	SchemaVersion     int    `json:"schemaVersion"`
	LastSequence      uint64 `json:"lastSequence"`
}

type NodeSnapshotRequest struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	NodeUID           string        `json:"nodeUID"`
	Epoch             string        `json:"epoch"`
	Sequence          uint64        `json:"sequence"`
	Snapshot          AgentSnapshot `json:"snapshot"`
	// Replay is set only at HistoryReplaySnapshotSchemaVersion or later.
	Replay *HistoryReplayPage `json:"replay,omitempty"`
}

type NodeSnapshotResponse struct {
	metav1.TypeMeta `json:",inline"`
	Accepted        bool `json:"accepted"`
	Duplicate       bool `json:"duplicate"`
	Containers      int  `json:"containers"`
}

// PodMemory is the Kubernetes API representation of one current Pod memory
// observation. Snapshot retains the existing collector contract while metadata
// supplies the namespace and name used for resource authorisation.
type PodMemory struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Snapshot          PodSnapshot `json:"snapshot"`
}

// RemovedPodMemory is the last known state of a Pod that no node reports any
// more (ADR 0038). It is served only when a reader asks with removed=true, by
// name or in a RemovedPodMemoryList, never in the ordinary list, and its
// snapshot is not a current value.
type RemovedPodMemory struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	// RemovedAt is the collector's clock when the removal was observed.
	RemovedAt time.Time `json:"removedAt"`
	// LastSeenAt is the capture time of the last snapshot that listed the Pod.
	LastSeenAt time.Time   `json:"lastSeenAt"`
	Snapshot   PodSnapshot `json:"snapshot"`
}

type PodMemoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []PodMemory `json:"items"`
}

type PodMemoryHistory struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Series            []PodHistory       `json:"series"`
	Reliability       HistoryReliability `json:"reliability"`
}

type ContainerMemory struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Snapshot          ContainerSnapshot `json:"snapshot"`
}

type ContainerMemoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []ContainerMemory `json:"items"`
	// NotRunning is paged with Items as ContainerPage.NotRunning is; schema 9
	// only.
	NotRunning []NotRunningContainer `json:"notRunning,omitempty"`
}

type WorkloadMemory struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Snapshot          WorkloadSnapshot `json:"snapshot"`
}

type WorkloadMemoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []WorkloadMemory `json:"items"`
}

type NodeMemory struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Snapshot          NodeSnapshotStatus `json:"snapshot"`
}

type NodeMemoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []NodeMemory `json:"items"`
}

type ClusterStatus struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Store             StoreDebug `json:"store"`
}

type Metrics struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	ContentType       string `json:"contentType"`
	Content           string `json:"content"`
}

type DebugStore struct {
	NodeContext      *NodeContextDebug    `json:"nodeContext,omitempty"`
	TotalContainers  int                  `json:"totalContainers"`
	StaleContainers  int                  `json:"staleContainers"`
	NodeRecords      int                  `json:"nodeRecords"`
	MaxNodes         int                  `json:"maxNodes"`
	MaxContainers    int                  `json:"maxContainers"`
	MaxResponseBytes int                  `json:"maxResponseBytes"`
	Pods             int                  `json:"pods"`
	Namespaces       int                  `json:"namespaces"`
	HistorySeries    int                  `json:"historySeries"`
	HistoryPoints    int                  `json:"historyPoints"`
	Reliability      CollectorReliability `json:"reliability"`
	// Removed is absent from a collector that keeps no removed records, which
	// is different from a collector that keeps them and holds none.
	Removed *RemovedDebug `json:"removed,omitempty"`
}

// RemovedDebug counts the last evidence a collector keeps of containers its
// nodes no longer report (ADR 0038). The records themselves are not here.
type RemovedDebug struct {
	Held int `json:"held"`
	Max  int `json:"max"`
	// Bytes is the estimated memory the held records use and MaxBytes its
	// ceiling. Both are absent from a collector that bounds only the count.
	Bytes    int `json:"bytes,omitempty"`
	MaxBytes int `json:"maxBytes,omitempty"`
	// Dropped counts records deleted at either ceiling in this generation,
	// not those that reached the end of their retention.
	Dropped         uint64     `json:"dropped"`
	OldestRemovedAt *time.Time `json:"oldestRemovedAt,omitempty"`
	// Replayed is how many of the held records an agent gave back after a
	// collector restart (ADR 0039).
	Replayed int `json:"replayed,omitempty"`
}

type EvidenceFreshness string

const (
	EvidenceFreshnessFresh   EvidenceFreshness = "fresh"
	EvidenceFreshnessStale   EvidenceFreshness = "stale"
	EvidenceFreshnessMissing EvidenceFreshness = "missing"
)

type EvidenceCompleteness string

const (
	EvidenceComplete EvidenceCompleteness = "complete"
	EvidencePartial  EvidenceCompleteness = "partial"
)

type CollectorState string

const (
	CollectorRebuilding  CollectorState = "rebuilding"
	CollectorReady       CollectorState = "ready"
	CollectorDegraded    CollectorState = "degraded"
	CollectorStale       CollectorState = "stale"
	CollectorUnavailable CollectorState = "unavailable"
)

type CollectorReliability struct {
	State              CollectorState       `json:"state"`
	Generation         string               `json:"generation"`
	StartedAt          time.Time            `json:"startedAt"`
	TransitionedAt     time.Time            `json:"transitionedAt"`
	FirstSnapshotAt    time.Time            `json:"firstSnapshotAt,omitempty"`
	LastSnapshotAt     time.Time            `json:"lastSnapshotAt,omitempty"`
	LastReceivedAt     time.Time            `json:"lastReceivedAt,omitempty"`
	FreshNodes         int                  `json:"freshNodes"`
	StaleNodes         int                  `json:"staleNodes"`
	MissingNodes       int                  `json:"missingNodes"`
	ExpectedNodes      int                  `json:"expectedNodes"`
	InventoryUpdatedAt time.Time            `json:"inventoryUpdatedAt,omitempty"`
	Completeness       EvidenceCompleteness `json:"completeness"`
	SnapshotTTLSeconds int64                `json:"snapshotTTLSeconds"`
	History            HistoryReliability   `json:"history"`
}

type HistoryReliability struct {
	ResetAt       time.Time            `json:"resetAt"`
	AvailableFrom time.Time            `json:"availableFrom,omitempty"`
	Completeness  EvidenceCompleteness `json:"completeness"`
	DroppedSeries uint64               `json:"droppedSeries"`
	EvictedPoints uint64               `json:"evictedPoints"`
	LastLossAt    time.Time            `json:"lastLossAt,omitempty"`
	// Replay is what agents gave this collector generation back from their
	// history buffers (ADR 0039). It is absent when nothing was replayed.
	Replay *HistoryReplay `json:"replay,omitempty"`
}

type StoreDebug = DebugStore

type CollectorIngestionStats struct {
	Results             map[string]uint64
	LastDurationSeconds float64
}
