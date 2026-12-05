package api

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// schema9Fields are the only fields snapshot schema 9 added. Removing them
// rebuilds a type as schema 8 declared it.
var schema9Fields = map[string]bool{"NotRunning": true}

func notRunningEntry(podName, containerName string) NotRunningContainer {
	return NotRunningContainer{
		Namespace: "tenant-a", PodName: podName, PodUID: "uid-" + podName, ContainerName: containerName,
		ContainerID: "id-" + podName + "-" + containerName, NodeName: "node-a",
		State:   ContainerState{Kind: ContainerStateWaiting, Reason: "CrashLoopBackOff"},
		Context: ContainerContext{RestartCount: 4, LastTerminationKnown: true, LastTerminationReason: "OOMKilled", LastTerminationExitCode: 137},
	}
}

// A measured Pod with one container that is not running, and a Pod whose only
// container is not running.
func schema9Pods() (PodSnapshot, PodSnapshot) {
	measured := resourceSchemaPod()
	measured.NotRunning = []NotRunningContainer{notRunningEntry(measured.PodName, "sidecar")}
	unmeasured := PodSnapshot{Namespace: "tenant-a", PodName: "crashing", PodUID: "uid-crashing", NodeName: "node-a",
		CapturedAt: time.Unix(100, 0).UTC(), NotRunning: []NotRunningContainer{notRunningEntry("crashing", "app")}}
	return measured, unmeasured
}

// Every value a reader or the collector can receive, projected to schema 8 or
// lower, must hold no notRunning key and no Pod with no measured container,
// and must decode with a strict decoder of the schema 8 types into the same
// bytes. The schema 8 types are the current types without NotRunning.
func TestNotRunningIsProjectedForEveryOlderReader(t *testing.T) {
	measured, unmeasured := schema9Pods()
	pods := []PodSnapshot{measured, unmeasured}
	entries := append([]NotRunningContainer{}, measured.NotRunning...)
	entries = append(entries, unmeasured.NotRunning...)
	workload := WorkloadSnapshot{Namespace: "tenant-a", Name: "app", Pods: pods, Memory: measured.Memory}
	agent := AgentSnapshot{SchemaVersion: CurrentSnapshotSchemaVersion, NodeName: "node-a", Containers: measured.Containers, NotRunning: entries}
	before := mustMarshal(t, pods)
	for name, project := range map[string]func(int) any{
		"container page": func(v int) any {
			return SnapshotView(ContainerPage{Items: measured.Containers, Continue: "next", NotRunning: entries}, v)
		},
		"pods": func(v int) any { return SnapshotView(pods, v) },
		"pod":  func(v int) any { return SnapshotView(measured, v) },
		"PodMemory": func(v int) any {
			return SnapshotView(PodMemory{Snapshot: measured}, v)
		},
		"PodMemoryList": func(v int) any {
			return SnapshotView(PodMemoryList{Items: []PodMemory{{Snapshot: unmeasured}, {Snapshot: measured}}}, v)
		},
		"ContainerMemoryList": func(v int) any {
			return SnapshotView(ContainerMemoryList{Items: []ContainerMemory{{Snapshot: measured.Containers[0]}}, NotRunning: entries}, v)
		},
		"workloads":      func(v int) any { return SnapshotView([]WorkloadSnapshot{workload}, v) },
		"WorkloadMemory": func(v int) any { return SnapshotView(WorkloadMemory{Snapshot: workload}, v) },
		"agent snapshot": func(v int) any { return AgentSnapshotForSchema(agent, v) },
	} {
		t.Run(name, func(t *testing.T) {
			current := mustMarshal(t, project(NotRunningSnapshotSchemaVersion))
			shape := shapeWithout(reflect.TypeOf(project(NotRunningSnapshotSchemaVersion)), schema9Fields)
			if !bytes.Contains(current, []byte(`"notRunning"`)) {
				t.Fatal("schema 9 response lost its not-running containers")
			}
			if _, err := reencodeStrict(current, shape); err == nil {
				t.Fatal("the schema 8 decoder accepted notRunning, so this check cannot fail")
			}
			for version := LegacySchemaVersion; version < NotRunningSnapshotSchemaVersion; version++ {
				data := mustMarshal(t, project(version))
				if bytes.Contains(data, []byte(`"notRunning"`)) {
					t.Fatalf("schema %d response carries notRunning: %s", version, data)
				}
				if bytes.Contains(data, []byte(`"crashing"`)) {
					t.Fatalf("schema %d response lists a Pod with no measured container: %s", version, data)
				}
				reencoded, err := reencodeStrict(data, shape)
				if err != nil {
					t.Fatalf("schema 8 strict decoder rejected the schema %d response: %v", version, err)
				}
				if !bytes.Equal(reencoded, data) {
					t.Fatalf("schema %d response is not byte-compatible with schema 8:\n got %s\nwant %s", version, data, reencoded)
				}
			}
		})
	}
	if after := mustMarshal(t, pods); !bytes.Equal(before, after) {
		t.Fatal("projection mutated the stored evidence")
	}
}

