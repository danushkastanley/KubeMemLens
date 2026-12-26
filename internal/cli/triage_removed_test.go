package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/mcpserver"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// removedLister is a connection that lists removed Pods, or fails to.
type removedLister struct {
	client.SnapshotReader
	list  client.RemovedPodList
	err   error
	asked *time.Duration
}

func (r removedLister) RemovedPods(_ context.Context, since time.Duration) (client.RemovedPodList, error) {
	if r.asked != nil {
		*r.asked = since
	}
	return r.list, r.err
}

func removedFixture() client.RemovedPodList {
	at := time.Date(2026, 12, 26, 15, 54, 32, 0, time.UTC)
	killed := api.PodSnapshot{Namespace: "shop", PodName: "checkout-7d9", NodeName: "node-a"}
	killed.Context.LastTerminationKnown, killed.Context.LastTerminationReason = true, "OOMKilled"
	killed.Context.WorkloadKind, killed.Context.WorkloadName = "Deployment", "checkout"
	evicted := api.PodSnapshot{Namespace: "shop", PodName: "cache-0", NodeName: "node-b"}
	evicted.Context.Disruption = api.PodDisruption{Evicted: true, EvictionResource: "ephemeral-storage", EvictionCause: api.EvictionCausePodLimit}
	return client.RemovedPodList{NotListed: 2, Pods: []client.RemovedPod{
		{RemovedAt: at, LastSeenAt: at.Add(-5 * time.Second), Snapshot: killed},
		{RemovedAt: at.Add(-10 * time.Minute), LastSeenAt: at.Add(-10*time.Minute - 5*time.Second), Snapshot: evicted},
	}}
}

// The section comes from the collector's list for the window asked. A
// connection that cannot list, or a collector that does not answer, gives a
// warning and no section: an empty section would say nothing was removed.
func TestRemovedSectionIsBuiltFromTheListOrReplacedByAWarning(t *testing.T) {
	opts := triage.Options{Namespace: "shop", Commands: triage.CommandsDeep}
	var asked time.Duration
	section, warning := removedSection(context.Background(), removedLister{list: removedFixture(), asked: &asked}, 30*time.Minute, opts)
	if warning != nil || section == nil || asked != 30*time.Minute || len(section.Pods) != 2 || section.PodsNotListed != 2 || section.Since != "30m0s" {
		t.Fatalf("section = %+v, warning %v, asked %s", section, warning, asked)
	}
	for name, reader := range map[string]client.SnapshotReader{
		"a connection that cannot list removed Pods": struct{ client.SnapshotReader }{},
		"a collector that does not answer":           removedLister{err: &client.ReadError{Kind: client.ReadErrorNotFound, Operation: "list removed Pods"}},
	} {
		section, warning := removedSection(context.Background(), reader, 30*time.Minute, opts)
		if section != nil || warning == nil || warning.Code != "removed-pods-not-available" {
			t.Errorf("%s: section %+v, warning %+v; want no section and the warning", name, section, warning)
		}
	}
}

// Text sets the removed Pods apart from the ranking and says they are not.
func TestTriageTextListsRemovedPodsApartFromTheRanking(t *testing.T) {
	section, _ := removedSection(context.Background(), removedLister{list: removedFixture()}, 30*time.Minute, triage.Options{Namespace: "shop"})
	var text bytes.Buffer
	if err := printRemovedPods(&text, section); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Removed in the last 30m after an OOM kill or an eviction (last recorded state, not ranked):",
		"REMOVED (UTC)", "15:54:32       OOM killed", "shop/checkout-7d9", "Deployment/checkout", "node-a",
		"15:44:32       evicted (ephemeral-storage)", "shop/cache-0", "2 more not listed",
	} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text lacks %q:\n%s", want, text.String())
		}
	}
	text.Reset()
	if err := printRemovedPods(&text, &triage.Removed{Since: "1h0m0s", Pods: []triage.RemovedPod{}}); err != nil || !strings.Contains(text.String(), "in the last 1h after an OOM kill or an eviction: none on record") {
		t.Fatalf("an empty section printed %q (%v)", text.String(), err)
	}
	text.Reset()
	if err := printRemovedPods(&text, nil); err != nil || text.Len() != 0 {
		t.Fatalf("without --since the text gained %q", text.String())
	}
}

