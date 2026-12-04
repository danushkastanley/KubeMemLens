package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/changemarkers"
	"github.com/danushkastanley/kube-memlens/internal/mcpserver"
	"github.com/danushkastanley/kube-memlens/internal/memoryhistory"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/replicabaseline"
)

// comparedValues are the metrics a peer reports; the slope is worked out
// from history, which these peers do not carry.
var comparedValues = []struct {
	metric replicabaseline.Metric
	value  func(*rand.Rand) float64
}{
	{replicabaseline.Charge, func(r *rand.Rand) float64 { return float64(r.Intn(4096) << 20) }},
	{replicabaseline.AnonFraction, func(r *rand.Rand) float64 { return r.Float64() }},
	{replicabaseline.FileFraction, func(r *rand.Rand) float64 { return r.Float64() }},
	{replicabaseline.ShmemFraction, func(r *rand.Rand) float64 { return r.Float64() }},
	{replicabaseline.KernelFraction, func(r *rand.Rand) float64 { return r.Float64() }},
	{replicabaseline.Swap, func(r *rand.Rand) float64 { return float64(r.Intn(1024) << 20) }},
	{replicabaseline.LimitUsage, func(r *rand.Rand) float64 { return r.Float64() * .85 }},
	{replicabaseline.PSISome, func(r *rand.Rand) float64 { return r.Float64() * .95 }},
	{replicabaseline.PSIFull, func(r *rand.Rand) float64 { return r.Float64() * 100 }},
	{replicabaseline.OOMRate, func(r *rand.Rand) float64 { return r.Float64() }},
	{replicabaseline.OOMKillRate, func(r *rand.Rand) float64 { return r.Float64() }},
	{replicabaseline.HighRate, func(r *rand.Rand) float64 { return r.Float64() * 10 }},
	{replicabaseline.MaxRate, func(r *rand.Rand) float64 { return r.Float64() * 10 }},
}

// adverseMetrics are those whose events keep a replica out of the others'
// baselines; most replicas report none. Pressure and limit use are kept
// below the levels that do the same.
var adverseMetrics = map[replicabaseline.Metric]bool{replicabaseline.OOMRate: true, replicabaseline.OOMKillRate: true,
	replicabaseline.HighRate: true, replicabaseline.MaxRate: true, replicabaseline.PSIFull: true}

// generatedReplicaReport analyses up to MaxPeers replicas. Most share one
// value per metric, so the rest stand out against a flat reference; a few
// report OOM or limit events, and a few are on another revision, so they are
// left out of the others' baselines.
func generatedReplicaReport(t *testing.T, seed int64) replicabaseline.Report {
	t.Helper()
	r := rand.New(rand.NewSource(seed))
	now := time.Now().UTC()
	root := changemarkers.Object{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "payments", Name: "api", UID: "6b1c7a1e-0000-4000-8000-000000000000"}
	shape := strings.Repeat("ab", 32)
	common := map[replicabaseline.Metric]float64{}
	for _, value := range comparedValues {
		common[value.metric] = value.value(r)
		if adverseMetrics[value.metric] {
			common[value.metric] = 0
		}
	}
	peers := []replicabaseline.Peer{}
	for index := range 1 + r.Intn(replicabaseline.MaxPeers) {
		pod := changemarkers.Object{APIVersion: "v1", Kind: "Pod", Namespace: "payments", Name: fmt.Sprintf("api-%02d", index), UID: fmt.Sprintf("6b1c7a1e-%04d-4000-8000-%012d", index, seed&0xffff)}
		// The collector's revision is the UID of a ControllerRevision.
		revision := "0c4a7f1e-1111-4000-8000-000000000001"
		if r.Intn(8) == 0 {
			revision = "0c4a7f1e-2222-4000-8000-000000000002"
		}
		values := map[replicabaseline.Metric]replicabaseline.Value{}
		for _, value := range comparedValues {
			number := common[value.metric]
			odds := 6
			if adverseMetrics[value.metric] {
				odds = 40
			}
			if r.Intn(odds) == 0 {
				number = value.value(r)
			}
			values[value.metric] = replicabaseline.Value{State: replicabaseline.Available, Number: number}
		}
		peers = append(peers, replicabaseline.Peer{Object: pod, WorkloadUID: root.UID, Revision: revision, Shape: shape, Lifecycle: replicabaseline.Ready,
			Changes: replicabaseline.CurrentStable, SampleState: replicabaseline.Available, HistoryState: replicabaseline.Unreported,
			CapturedAt: now, StableSince: now.Add(-time.Hour), DeltaStartedAt: now.Add(-15 * time.Second), Values: values})
	}
	report, err := replicabaseline.Analyse(replicabaseline.Input{Workload: root, ObservedAt: now, Peers: peers})
	if err != nil {
		t.Fatalf("seed %d: the generator built input the analysis refuses: %v", seed, err)
	}
	return report
}