// Only a Pod with not-running containers and no measured container lacks
// memory. A summary carries no containers, and is measured unless it lists
// not-running containers.
func TestPodIsMeasured(t *testing.T) {
	measured, unmeasured := schema9Pods()
	summary := measured
	summary.Containers, summary.NotRunning = nil, nil
	for name, test := range map[string]struct {
		pod  PodSnapshot
		want bool
	}{
		"measured Pod with a not-running container": {measured, true},
		"Pod with no measured container":            {unmeasured, false},
		"summary of a measured Pod":                 {summary, true},
	} {
		if got := PodIsMeasured(test.pod); got != test.want {
			t.Errorf("%s: PodIsMeasured = %t, want %t", name, got, test.want)
		}
	}
}

func TestContainerStateValidate(t *testing.T) {
	finished := time.Unix(100, 0)
	for name, test := range map[string]struct {
		state ContainerState
		valid bool
	}{
		"waiting":                      {ContainerState{Kind: ContainerStateWaiting, Reason: "CrashLoopBackOff"}, true},
		"terminated OOMKilled":         {ContainerState{Kind: ContainerStateTerminated, Reason: "OOMKilled", ExitCode: 137, FinishedAt: finished}, true},
		"terminated with exit code 0":  {ContainerState{Kind: ContainerStateTerminated, Reason: "Completed", FinishedAt: finished}, false},
		"waiting with an exit code":    {ContainerState{Kind: ContainerStateWaiting, ExitCode: 1}, false},
		"waiting with a finish time":   {ContainerState{Kind: ContainerStateWaiting, FinishedAt: finished}, false},
		"running":                      {ContainerState{Kind: "running"}, false},
		"empty":                        {ContainerState{}, false},
		"reason longer than 64 bytes":  {ContainerState{Kind: ContainerStateWaiting, Reason: strings.Repeat("r", 65)}, false},
		"negative exit code (signal)":  {ContainerState{Kind: ContainerStateTerminated, ExitCode: -1}, true},
		"waiting with an empty reason": {ContainerState{Kind: ContainerStateWaiting}, true},
	} {
		if err := test.state.Validate(); (err == nil) != test.valid {
			t.Errorf("%s: Validate() = %v, want valid %t", name, err, test.valid)
		}
	}
}

// Without not-running containers a schema 9 value is written exactly as
// schema 8 wrote it: the new field is omitted, not written empty.
func TestValuesWithoutNotRunningKeepTheSchema8Bytes(t *testing.T) {
	pod := resourceSchemaPod()
	for name, value := range map[string]any{
		"PodSnapshot":         pod,
		"ContainerPage":       ContainerPage{Items: pod.Containers},
		"ContainerMemoryList": ContainerMemoryList{Items: []ContainerMemory{{Snapshot: pod.Containers[0]}}},
		"AgentSnapshot":       AgentSnapshot{SchemaVersion: CurrentSnapshotSchemaVersion, NodeName: "node-a", Containers: pod.Containers},
	} {
		t.Run(name, func(t *testing.T) {
			data := mustMarshal(t, value)
			reencoded, err := reencodeStrict(data, shapeWithout(reflect.TypeOf(value), schema9Fields))
			if err != nil || !bytes.Equal(reencoded, data) {
				t.Fatalf("bytes differ from the schema 8 shape (%v):\n got %s\nwant %s", err, data, reencoded)
			}
			var tree map[string]json.RawMessage
			if err := json.Unmarshal(data, &tree); err != nil {
				t.Fatal(err)
			}
			if _, found := tree["notRunning"]; found {
				t.Fatal("an empty notRunning list was written")
			}
		})
	}
}
