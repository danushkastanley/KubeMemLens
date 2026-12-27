package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/output"
)

const costPriceFile = "apiVersion: memlens.kubememlens.io/v1\nkind: Prices\ncurrency: EUR\nmemory:\n  perGiBMonth: \"3.20\"\ncpu:\n  perCoreMonth: \"24.00\"\n"

func costFixturePod(now time.Time) api.PodSnapshot {
	container := func(name string, request, peak uint64) api.ContainerSnapshot {
		return api.ContainerSnapshot{Namespace: "team-a", PodName: "app", PodUID: "uid", ContainerName: name, ContainerID: "id-" + name, CapturedAt: now,
			Freshness: api.EvidenceFreshnessFresh, Completeness: api.EvidenceComplete,
			Memory: model.MemoryBreakdown{TotalBytes: peak / 2, AnonBytes: peak / 4, PeakBytes: peak, PeakKnown: true},
			Context: api.ContainerContext{PodPhase: "Running", MemoryRequestBytes: request, MemoryRequestKnown: request > 0,
				CPU: api.CPUResources{RequestMillis: 250, RequestKnown: true}}}
	}
	app, sidecar := container("app", 2<<30, 768<<20), container("sidecar", 0, 64<<20)
	return api.PodSnapshot{Namespace: "team-a", PodName: "app", PodUID: "uid", CapturedAt: now, Freshness: api.EvidenceFreshnessFresh, Completeness: api.EvidenceComplete,
		Context: api.PodContext{Phase: "Running"}, Containers: []api.ContainerSnapshot{app, sidecar}, Memory: app.Memory}
}

// costPodStatus is what the test API server answers for the Pod's own
// status: "" refuses the read, anything else is the JSON served.
type costPodStatus struct {
	body  atomic.Value
	reads atomic.Int32
}

func (s *costPodStatus) set(body string) { s.body.Store(body) }

func podStatusJSON(uid string, started time.Time, containers ...string) string {
	statuses := []string{}
	for _, name := range containers {
		statuses = append(statuses, `{"name":"`+name+`","state":{"running":{"startedAt":"`+started.UTC().Format(time.RFC3339)+`"}}}`)
	}
	return `{"kind":"Pod","metadata":{"uid":"` + uid + `","labels":{"private":"label"}},"status":{"containerStatuses":[` + strings.Join(statuses, ",") + `]}}`
}

func costFixtureServer(t *testing.T) *httptest.Server {
	server, _ := costFixtureServerWithStatus(t)
	return server
}

