package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/incident"
)

// A capture drops a Pod with nothing measured (ADR 0037 section 7), so what
// the command prints must count the Pods the file keeps, and a capture of that
// Pod alone is refused rather than written empty.
func TestCaptureCountsOnlyThePodsTheFileKeeps(t *testing.T) {
	now := time.Now().UTC()
	store := collector.NewStore()
	snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "zq-node-a", CapturedAt: now,
		Containers: []api.ContainerSnapshot{aliasFixtureContainer("zq-web-7f9-abc", "zq-app", now)},
		NotRunning: []api.NotRunningContainer{{Namespace: "zq-shop", PodName: "zq-worker-0", PodUID: "zq-worker-0-uid", ContainerName: "zq-worker",
			ContainerID: "containerd://zq-worker-0", NodeName: "zq-node-a", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}}}
	if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(collector.NewReadHandlerWithOptions(store, collector.DefaultHandlerOptions(time.Minute)))
	defer server.Close()
	capture := func(args ...string) (string, error) {
		var output bytes.Buffer
		command := newCaptureCommand(func() client.Options {
			return client.Options{Mode: client.ConnectionModeHTTP, CollectorURL: server.URL}
		})
		command.SetOut(&output)
		command.SetErr(io.Discard)
		command.SetArgs(args)
		err := command.Execute()
		return output.String(), err
	}

	path := filepath.Join(t.TempDir(), "capture.json")
	printed, err := capture("-n", "zq-shop", "--include-history", "-o", path)
	if err != nil {
		t.Fatalf("namespace capture: %v\n%s", err, printed)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var bundle api.IncidentBundle
	if err := json.Unmarshal(data, &bundle); err != nil {
		t.Fatal(err)
	}
	if len(bundle.Pods) != 1 || !strings.Contains(printed, "(1 Pods,") {
		t.Fatalf("file has %d Pods, command printed %q", len(bundle.Pods), printed)
	}

	_, err = capture("-n", "zq-shop", "--pod", "zq-worker-0", "-o", filepath.Join(t.TempDir(), "worker.json"))
	if !errors.Is(err, incident.ErrNothingMeasured) {
		t.Fatalf("capture of a Pod with nothing measured: err = %v, want ErrNothingMeasured", err)
	}
}
