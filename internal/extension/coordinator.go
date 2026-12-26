package extension

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/memorytopology"
	"github.com/danushkastanley/kube-memlens/internal/nodecontext"
	"github.com/danushkastanley/kube-memlens/internal/volumecontext"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type AgentClaims struct {
	Role         ProducerRole
	PodUID       string
	NodeName     string
	NodeUID      string
	CredentialID string
}

type CoordinatorOptions struct {
	Handler    collector.HandlerOptions
	MaxAgents  int
	MaxRetired int
	RetiredTTL time.Duration
	Now        func() time.Time
	Epoch      string
}

type Coordinator struct {
	store *collector.Store
	opts  CoordinatorOptions

	mu      sync.Mutex
	epoch   string
	agents  map[string]agentState
	nodes   map[string]string
	retired map[string]time.Time
}

type agentState struct {
	nodeUID  string
	nodeKey  string
	nodeName string
	role     ProducerRole
	sequence uint64
	digest   requestDigest
	response api.NodeSnapshotResponse
}

type IngestionError struct {
	Status  int
	Code    string
	Message string
	Result  string
}

func (e *IngestionError) Error() string {
	return e.Message
}

func NewCoordinator(store *collector.Store, opts CoordinatorOptions) (*Coordinator, error) {
	if store == nil {
		return nil, fmt.Errorf("ingestion store is required")
	}
	if opts.MaxAgents <= 0 {
		return nil, fmt.Errorf("maximum agent identities must be greater than zero")
	}
	if opts.MaxRetired <= 0 {
		opts.MaxRetired = opts.MaxAgents * 4
	}
	if opts.RetiredTTL <= 0 {
		opts.RetiredTTL = 2 * time.Minute
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	epoch := opts.Epoch
	if epoch == "" {
		var value [32]byte
		if _, err := rand.Read(value[:]); err != nil {
			return nil, fmt.Errorf("create ingestion epoch: %w", err)
		}
		epoch = base64.RawURLEncoding.EncodeToString(value[:])
	}
	return &Coordinator{
		store: store, opts: opts, epoch: epoch,
		agents: map[string]agentState{}, nodes: map[string]string{}, retired: map[string]time.Time{},
	}, nil
}

func (c *Coordinator) Epoch(podUID string) api.IngestionEpoch {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneRetired(c.opts.Now())
	return api.IngestionEpoch{
		TypeMeta:      metav1.TypeMeta{APIVersion: api.MemoryAPIGroup + "/" + api.MemoryAPIVersion, Kind: "IngestionEpoch"},
		ObjectMeta:    metav1.ObjectMeta{Name: "current"},
		Epoch:         c.epoch,
		SchemaVersion: api.CurrentSnapshotSchemaVersion,
		LastSequence:  c.agents[podUID].sequence,
	}
}

func (c *Coordinator) Accept(claims AgentClaims, request api.NodeSnapshotRequest) (api.NodeSnapshotResponse, bool, error) {
	if err := validateProducerSnapshot(claims, request.Snapshot); err != nil {
		return api.NodeSnapshotResponse{}, false, reject(403, "producer_scope", err.Error(), "node_mismatch")
	}
	digest, err := digestRequest(request)
	if err != nil {
		return api.NodeSnapshotResponse{}, false, reject(400, "invalid_snapshot", "snapshot request cannot be canonicalised", "invalid_snapshot")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneRetired(c.opts.Now())

	if request.Epoch != c.epoch {
		return api.NodeSnapshotResponse{}, false, reject(409, "epoch_mismatch", "ingestion epoch is no longer current", "epoch_mismatch")
	}
	if request.Snapshot.NodeName != claims.NodeName || request.NodeUID != claims.NodeUID {
		return api.NodeSnapshotResponse{}, false, reject(403, "node_claim_mismatch", "snapshot node does not match the authenticated agent", "node_mismatch")
	}
	if request.Sequence == 0 {
		return api.NodeSnapshotResponse{}, false, reject(400, "invalid_sequence", "sequence must be greater than zero", "invalid_sequence")
	}
	if _, retired := c.retired[claims.instanceKey()]; retired {
		return api.NodeSnapshotResponse{}, false, reject(409, "agent_replaced", "agent instance has been replaced", "replaced_agent")
	}
	state, exists := c.agents[claims.instanceKey()]
	if exists && (state.nodeKey != claims.nodeKey() || state.nodeName != claims.NodeName) {
		return api.NodeSnapshotResponse{}, false, reject(403, "node_claim_mismatch", "producer instance changed Node identity", "node_mismatch")
	}
	if exists && request.Sequence == state.sequence {
		if state.digest.request != digest.request {
			return api.NodeSnapshotResponse{}, false, reject(409, "sequence_conflict", "sequence was already used for different content", "replay_conflict")
		}
		response := state.response
		response.Duplicate = true
		return response, true, nil
	}
	if exists && request.Sequence < state.sequence {
		return api.NodeSnapshotResponse{}, false, reject(409, "sequence_replayed", "snapshot sequence is older than the last accepted sequence", "replayed")
	}
	if !exists && len(c.agents) >= c.opts.MaxAgents {
		c.pruneInactive(c.opts.Now())
	}
	owner := c.nodes[claims.nodeKey()]
	if owner == "" {
		for key, previous := range c.agents {
			if previous.nodeName == claims.NodeName && previous.role == claims.Role {
				owner = key
				break
			}
		}
	}
	newOwner := owner != "" && owner != claims.instanceKey()
	if !exists && !newOwner && len(c.agents) >= c.opts.MaxAgents {
		return api.NodeSnapshotResponse{}, false, reject(507, "agent_capacity", "collector agent identity capacity is exhausted", "agent_capacity")
	}
	if newOwner && len(c.retired) >= c.opts.MaxRetired {
		return api.NodeSnapshotResponse{}, false, reject(507, "retired_agent_capacity", "collector retired identity capacity is exhausted", "agent_capacity")
	}
	if request.APIVersion != api.MemoryAPIGroup+"/"+api.MemoryAPIVersion || request.Kind != "NodeSnapshot" {
		return api.NodeSnapshotResponse{}, false, reject(400, "invalid_type", "request apiVersion or kind is invalid", "invalid_snapshot")
	}
	// A page is a protocol error from anything but an agent at schema 10. What
	// a well-formed page holds is judged by the store, which drops and counts.
	if request.Replay != nil && (claims.Role == NodeContextProducer || request.Snapshot.SchemaVersion < api.HistoryReplaySnapshotSchemaVersion) {
		return api.NodeSnapshotResponse{}, false, reject(400, "invalid_snapshot", fmt.Sprintf("replay requires an agent snapshot at schema %d", api.HistoryReplaySnapshotSchemaVersion), "invalid_snapshot")
	}
	if err := collector.ValidateSnapshot(request.Snapshot, c.opts.Now(), c.opts.Handler); err != nil {
		return api.NodeSnapshotResponse{}, false, reject(400, "invalid_snapshot", err.Error(), "invalid_snapshot")
	}
	var count int
	if claims.Role == NodeContextProducer {
		err = c.store.ReplaceNodeEvidence(*request.Snapshot.NodeContext, request.Snapshot.VolumeBatch, request.Snapshot.Topology)
	} else {
		count, err = c.store.ReplaceAuthenticatedNodeSnapshot(request.Snapshot, claims.NodeUID)
	}
	// The agent sent its last accepted snapshot again under a new sequence.
	// Nothing new was stored, so the answer is a duplicate, not a plain accept.
	resent := errors.Is(err, collector.ErrSnapshotAlreadyStored) && exists && state.digest.content == digest.content
	if resent {
		count, err = state.response.Containers, nil
	}
	if errors.Is(err, collector.ErrSnapshotAlreadyStored) {
		return api.NodeSnapshotResponse{}, false, reject(409, "snapshot_out_of_order", err.Error(), "out_of_order")
	}
	if errors.Is(err, collector.ErrNodeIdentityUnavailable) {
		return api.NodeSnapshotResponse{}, false, reject(409, "node_inventory", err.Error(), "node_mismatch")
	}
	if errors.Is(err, nodecontext.ErrInvalidObservation) || errors.Is(err, memorytopology.ErrInvalid) || errors.Is(err, memorytopology.ErrBounds) {
		return api.NodeSnapshotResponse{}, false, reject(400, "invalid_snapshot", err.Error(), "invalid_snapshot")
	}
	if errors.Is(err, volumecontext.ErrInvalid) || errors.Is(err, volumecontext.ErrScope) {
		return api.NodeSnapshotResponse{}, false, reject(400, "invalid_snapshot", "invalid bounded volume observation", "invalid_snapshot")
	}
	if errors.Is(err, volumecontext.ErrOutOfOrder) {
		return api.NodeSnapshotResponse{}, false, reject(409, "snapshot_out_of_order", err.Error(), "out_of_order")
	}
	if errors.Is(err, collector.ErrSnapshotOutOfOrder) {
		return api.NodeSnapshotResponse{}, false, reject(409, "snapshot_out_of_order", err.Error(), "out_of_order")
	}
	if errors.Is(err, collector.ErrStoreCapacity) {
		return api.NodeSnapshotResponse{}, false, reject(507, "store_capacity", err.Error(), "store_capacity")
	}
	if err != nil {
		return api.NodeSnapshotResponse{}, false, reject(500, "store_error", "store snapshot", "store_error")
	}
	response := api.NodeSnapshotResponse{
		TypeMeta:   metav1.TypeMeta{APIVersion: api.MemoryAPIGroup + "/" + api.MemoryAPIVersion, Kind: "NodeSnapshotResult"},
		Accepted:   true,
		Duplicate:  resent,
		Containers: count,
	}
	// The node's live snapshot is stored, so the store knows what is older.
	if request.Replay != nil {
		c.store.AcceptHistoryReplay(claims.NodeName, *request.Replay, c.opts.Now())
		c.store.AcceptRemovedReplay(claims.NodeName, request.Replay.Removed, c.opts.Now(), c.opts.Handler)
	}
	if newOwner {
		delete(c.nodes, c.agents[owner].nodeKey)
		delete(c.agents, owner)
		c.retired[owner] = c.opts.Now().Add(c.opts.RetiredTTL)
	}
	c.nodes[claims.nodeKey()] = claims.instanceKey()
	c.agents[claims.instanceKey()] = agentState{nodeUID: claims.NodeUID, nodeKey: claims.nodeKey(), nodeName: claims.NodeName, role: claims.Role, sequence: request.Sequence, digest: digest, response: response}
	return response, resent, nil
}

func (c *Coordinator) pruneRetired(now time.Time) {
	for podUID, expiresAt := range c.retired {
		if !expiresAt.After(now) {
			delete(c.retired, podUID)
		}
	}
}

func reject(status int, code, message, result string) *IngestionError {
	return &IngestionError{Status: status, Code: code, Message: message, Result: result}
}