func costFixtureServerWithStatus(t *testing.T) (*httptest.Server, *costPodStatus) {
	t.Helper()
	status := &costPodStatus{}
	status.set("")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("recommend made a %s request", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		now := time.Now().UTC()
		switch r.URL.Path {
		case "/apis/memory.kubememlens.io/v1alpha1":
			_, _ = w.Write([]byte(`{}`))
		case "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-a/pods/app":
			_ = json.NewEncoder(w).Encode(api.PodMemory{Snapshot: costFixturePod(now)})
		case "/api/v1/namespaces/team-a/pods/app":
			status.reads.Add(1)
			body, _ := status.body.Load().(string)
			if body == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(body))
		case "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-a/workloads":
			pods := []api.PodSnapshot{costFixturePod(now), costFixturePod(now)}
			_ = json.NewEncoder(w).Encode(api.WorkloadMemoryList{Items: []api.WorkloadMemory{{Snapshot: api.WorkloadSnapshot{Namespace: "team-a", Kind: "Deployment", Name: "app",
				CapturedAt: now, Freshness: api.EvidenceFreshnessFresh, Completeness: api.EvidenceComplete, PodCount: 2, Pods: pods, Memory: pods[0].Memory}}}})
		default:
			t.Errorf("unexpected read: %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(server.Close)
	return server, status
}

// The period the peak covers comes from the Pod's own status, read with the
// caller's access. It is reported only when it is known for the same Pod
// instance and for every container that has a peak.
func TestCostReportsThePeakWindowOnlyWhenItIsKnown(t *testing.T) {
	server, status := costFixtureServerWithStatus(t)
	config := kubeconfigForTLS(t, server)
	prices := writeTemp(t, costPriceFile)
	now := time.Now().UTC()
	old, young := now.Add(-72*time.Hour).Truncate(time.Second), now.Add(-2*time.Hour).Truncate(time.Second)
	run := func(format string) (recommendationDocument, string) {
		t.Helper()
		out, err := runRestrictedCLI(t, config, "deep", "recommend", "pod", "app", "-n", "team-a", "-o", format, "--prices", prices)
		if err != nil {
			t.Fatalf("recommend failed: %v", err)
		}
		var doc recommendationDocument
		if format == "json" {
			if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Cost == nil {
				t.Fatalf("no cost block: %v in %s", err, out)
			}
		}
		return doc, out
	}
	codes := func(doc recommendationDocument) string {
		list := []string{}
		for _, caveat := range doc.Cost.Caveats {
			list = append(list, caveat.Code)
		}
		return strings.Join(list, ",")
	}
	for name, tc := range map[string]struct {
		status string
		since  *time.Time
		want   string
	}{
		"an old container":                   {podStatusJSON("uid", old, "app", "sidecar"), &old, "request-not-set"},
		"a container started two hours ago":  {podStatusJSON("uid", young, "app"), &young, "peak-window-short,request-not-set"},
		"a read that is refused":             {"", nil, "peak-window-unknown,request-not-set"},
		"a replacement Pod of the same name": {podStatusJSON("other-uid", old, "app"), nil, "peak-window-unknown,request-not-set"},
		"a Pod with no UID":                  {podStatusJSON("", old, "app"), nil, "peak-window-unknown,request-not-set"},
		"a status without the container":     {podStatusJSON("uid", old, "sidecar"), nil, "peak-window-unknown,request-not-set"},
		"an answer that is not JSON":         {"<html>", nil, "peak-window-unknown,request-not-set"},
	} {
		status.set(tc.status)
		doc, _ := run("json")
		since := doc.Cost.Memory.PeakSince
		if (since == nil) != (tc.since == nil) || (since != nil && !since.Equal(*tc.since)) || codes(doc) != tc.want {
			t.Errorf("%s: peakSince %v, caveats %q; want %v, %q", name, since, codes(doc), tc.since, tc.want)
		}
		if doc.Cost.Memory.Peak == nil || doc.Cost.Memory.Peak.PerMonth != "2.40" {
			t.Errorf("%s: the amounts changed with the start time: %+v", name, doc.Cost.Memory.Peak)
		}
	}
	status.set(podStatusJSON("uid", old, "app"))
	if _, text := run("text"); !strings.Contains(text, "Peak used since "+old.Format(time.RFC3339)+": 768.00 MiB, 2.40 EUR") || strings.Contains(text, "private") {
		t.Errorf("text:\n%s", text)
	}
}

// A workload reads each Pod's status, up to a bound; past it the period is
// reported as not known instead of reading every replica.
func TestWorkloadCostBoundsItsPodStatusReads(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	prices, _ := loadPrices(writeTemp(t, costPriceFile))
	reader := &countingStarts{started: now.Add(-48 * time.Hour)}
	pods := func(n int) []api.PodSnapshot {
		list := []api.PodSnapshot{}
		for i := 0; i < n; i++ {
			list = append(list, costFixturePod(now))
		}
		return list
	}
	if block := podCost(context.Background(), reader, prices, pods(maxStartReads), now); block.Memory.PeakSince == nil || reader.reads != maxStartReads {
		t.Fatalf("%d Pods: since %v after %d reads", maxStartReads, block.Memory.PeakSince, reader.reads)
	}
	reader.reads = 0
	if block := podCost(context.Background(), reader, prices, pods(maxStartReads+1), now); block.Memory.PeakSince != nil || reader.reads != 0 {
		t.Fatalf("%d Pods: since %v after %d reads", maxStartReads+1, block.Memory.PeakSince, reader.reads)
	}
	// One replica that cannot be read leaves the whole period unknown, and
	// nothing more is read after it.
	reader.reads, reader.failAt = 0, 2
	if block := podCost(context.Background(), reader, prices, pods(5), now); block.Memory.PeakSince != nil || reader.reads != 2 || block.Memory.Requested.PerMonth != "32.00" {
		t.Fatalf("a refused replica: since %v after %d reads, requested %s", block.Memory.PeakSince, reader.reads, block.Memory.Requested.PerMonth)
	}
	// A second container with a peak and no start time leaves the period
	// unknown, although the first container's start is known.
	reader.reads, reader.failAt = 0, 0
	two := costFixturePod(now)
	worker := two.Containers[0]
	worker.ContainerName, worker.ContainerID = "worker", "id-worker"
	two.Containers = append(two.Containers, worker)
	if block := podCost(context.Background(), reader, prices, []api.PodSnapshot{two}, now); block.Memory.PeakSince != nil || block.Memory.ContainersWithPeak != 2 {
		t.Fatalf("a container with no start time: since %v, %d with a peak", block.Memory.PeakSince, block.Memory.ContainersWithPeak)
	}
	// Evidence and status that both lack a UID do not identify the same Pod.
	reader.reads, reader.uid = 0, new(string)
	anonymous := costFixturePod(now)
	anonymous.PodUID = ""
	if block := podCost(context.Background(), reader, prices, []api.PodSnapshot{anonymous}, now); block.Memory.PeakSince != nil {
		t.Fatalf("a Pod with no UID on either side: since %v", block.Memory.PeakSince)
	}
	reader.uid = nil
	// The youngest container bounds the period.
	reader.reads, reader.failAt, reader.youngAt, reader.young = 0, 0, 3, now.Add(-30*time.Hour)
	if block := podCost(context.Background(), reader, prices, pods(5), now); block.Memory.PeakSince == nil || !block.Memory.PeakSince.Equal(reader.young) {
		t.Fatalf("youngest replica: since %v, want %v", block.Memory.PeakSince, reader.young)
	}
}

type countingStarts struct {
	reads, failAt, youngAt int
	started, young         time.Time
	uid                    *string
}

func (c *countingStarts) ContainerStartTimes(context.Context, string, string) (client.PodContainerStarts, error) {
	c.reads++
	if c.reads == c.failAt {
		return client.PodContainerStarts{}, errors.New("forbidden")
	}
	started := c.started
	if c.reads == c.youngAt {
		started = c.young
	}
	uid := "uid"
	if c.uid != nil {
		uid = *c.uid
	}
	return client.PodContainerStarts{UID: uid, StartedAt: map[string]time.Time{"app": started}}, nil
}

// With --prices, `recommend pod` adds the cost block priced from that file,
// in every output format, and changes nothing else it says.
func TestRecommendPodPricesTheRequestAndPeakFromThePriceFile(t *testing.T) {
	server, status := costFixtureServerWithStatus(t)
	statusReads := func() int32 { return status.reads.Load() }
	config := kubeconfigForTLS(t, server)
	prices := filepath.Join(t.TempDir(), "prices.yaml")
	if err := os.WriteFile(prices, []byte(costPriceFile), 0o600); err != nil {
		t.Fatal(err)
	}
	plain, err := runRestrictedCLI(t, config, "deep", "recommend", "pod", "app", "-n", "team-a", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, `"cost"`) {
		t.Fatalf("a cost block appeared without --prices: %s", plain)
	}
	if reads := statusReads(); reads != 0 {
		t.Fatalf("the Pod's status was read %d times without --prices", reads)
	}
	out, err := runRestrictedCLI(t, config, "deep", "recommend", "pod", "app", "-n", "team-a", "-o", "json", "--prices", prices)
	if err != nil {
		t.Fatal(err)
	}
	var without, with recommendationDocument
	if err := json.Unmarshal([]byte(plain), &without); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out), &with); err != nil {
		t.Fatal(err)
	}
	c := with.Cost
	if c == nil || c.Currency != "EUR" || c.HoursPerMonth != 730 || c.Pods != 0 {
		t.Fatalf("cost = %+v in %s", c, out)
	}
	m := c.Memory
	if m.Requested.Bytes != 2<<30 || m.Requested.PerMonth != "6.40" || m.Peak.PerMonth != "2.40" || m.RequestedAbovePeak.Bytes != 1280<<20 ||
		m.RequestedAbovePeak.PerMonth != "4.00" || m.ContainersWithoutRequest != 1 || m.PeakSince != nil {
		t.Fatalf("memory = %+v, peak %+v, above %+v", m, m.Peak, m.RequestedAbovePeak)
	}
	if c.CPU == nil || c.CPU.RequestedMillis != 500 || c.CPU.RequestedPerMonth != "12.00" {
		t.Fatalf("cpu = %+v", c.CPU)
	}
	codes := []string{}
	for _, caveat := range c.Caveats {
		codes = append(codes, caveat.Code)
	}
	if strings.Join(codes, ",") != "peak-window-unknown,request-not-set" {
		t.Fatalf("caveats = %v", codes)
	}
	if with.SchemaVersion != without.SchemaVersion || len(with.Recommendations) != len(without.Recommendations) ||
		with.Finding.Diagnosis != without.Finding.Diagnosis || with.AutomaticMutation {
		t.Fatalf("--prices changed the recommendation: %s", out)
	}
	for i := range with.Recommendations {
		if with.Recommendations[i].ID != without.Recommendations[i].ID || with.Recommendations[i].Priority != without.Recommendations[i].Priority {
			t.Fatalf("--prices changed recommendation %d: %+v", i, with.Recommendations[i])
		}
	}
	text, err := runRestrictedCLI(t, config, "deep", "recommend", "pod", "app", "-n", "team-a", "--prices", prices)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Cost per month (730 hours), for this Pod, from your price file:",
		"Memory price: 3.20 EUR per GiB",
		"Requested: 2.00 GiB, 6.40 EUR",
		"Peak used since the containers started: 768.00 MiB, 2.40 EUR",
		"Requested and not used since the containers started: 1.25 GiB, 4.00 EUR",
		"CPU requested: 500m at 24.00 EUR per core, 12.00 EUR",
		"1 container has no memory request",
		"They do not say what the request should be.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text has no %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "sav") {
		t.Errorf("the text speaks of a saving:\n%s", text)
	}
	yamlOut, err := runRestrictedCLI(t, config, "deep", "recommend", "pod", "app", "-n", "team-a", "-o", "yaml", "--prices", prices)
	if err != nil || !strings.Contains(yamlOut, "requestedAbovePeak:") || !strings.Contains(yamlOut, `perMonth: "4.00"`) {
		t.Fatalf("yaml = %s, %v", yamlOut, err)
	}
}

