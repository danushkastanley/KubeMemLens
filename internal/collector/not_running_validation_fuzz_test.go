package collector

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// notRunningDefects each break one rule of ADR 0037 section 5 in a valid
// snapshot. The name is what the refusal must mention.
var notRunningDefects = []struct {
	name   string
	breaks func(*api.AgentSnapshot, *HandlerOptions)
}{
	{"notRunning requires snapshot schema 9", func(s *api.AgentSnapshot, _ *HandlerOptions) { s.SchemaVersion = api.PodCgroupSnapshotSchemaVersion }},
	{"containerID is duplicated", func(s *api.AgentSnapshot, _ *HandlerOptions) {
		s.NotRunning[len(s.NotRunning)-1].ContainerID = s.Containers[0].ContainerID
	}},
	{"containerID is duplicated", func(s *api.AgentSnapshot, _ *HandlerOptions) {
		s.NotRunning = append(s.NotRunning, s.NotRunning[0])
	}},
	{"together exceed maximum", func(s *api.AgentSnapshot, o *HandlerOptions) {
		o.MaxContainers = len(s.Containers) + len(s.NotRunning) - 1
	}},
	{"podName is required", func(s *api.AgentSnapshot, _ *HandlerOptions) { s.NotRunning[0].PodName = " " }},
	{"containerID exceeds 256 bytes", func(s *api.AgentSnapshot, _ *HandlerOptions) {
		s.NotRunning[0].ContainerID = strings.Repeat("c", 257)
	}},
	{"nodeName does not match", func(s *api.AgentSnapshot, _ *HandlerOptions) { s.NotRunning[0].NodeName = "node-z" }},
	{"state", func(s *api.AgentSnapshot, _ *HandlerOptions) {
		s.NotRunning[0].State = api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "Completed"}
	}},
	{"state.reason contains a control character", func(s *api.AgentSnapshot, _ *HandlerOptions) {
		s.NotRunning[0].State.Reason = "Crash\x1b[2J"
	}},
	{"context.ownerName contains a control character", func(s *api.AgentSnapshot, _ *HandlerOptions) {
		s.NotRunning[0].Context.OwnerName = "api‮"
	}},
	{"context: restartCount must not be negative", func(s *api.AgentSnapshot, _ *HandlerOptions) {
		s.NotRunning[0].Context.RestartCount = -1
	}},
	{"Pod resource context differs", func(s *api.AgentSnapshot, _ *HandlerOptions) {
		s.NotRunning[0].Context.Resources.Pod = model.PodMemoryResources{Configured: model.MemoryResourceBudget{Limit: model.ResourceValue{Bytes: 1, Known: true}}}
		s.Containers[0].PodName, s.Containers[0].PodUID = s.NotRunning[0].PodName, s.NotRunning[0].PodUID
		s.Containers[0].Namespace = s.NotRunning[0].Namespace
		s.Containers[0].Context.Resources.Pod = model.PodMemoryResources{Configured: model.MemoryResourceBudget{Limit: model.ResourceValue{Bytes: 2, Known: true}}}
	}},
	{"Pod cgroup differs", func(s *api.AgentSnapshot, _ *HandlerOptions) {
		s.NotRunning[0].PodCgroup = model.PodCgroupMemory{CurrentBytes: 1, CurrentKnown: true}
		s.Containers[0].PodName, s.Containers[0].PodUID = s.NotRunning[0].PodName, s.NotRunning[0].PodUID
		s.Containers[0].Namespace = s.NotRunning[0].Namespace
		s.Containers[0].PodCgroup = model.PodCgroupMemory{CurrentBytes: 2, CurrentKnown: true}
	}},
}

// A generated valid schema 9 snapshot is accepted and its not-running
// containers are read back unchanged; each defect alone is refused with an
// error that names it.
func FuzzValidateNotRunning(f *testing.F) {
	for defect := range len(notRunningDefects) + 1 {
		f.Add(uint64(defect)*31+1, uint8(defect))
	}
	f.Fuzz(func(t *testing.T, seed uint64, rawDefect uint8) {
		now := time.Unix(1_800_000_000, 0).UTC()
		snapshot := validNotRunningSnapshot(seed, now)
		opts := DefaultHandlerOptions(time.Minute)
		defect := int(rawDefect) % (len(notRunningDefects) + 1)
		if defect == len(notRunningDefects) {
			if err := ValidateSnapshot(snapshot, now, opts); err != nil {
				t.Fatalf("valid snapshot refused: %v", err)
			}
			checkNotRunningStored(t, snapshot, now)
			return
		}
		notRunningDefects[defect].breaks(&snapshot, &opts)
		err := ValidateSnapshot(snapshot, now, opts)
		if err == nil || !strings.Contains(err.Error(), notRunningDefects[defect].name) {
			t.Fatalf("defect %q: ValidateSnapshot = %v", notRunningDefects[defect].name, err)
		}
	})
}

func validNotRunningSnapshot(seed uint64, now time.Time) api.AgentSnapshot {
	random := rand.New(rand.NewPCG(seed, ^seed))
	snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: now}
	for index := range 1 + random.IntN(4) {
		snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{
			Namespace: "team-a", PodName: fmt.Sprintf("running-%d", index), PodUID: fmt.Sprintf("uid-running-%d", index),
			ContainerName: "app", ContainerID: fmt.Sprintf("running-%d", index), NodeName: "node-a",
		})
	}
	for index := range 1 + random.IntN(4) {
		state := api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}
		if random.IntN(2) == 0 {
			state = api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "OOMKilled", ExitCode: 137, FinishedAt: now.Add(-time.Second)}
		}
		snapshot.NotRunning = append(snapshot.NotRunning, api.NotRunningContainer{
			Namespace: []string{"team-a", "team-b"}[random.IntN(2)], PodName: fmt.Sprintf("failing-%d", index),
			PodUID: fmt.Sprintf("uid-failing-%d", index), ContainerName: "app", ContainerID: fmt.Sprintf("failing-%d", index),
			NodeName: []string{"", "node-a"}[random.IntN(2)], State: state,
			Context:   api.ContainerContext{RestartCount: int32(random.IntN(9)), OwnerKind: "ReplicaSet", OwnerName: "api-5d8f"},
			PodCgroup: model.PodCgroupMemory{CurrentBytes: uint64(random.IntN(1 << 20)), CurrentKnown: true},
		})
	}
	return snapshot
}

func checkNotRunningStored(t *testing.T, snapshot api.AgentSnapshot, now time.Time) {
	t.Helper()
	store := NewStore()
	if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
		t.Fatalf("ReplaceNodeSnapshot: %v", err)
	}
	stored := store.ListNotRunningScoped(ReadScope{}, now, time.Minute)
	if len(stored) != len(snapshot.NotRunning) {
		t.Fatalf("stored %d not-running containers, posted %d", len(stored), len(snapshot.NotRunning))
	}
	posted := map[string]api.NotRunningContainer{}
	for _, entry := range snapshot.NotRunning {
		posted[entry.ContainerID] = entry
	}
	for _, entry := range stored {
		want := posted[entry.ContainerID]
		if entry.State != want.State || entry.Context.RestartCount != want.Context.RestartCount || entry.NodeName != snapshot.NodeName ||
			!entry.CapturedAt.Equal(snapshot.CapturedAt) || entry.PodCgroup.CurrentBytes != want.PodCgroup.CurrentBytes {
			t.Fatalf("stored %+v, posted %+v", entry, want)
		}
	}
}
