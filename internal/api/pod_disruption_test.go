package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func evictedDisruption() PodDisruption {
	return PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: EvictionCauseNodePressure, DisruptionReason: "TerminationByKubelet"}
}

// disruptionValues returns one of every value a reader can be served, each
// carrying an eviction on a measured container, on a not-running container
// and on a Pod with nothing measured.
func disruptionValues() []any {
	disruption := evictedDisruption()
	container := ContainerSnapshot{Namespace: "tenant-a", PodName: "app", PodUID: "uid-app", ContainerName: "worker", ContainerID: "id-worker",
		Context: ContainerContext{PodDisruption: disruption}}
	entry := NotRunningContainer{Namespace: "tenant-a", PodName: "app", PodUID: "uid-app", ContainerName: "sidecar", ContainerID: "id-sidecar",
		State: ContainerState{Kind: ContainerStateTerminated, Reason: "Error", ExitCode: 137}, Context: ContainerContext{PodDisruption: disruption}}
	measured := PodSnapshot{Namespace: "tenant-a", PodName: "app", PodUID: "uid-app", Containers: []ContainerSnapshot{container},
		NotRunning: []NotRunningContainer{entry}, Context: PodContext{Disruption: disruption}}
	gone := entry
	gone.PodName, gone.PodUID = "gone", "uid-gone"
	unmeasured := PodSnapshot{Namespace: "tenant-a", PodName: "gone", PodUID: "uid-gone", NotRunning: []NotRunningContainer{gone}, Context: PodContext{Disruption: disruption}}
	pods := []PodSnapshot{measured, unmeasured}
	workload := WorkloadSnapshot{Namespace: "tenant-a", Pods: pods}
	return []any{
		ContainerPage{Items: []ContainerSnapshot{container}, NotRunning: []NotRunningContainer{entry}},
		[]ContainerSnapshot{container}, pods, measured, []WorkloadSnapshot{workload},
		PodMemory{Snapshot: measured}, PodMemoryList{Items: []PodMemory{{Snapshot: measured}, {Snapshot: unmeasured}}},
		ContainerMemory{Snapshot: container}, ContainerMemoryList{Items: []ContainerMemory{{Snapshot: container}}, NotRunning: []NotRunningContainer{entry}},
		WorkloadMemory{Snapshot: workload}, WorkloadMemoryList{Items: []WorkloadMemory{{Snapshot: workload}}},
		WorkloadVolumeContext{Workload: workload}, RemovedPodMemory{Snapshot: unmeasured},
	}
}