// For any report the collector can send, the tool's view names replicas by
// Pod name and never by UID, keeps within its byte budget or records the cut,
// returns the asked-for Pod with every reference it was compared against,
// and keeps, for a workload, every metric where a kept replica stands out.
func FuzzReplicaComparisonStaysBoundedAndNamesPods(f *testing.F) {
	for seed := range int64(40) {
		f.Add(seed, uint8(seed))
	}
	f.Fuzz(func(t *testing.T, seed int64, pick uint8) {
		report := generatedReplicaReport(t, seed)
		requested := report.Peers[int(pick)%len(report.Peers)]
		for _, scope := range []memoryhistory.Scope{memoryhistory.Pod, memoryhistory.Workload} {
			request := memoryhistory.Request{Scope: scope, Namespace: "payments", Name: requested.Peer.Name}
			doc := comparisonDocument(report, request, output.Scope{Namespace: "payments"})
			view := doc.Data.(replicaComparison)
			encoded, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			for _, peer := range append(report.Peers, replicabaseline.PeerReport{Peer: report.Workload}) {
				if strings.Contains(string(encoded), peer.Peer.UID) {
					t.Fatalf("seed %d, %s: the result carries the UID of %s", seed, scope, peer.Peer.Name)
				}
				if peer.Revision != "" && strings.Contains(string(encoded), peer.Revision) || peer.Shape != "" && strings.Contains(string(encoded), peer.Shape) {
					t.Fatalf("seed %d, %s: the result carries the revision or shape of %s", seed, scope, peer.Peer.Name)
				}
			}
			if size := encodedSize(view); size > maxComparisonBytes && len(view.Replicas) > 1 {
				t.Fatalf("seed %d, %s: %d bytes with %d replicas, over the %d-byte budget", seed, scope, size, len(view.Replicas), maxComparisonBytes)
			}
			if len(view.Replicas) < len(report.Peers) && (len(doc.Truncation) != 1 || doc.Truncation[0].Field != "data.replicas") {
				t.Fatalf("seed %d, %s: %d of %d replicas kept without a truncation entry: %+v", seed, scope, len(view.Replicas), len(report.Peers), doc.Truncation)
			}
			if scope == memoryhistory.Pod {
				checkPodComparison(t, seed, view, requested)
				continue
			}
			checkWorkloadOutliers(t, seed, view, report)
		}
	})
}

func checkPodComparison(t *testing.T, seed int64, view replicaComparison, requested replicabaseline.PeerReport) {
	t.Helper()
	if len(view.Replicas) != 1 || view.Replicas[0].Pod != requested.Peer.Name || len(view.Replicas[0].Comparisons) != len(requested.Comparisons) {
		t.Fatalf("seed %d: pod view %+v; want only %s with its %d comparisons", seed, view.Replicas, requested.Peer.Name, len(requested.Comparisons))
	}
	for index, metric := range view.Replicas[0].Comparisons {
		if len(metric.ReferencePods) != len(requested.Comparisons[index].References) || metric.Outlier != requested.Comparisons[index].Outlier {
			t.Fatalf("seed %d: %s names %d references and %q; the report has %d and %q", seed, metric.Metric,
				len(metric.ReferencePods), metric.Outlier, len(requested.Comparisons[index].References), requested.Comparisons[index].Outlier)
		}
	}
}

func checkWorkloadOutliers(t *testing.T, seed int64, view replicaComparison, report replicabaseline.Report) {
	t.Helper()
	for _, replica := range view.Replicas {
		for _, peer := range report.Peers {
			if peer.Peer.Name != replica.Pod {
				continue
			}
			want := 0
			for _, c := range peer.Comparisons {
				if c.Outlier != "none" {
					want++
				}
			}
			if outliers(replica) != want || len(replica.Comparisons) != want {
				t.Fatalf("seed %d: %s keeps %d comparisons with %d outliers; the report has %d outliers", seed, replica.Pod, len(replica.Comparisons), outliers(replica), want)
			}
		}
	}
}

