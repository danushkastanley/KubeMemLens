package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
)

// top shows a Pod with no measured container as not running, with its
// container's state, and never as a row of zero bytes (ADR 0037 section 6).
func TestTopPodsShowsAPodWithNothingMeasuredAsNotRunning(t *testing.T) {
	now := time.Now().UTC()
	crashing := api.PodSnapshot{Namespace: "shop", PodName: "worker-0", CapturedAt: now, Context: api.PodContext{RestartCount: 5},
		NotRunning: []api.NotRunningContainer{{ContainerName: "worker", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"},
			Context: api.ContainerContext{RestartCount: 5}}}}
	quiet := api.PodSnapshot{Namespace: "shop", PodName: "api-0", CapturedAt: now, Memory: model.MemoryBreakdown{TotalBytes: 0},
		Containers: []api.ContainerSnapshot{{ContainerName: "api", CapturedAt: now}}}
	rows := podRows([]api.PodSnapshot{crashing, quiet}, labels.Everything(), fields.Everything())

	var table, encoded bytes.Buffer
	if err := writeTopRows(&table, rows, topOptions{SortBy: "total", Output: "table"}, printPodRows); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(table.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[1], "api-0") || !strings.Contains(lines[2], "worker-0") || !strings.Contains(lines[2], "not running") {
		t.Fatalf("want the measured Pod first and the other shown as not running:\n%s", table.String())
	}
	if err := writeTopRows(&encoded, rows, topOptions{SortBy: "total", Output: "json"}, printPodRows); err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(encoded.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"totalBytes", "anonBytes", "fileCacheBytes", "shmemBytes", "kernelBytes", "residualBytes"} {
		if _, found := decoded[1][field]; found {
			t.Errorf("the not-running row carries %s: %v", field, decoded[1])
		}
		if _, found := decoded[0][field]; !found {
			t.Errorf("the measured row lost %s, which it carries even at zero: %v", field, decoded[0])
		}
	}
	notRunning, _ := decoded[1]["notRunning"].([]any)
	if len(notRunning) != 1 || decoded[1]["diagnosis"] != "not-running" {
		t.Fatalf("not-running row = %v", decoded[1])
	}
}