// --since outside the records' retention is a mistake on the command line.
func TestTriageSinceOutOfRangeIsAnInvalidArgument(t *testing.T) {
	for _, since := range []string{"2h", "-5m"} {
		var stdout, stderr bytes.Buffer
		root := NewRootCommand(&stdout, &stderr)
		root.SetArgs([]string{"triage", "--since", since, "-n", "payments", "-o", "json"})
		err := root.Execute()
		var exitErr *output.ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitUsage || !strings.Contains(err.Error(), "--since must be between 0 and 1h0m0s") {
			t.Fatalf("--since %s: error = %v, want exit status %d naming the range", since, err, output.ExitUsage)
		}
		var doc triageDocument
		if decodeErr := json.Unmarshal(stdout.Bytes(), &doc); decodeErr != nil || doc.Kind != output.KindError || doc.Data.Code != output.CodeInvalidArgument {
			t.Fatalf("--since %s: document = %+v (%v), want an Error with invalid-argument", since, doc, decodeErr)
		}
	}
}

// Over the collector's own API, which does not list removed Pods, --since is
// answered with a warning and no removed section; without --since the
// document has neither.
func TestTriageSinceOverAConnectionWithoutTheListWarns(t *testing.T) {
	store := collector.NewStore()
	seen := time.Now().UTC()
	if _, err := store.ReplaceNodeSnapshot(api.AgentSnapshot{NodeName: "node-a", CapturedAt: seen, Containers: []api.ContainerSnapshot{
		{Namespace: "payments", PodName: "api", PodUID: "uid-api", ContainerName: "app", ContainerID: "c1", NodeName: "node-a", CapturedAt: seen}}}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(collector.NewReadHandlerWithOptions(store, collector.DefaultHandlerOptions(time.Minute)))
	t.Cleanup(server.Close)
	run := func(args ...string) map[string]any {
		var stdout bytes.Buffer
		command := newTriageCommand(func() client.Options {
			return client.Options{Mode: client.ConnectionModeHTTP, CollectorURL: server.URL}
		})
		command.SetOut(&stdout)
		command.SetArgs(append([]string{"-n", "payments", "-o", "json"}, args...))
		if err := command.Execute(); err != nil {
			t.Fatalf("triage %v failed: %v", args, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	with := run("--since", "30m")
	if _, has := with["data"].(map[string]any)["removed"]; has || !strings.Contains(string(mustJSON(t, with["warnings"])), "removed-pods-not-available") {
		t.Fatalf("with --since: data.removed present=%v, warnings %s", has, mustJSON(t, with["warnings"]))
	}
	without := run()
	if _, has := without["data"].(map[string]any)["removed"]; has || strings.Contains(string(mustJSON(t, without["warnings"])), "removed-pods") {
		t.Fatalf("without --since the document mentions removed Pods: %s", mustJSON(t, without))
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// A removed Pod's history ends with when it was removed and how it ended; a
// current Pod's history gains nothing.
func TestHistoryOfARemovedPodEndsWithItsOutcome(t *testing.T) {
	list := removedFixture()
	neither := client.RemovedPod{RemovedAt: list.Pods[0].RemovedAt, Snapshot: api.PodSnapshot{Namespace: "shop", PodName: "quiet"}}
	reader := podsAndRemoved{removed: map[string]client.RemovedPod{"shop/checkout-7d9": list.Pods[0], "shop/cache-0": list.Pods[1], "shop/quiet": neither}}
	for pod, want := range map[string]string{
		"checkout-7d9": "Removed at 2026-12-26T15:54:32Z; last recorded outcome: OOM killed.\n",
		"cache-0":      "Removed at 2026-12-26T15:44:32Z; last recorded outcome: evicted (ephemeral-storage).\n",
		"quiet":        "Removed at 2026-12-26T15:54:32Z; last recorded outcome: neither an OOM kill nor an eviction.\n",
		"still-here":   "",
	} {
		if got := removedPodHistoryLine(context.Background(), reader, "shop", pod); got != want {
			t.Errorf("history of %s ends with %q, want %q", pod, got, want)
		}
	}
}

// The MCP tool's sinceMinutes is the command's --since.
func TestMCPTriageSinceMinutesIsTheCommandsSince(t *testing.T) {
	session := &mcpSession{}
	flags, _, err := session.triageFlags(mcpserver.TriageInput{Namespace: "shop", SinceMinutes: 45})
	if err != nil || flags.since != 45*time.Minute {
		t.Fatalf("sinceMinutes 45 gave --since %s (%v)", flags.since, err)
	}
	if flags, _, _ := session.triageFlags(mcpserver.TriageInput{Namespace: "shop"}); flags.since != 0 {
		t.Fatalf("without sinceMinutes --since is %s", flags.since)
	}
}