// Replica comparisons are off by default. The collector then answers 404, as
// for a Pod it cannot find, and the agent is told both and what to use instead.
func TestMCPCompareSaysWhenComparisonsAreNotEnabled(t *testing.T) {
	session, _ := testMCPSession(t)
	document, failed := session.compare(context.Background(), mcpserver.CompareInput{Kind: "pod", Name: "api-7f9c4"})
	errorDoc, _ := document.(output.Document)
	data, _ := errorDoc.Data.(output.ErrorData)
	if !failed || data.Code != output.CodeNotFound || !strings.Contains(data.Remedy, "replicaBaselines") || !strings.Contains(data.Remedy, "memlens_explain") {
		t.Fatalf("failed %t, %+v; want not-found naming replicaBaselines and memlens_explain", failed, errorDoc)
	}
}

// The analysis cannot flag every replica on every metric, but a report can
// still be larger than a tool result may be. Such a workload keeps the
// replicas that stand out most, within the budget, and records the cut.
func TestMCPCompareCutsAWorkloadToItsBudget(t *testing.T) {
	report := generatedReplicaReport(t, 1)
	report.Peers = nil
	for index := range replicabaseline.MaxPeers {
		pod := changemarkers.Object{APIVersion: "v1", Kind: "Pod", Namespace: "payments", Name: fmt.Sprintf("api-%02d", index), UID: fmt.Sprintf("uid-%02d", index)}
		peer := replicabaseline.PeerReport{Peer: pod, Revision: "rs-1"}
		for metric := range len(comparedValues) {
			score, difference := float64(index), float64(index)
			outlier := "higher"
			if metric > index {
				outlier = "none"
			}
			peer.Comparisons = append(peer.Comparisons, replicabaseline.Comparison{Metric: comparedValues[metric].metric, Unit: "fraction", State: "compared",
				Candidate: &difference, Distribution: &replicabaseline.Distribution{}, Difference: &difference, ModifiedScore: &score,
				Method: "median-mad", Outlier: outlier, Confidence: "current-peers"})
		}
		for other := range replicabaseline.MaxPeers - 1 {
			peer.Excluded = append(peer.Excluded, replicabaseline.Exclusion{Peer: changemarkers.Object{Name: fmt.Sprintf("api-%02d-excluded-reference-%02d", index, other)}, Reason: "revision-mismatch"})
		}
		report.Peers = append(report.Peers, peer)
	}
	doc := comparisonDocument(report, memoryhistory.Request{Scope: memoryhistory.Workload, Namespace: "payments", Name: "api"}, output.Scope{Namespace: "payments"})
	view := doc.Data.(replicaComparison)
	if size := encodedSize(view); size > maxComparisonBytes || len(view.Replicas) == replicabaseline.MaxPeers {
		t.Fatalf("%d replicas in %d bytes; want a cut to within %d bytes", len(view.Replicas), size, maxComparisonBytes)
	}
	// Replica api-NN stands out on its first NN+1 metrics, so a cut must drop
	// the lowest numbers first.
	kept := map[string]bool{}
	for _, replica := range view.Replicas {
		kept[replica.Pod] = true
	}
	for index := range replicabaseline.MaxPeers - len(view.Replicas) {
		if name := fmt.Sprintf("api-%02d", index); kept[name] {
			t.Fatalf("kept %s, which stands out less than a replica that was dropped; kept %v", name, kept)
		}
	}
	if len(doc.Truncation) != 1 || doc.Truncation[0].Reason != output.TruncatedBySize || doc.Truncation[0].Returned != len(view.Replicas) || *doc.Truncation[0].Available != replicabaseline.MaxPeers {
		t.Fatalf("truncation %+v; want one size cut of data.replicas from %d", doc.Truncation, replicabaseline.MaxPeers)
	}
}

// With fewer than four comparable replicas no metric has a baseline, and no
// replica stands out. The result must not then claim complete coverage, or an
// agent would read "no difference" where none could be measured.
func TestMCPCompareDoesNotClaimCoverageWithoutABaseline(t *testing.T) {
	report := generatedReplicaReport(t, 1)
	report.Peers = report.Peers[:min(len(report.Peers), 3)]
	for index := range report.Peers {
		for metric := range report.Peers[index].Comparisons {
			report.Peers[index].Comparisons[metric].State = "insufficient-peers"
		}
	}
	for _, scope := range []memoryhistory.Scope{memoryhistory.Pod, memoryhistory.Workload} {
		request := memoryhistory.Request{Scope: scope, Namespace: "payments", Name: report.Peers[0].Peer.Name}
		coverage := comparisonDocument(report, request, output.Scope{Namespace: "payments"}).Coverage
		if coverage.Completeness != output.CompletenessPartial || !slices.Contains(coverage.Reasons, "too-few-comparable-replicas") {
			t.Fatalf("%s: coverage %+v; want partial with too-few-comparable-replicas", scope, coverage)
		}
	}
}