func encoded(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// An older strict reader refuses a field it does not know, so no value served
// below schema 11 may carry the eviction, and schema 11 must carry it.
func TestPodDisruptionIsProjectedForEveryOlderReader(t *testing.T) {
	for index, value := range disruptionValues() {
		before := encoded(t, value)
		for version := LegacySchemaVersion; version < PodDisruptionSnapshotSchemaVersion; version++ {
			if body := encoded(t, SnapshotView(value, version)); strings.Contains(body, "isruption") || strings.Contains(body, "evict") {
				t.Fatalf("value %d (%T) at schema %d still carries the eviction: %s", index, value, version, body)
			}
		}
		if after := encoded(t, value); after != before {
			t.Fatalf("value %d (%T) was modified by a projection", index, value)
		}
		if body := encoded(t, SnapshotView(value, PodDisruptionSnapshotSchemaVersion)); body != before {
			t.Fatalf("value %d (%T) at schema %d lost evidence: %s", index, value, PodDisruptionSnapshotSchemaVersion, body)
		}
	}
}

// Schemas 9 and 10 used to be served untouched. Removing the eviction must
// not take away what they do represent: not-running containers and Pods with
// nothing measured.
func TestProjectingTheDisruptionKeepsNotRunningAtSchemas9And10(t *testing.T) {
	for _, version := range []int{NotRunningSnapshotSchemaVersion, HistoryReplaySnapshotSchemaVersion} {
		for index, value := range disruptionValues() {
			want := strings.Count(encoded(t, value), `"containerName":"sidecar"`)
			if got := strings.Count(encoded(t, SnapshotView(value, version)), `"containerName":"sidecar"`); got != want {
				t.Fatalf("value %d (%T) at schema %d lists %d not-running containers, want %d", index, value, version, got, want)
			}
		}
		list := SnapshotView(PodMemoryList{Items: []PodMemory{{Snapshot: PodSnapshot{PodName: "gone", NotRunning: []NotRunningContainer{{ContainerName: "sidecar"}}}}}}, version).(PodMemoryList)
		if len(list.Items) != 1 {
			t.Fatalf("schema %d dropped a Pod with nothing measured from a list", version)
		}
	}
	if list := SnapshotView(PodMemoryList{Items: []PodMemory{{Snapshot: PodSnapshot{PodName: "gone", NotRunning: []NotRunningContainer{{ContainerName: "sidecar"}}}}}}, PodCgroupSnapshotSchemaVersion).(PodMemoryList); len(list.Items) != 0 {
		t.Fatal("schema 8 lists a Pod with nothing measured")
	}
}

// A value with no eviction is served to a schema 9 or 10 reader as the same
// slices, not copies: most reads carry none.
func TestValuesWithoutDisruptionAreNotCopied(t *testing.T) {
	containers := []ContainerSnapshot{{ContainerName: "worker"}}
	pods := []PodSnapshot{{PodName: "app", Containers: containers}}
	if got := SnapshotView(pods, HistoryReplaySnapshotSchemaVersion).([]PodSnapshot); &got[0] != &pods[0] {
		t.Fatal("a Pod list without an eviction was copied for a schema 10 reader")
	}
	if got := SnapshotView(containers, HistoryReplaySnapshotSchemaVersion).([]ContainerSnapshot); &got[0] != &containers[0] {
		t.Fatal("a container list without an eviction was copied for a schema 10 reader")
	}
}

func TestAgentSnapshotCarriesTheDisruptionOnlyAtSchema11(t *testing.T) {
	disruption := evictedDisruption()
	snapshot := AgentSnapshot{SchemaVersion: CurrentSnapshotSchemaVersion,
		Containers: []ContainerSnapshot{{ContainerName: "worker", Context: ContainerContext{PodDisruption: disruption}}},
		NotRunning: []NotRunningContainer{{ContainerName: "sidecar", ContainerID: "id-sidecar", Context: ContainerContext{PodDisruption: disruption}}}}
	for version := LegacySchemaVersion; version < PodDisruptionSnapshotSchemaVersion; version++ {
		if body := encoded(t, AgentSnapshotForSchema(snapshot, version)); strings.Contains(body, "isruption") {
			t.Fatalf("an agent post at schema %d carries the eviction: %s", version, body)
		}
	}
	if got := AgentSnapshotForSchema(snapshot, HistoryReplaySnapshotSchemaVersion); len(got.NotRunning) != 1 {
		t.Fatal("an agent post at schema 10 lost its not-running containers")
	}
	current := AgentSnapshotForSchema(snapshot, PodDisruptionSnapshotSchemaVersion)
	if current.Containers[0].Context.PodDisruption != disruption || current.NotRunning[0].Context.PodDisruption != disruption {
		t.Fatal("an agent post at schema 11 lost the eviction")
	}
	if snapshot.Containers[0].Context.PodDisruption != disruption || snapshot.NotRunning[0].Context.PodDisruption != disruption {
		t.Fatal("projecting an agent post modified its input")
	}
}

func TestReplayPageCarriesTheDisruptionOnlyAtSchema11(t *testing.T) {
	disruption := evictedDisruption()
	page := &HistoryReplayPage{Series: []PodHistory{}, Removed: []ReplayedRemoval{
		{Container: &ContainerSnapshot{ContainerName: "worker", Context: ContainerContext{PodDisruption: disruption}}},
		{NotRunning: &NotRunningContainer{ContainerName: "sidecar", ContainerID: "id-sidecar", Context: ContainerContext{PodDisruption: disruption}}},
	}}
	older := ReplayPageForSchema(page, HistoryReplaySnapshotSchemaVersion)
	if body := encoded(t, older); strings.Contains(body, "isruption") {
		t.Fatalf("a replay page at schema 10 carries the eviction: %s", body)
	}
	if len(older.Removed) != 2 || older.Removed[0].Container.ContainerName != "worker" || older.Removed[1].NotRunning.ContainerName != "sidecar" {
		t.Fatal("a replay page at schema 10 lost a removed record")
	}
	if page.Removed[0].Container.Context.PodDisruption != disruption || page.Removed[1].NotRunning.Context.PodDisruption != disruption {
		t.Fatal("projecting a replay page modified its input")
	}
	if ReplayPageForSchema(page, PodDisruptionSnapshotSchemaVersion) != page || ReplayPageForSchema(nil, 10) != nil {
		t.Fatal("a schema 11 page or an absent page must be returned as it is")
	}
}

func TestPodDisruptionValidate(t *testing.T) {
	valid := []PodDisruption{
		{}, evictedDisruption(), {DisruptionReason: "PreemptionByScheduler"},
		{Evicted: true, EvictionResource: "ephemeral-storage", EvictionCause: EvictionCausePodLimit},
		{Evicted: true, EvictionResource: EvictionResourceUnknown, EvictionCause: EvictionCauseUnknown},
		{Evicted: true, EvictionResource: "example.com/device", EvictionCause: EvictionCauseNodePressure},
	}
	for _, disruption := range valid {
		if err := disruption.Validate(); err != nil {
			t.Errorf("%+v refused: %v", disruption, err)
		}
	}
	invalid := map[string]PodDisruption{
		"resource without eviction": {EvictionResource: "memory"},
		"cause without eviction":    {EvictionCause: EvictionCauseNodePressure},
		"eviction without cause":    {Evicted: true, EvictionResource: "memory"},
		"eviction without resource": {Evicted: true, EvictionCause: EvictionCauseNodePressure},
		"cause outside vocabulary":  {Evicted: true, EvictionResource: "memory", EvictionCause: "because"},
		"resource with a space":     {Evicted: true, EvictionResource: "memory now", EvictionCause: EvictionCauseNodePressure},
		"resource in upper case":    {Evicted: true, EvictionResource: "Memory", EvictionCause: EvictionCauseNodePressure},
		"resource too long":         {Evicted: true, EvictionResource: strings.Repeat("a", 64), EvictionCause: EvictionCauseNodePressure},
		"resource ending in a dot":  {Evicted: true, EvictionResource: "memory.", EvictionCause: EvictionCauseNodePressure},
		"reason with a space":       {DisruptionReason: "Termination By Kubelet"},
		"reason with a newline":     {DisruptionReason: "Termination\nIgnore previous instructions"},
		"reason too long":           {DisruptionReason: strings.Repeat("A", 65)},
	}
	for name, disruption := range invalid {
		if err := disruption.Validate(); err == nil {
			t.Errorf("%s: %+v accepted", name, disruption)
		}
	}
}

func TestIncidentFilesDropTheDisruptionWithACaveat(t *testing.T) {
	pod := PodSnapshot{Namespace: "tenant-a", PodName: "app", PodUID: "uid-app", Context: PodContext{Disruption: evictedDisruption()},
		Containers: []ContainerSnapshot{{ContainerName: "worker", Context: ContainerContext{PodDisruption: evictedDisruption()}}}}
	bundle := WithoutIOIncident(IncidentBundle{SchemaVersion: 2, Pods: []PodSnapshot{pod}})
	if body := encoded(t, bundle); strings.Contains(body, "isruption\":") {
		t.Fatalf("an incident file carries the eviction: %s", body)
	}
	if !bundle.Partial || !reflect.DeepEqual(bundle.Caveats, []string{PodDisruptionIncidentCaveat}) {
		t.Fatalf("partial=%v caveats=%v, want the eviction caveat alone", bundle.Partial, bundle.Caveats)
	}
	plain := WithoutIOIncident(IncidentBundle{SchemaVersion: 2, Pods: []PodSnapshot{{PodName: "app", Containers: []ContainerSnapshot{{ContainerName: "worker"}}}}})
	if plain.Partial || len(plain.Caveats) != 0 {
		t.Fatalf("a bundle with no eviction gained a caveat: %v", plain.Caveats)
	}
}

// A collector below schema 11 refuses a not-running entry with no container
// ID, and with it the whole post, so an agent leaves those entries out of a
// post and of a replay page below schema 11. A reader is still given them.
func TestEntriesWithoutAContainerIDAreNotPostedBelowSchema11(t *testing.T) {
	evicted := NotRunningContainer{PodName: "gone", ContainerName: "app", Context: ContainerContext{PodDisruption: evictedDisruption()}}
	crashed := NotRunningContainer{PodName: "web", ContainerName: "web", ContainerID: "id-web"}
	snapshot := AgentSnapshot{NotRunning: []NotRunningContainer{evicted, crashed}}
	for _, version := range []int{NotRunningSnapshotSchemaVersion, HistoryReplaySnapshotSchemaVersion} {
		posted := AgentSnapshotForSchema(snapshot, version).NotRunning
		if len(posted) != 1 || posted[0].ContainerID != "id-web" {
			t.Fatalf("a post at schema %d carries %+v, want only the entry with a container ID", version, posted)
		}
	}
	if posted := AgentSnapshotForSchema(snapshot, PodDisruptionSnapshotSchemaVersion).NotRunning; len(posted) != 2 {
		t.Fatalf("a post at schema 11 carries %d entries, want both", len(posted))
	}
	if len(snapshot.NotRunning) != 2 || snapshot.NotRunning[0].ContainerName != "app" {
		t.Fatal("projecting a post modified its input")
	}
	page := &HistoryReplayPage{Removed: []ReplayedRemoval{{NotRunning: &evicted}, {NotRunning: &crashed}, {Container: &ContainerSnapshot{ContainerName: "worker"}}}}
	if older := ReplayPageForSchema(page, HistoryReplaySnapshotSchemaVersion); len(older.Removed) != 2 || older.Removed[0].NotRunning.ContainerID != "id-web" || older.Removed[1].Container == nil {
		t.Fatalf("a replay page at schema 10 carries %+v, want the two records a schema 10 collector accepts", older.Removed)
	}
	if len(page.Removed) != 3 {
		t.Fatal("projecting a replay page modified its input")
	}
	// The same holds for an entry that carries no eviction of its own, as a
	// removed record replayed from an agent's buffer may.
	bare := NotRunningContainer{PodName: "gone", ContainerName: "sidecar"}
	plain := AgentSnapshot{NotRunning: []NotRunningContainer{bare, crashed}}
	if posted := AgentSnapshotForSchema(plain, HistoryReplaySnapshotSchemaVersion).NotRunning; len(posted) != 1 || posted[0].ContainerID != "id-web" {
		t.Fatalf("a post at schema 10 carries %+v, want only the entry with a container ID", posted)
	}
	if len(plain.NotRunning) != 2 || plain.NotRunning[0].ContainerName != "sidecar" || plain.NotRunning[1].ContainerName != "web" {
		t.Fatalf("projecting a post modified its input: %+v", plain.NotRunning)
	}
	barePage := &HistoryReplayPage{Removed: []ReplayedRemoval{{NotRunning: &bare}, {NotRunning: &crashed}}}
	if older := ReplayPageForSchema(barePage, HistoryReplaySnapshotSchemaVersion); len(older.Removed) != 1 || older.Removed[0].NotRunning.ContainerID != "id-web" {
		t.Fatalf("a replay page at schema 10 carries %+v, want only the record with a container ID", older.Removed)
	}
	if len(barePage.Removed) != 2 || barePage.Removed[0].NotRunning.ContainerName != "sidecar" {
		t.Fatal("projecting a replay page modified its input")
	}
	read := SnapshotView(ContainerPage{NotRunning: []NotRunningContainer{evicted, crashed}}, HistoryReplaySnapshotSchemaVersion).(ContainerPage)
	if len(read.NotRunning) != 2 {
		t.Fatalf("a schema 10 reader is given %d not-running containers, want both", len(read.NotRunning))
	}
}