// `recommend workload` prices the Pods the workload has now.
func TestRecommendWorkloadPricesItsPods(t *testing.T) {
	config := kubeconfigForTLS(t, costFixtureServer(t))
	out, err := runRestrictedCLI(t, config, "deep", "recommend", "workload", "deployment/app", "-n", "team-a", "-o", "json", "--prices", writeTemp(t, costPriceFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc recommendationDocument
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Cost == nil || doc.Cost.Pods != 2 || doc.Cost.Memory.Requested.PerMonth != "12.80" {
		t.Fatalf("workload cost = %+v, %v in %s", doc.Cost, err, out)
	}
}

// A price file that cannot be used is the caller's mistake: exit 2, before
// anything is read from the cluster.
func TestRecommendRefusesAPriceFileItCannotUse(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the cluster was read with a bad price file: %s", r.URL.Path)
	}))
	defer server.Close()
	config := kubeconfigForTLS(t, server)
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte(strings.Replace(costPriceFile, `"3.20"`, `3.20`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"an unquoted price, pod":      {"recommend", "pod", "app", "-n", "team-a", "--prices", bad},
		"an unquoted price, workload": {"recommend", "workload", "deployment/app", "-n", "team-a", "--prices", bad},
		"a missing file":              {"recommend", "pod", "app", "-n", "team-a", "--prices", filepath.Join(dir, "none.yaml")},
		"a directory":                 {"recommend", "pod", "app", "-n", "team-a", "--prices", dir},
	} {
		_, err := runRestrictedCLI(t, config, "deep", args...)
		var exit *output.ExitError
		if !errors.As(err, &exit) || exit.Code != output.ExitUsage || output.Classify(err).Code != output.CodeInvalidArgument || !strings.Contains(err.Error(), "price file") {
			t.Errorf("%s: got %v, want an invalid argument with exit status 2", name, err)
		}
	}
	if _, err := runRestrictedCLI(t, config, "deep", "recommend", "pod", "app", "--volumes", "--prices", bad); err == nil {
		t.Error("--volumes and --prices were accepted together")
	}
}

// A workload's block sums the Pods observed now and says how many.
func TestWorkloadCostNamesThePodsItSums(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	prices, err := loadPrices(writeTemp(t, costPriceFile))
	if err != nil || prices == nil {
		t.Fatal(err)
	}
	block := podCost(context.Background(), nil, prices, []api.PodSnapshot{costFixturePod(now), costFixturePod(now), costFixturePod(now)}, now)
	if block.Pods != 3 || block.Memory.Requested.PerMonth != "19.20" || block.Memory.RequestedAbovePeak.PerMonth != "12.00" || block.CPU.RequestedMillis != 1500 {
		t.Fatalf("block = %+v, memory %+v", block, block.Memory)
	}
	text := strings.Join(costLines(block), "\n")
	if !strings.Contains(text, "for the 3 Pods observed now") || !strings.Contains(text, "summed over the 3 Pods observed now") {
		t.Fatalf("text = %s", text)
	}
	if podCost(context.Background(), nil, nil, []api.PodSnapshot{costFixturePod(now)}, now) != nil || costLines(nil) != nil {
		t.Fatal("a cost block was built with no price file")
	}
	if none, err := loadPrices(""); none != nil || err != nil {
		t.Fatalf("no --prices gave %+v, %v", none, err)
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prices.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
