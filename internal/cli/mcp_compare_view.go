package cli

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/memoryhistory"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/replicabaseline"
)

const kindReplicaComparison = "ReplicaComparison"

// maxComparisonBytes keeps a comparison within the budget triage keeps to,
// because a tool result goes into the agent's context (rule R9).
const maxComparisonBytes = 32 << 10

// replicaComparison is the report `replicas -o json` writes, as an agent
// reads it: replicas are named by Pod name, never by UID, and the result is
// bounded. For a Pod it carries that Pod's comparison only; for a workload,
// each replica's metrics that stand out.
type replicaComparison struct {
	SchemaVersion int               `json:"schemaVersion"`
	PolicyVersion int               `json:"policyVersion"`
	Workload      replicaWorkload   `json:"workload"`
	ObservedAt    time.Time         `json:"observedAt"`
	Replicas      []comparedReplica `json:"replicas"`
	Caveats       []string          `json:"caveats"`
}

type replicaWorkload struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type comparedReplica struct {
	Pod            string                         `json:"pod"`
	CapturedAt     time.Time                      `json:"capturedAt,omitzero"`
	StableSince    time.Time                      `json:"stableSince,omitzero"`
	DeltaStartedAt time.Time                      `json:"deltaStartedAt,omitzero"`
	History        *replicabaseline.HistoryWindow `json:"history,omitempty"`
	// RevisionGroup and ShapeGroup number the revisions and container shapes
	// in this result: replicas with the same number share them. The
	// collector's revision is the UID of the workload's revision object, and
	// its shape an opaque hash, so neither is shown.
	RevisionGroup int `json:"revisionGroup,omitempty"`
	ShapeGroup    int `json:"shapeGroup,omitempty"`
	// Exclusion is why this replica was not compared at all.
	Exclusion string `json:"exclusion,omitempty"`
	// Excluded are the other replicas left out of this one's baseline.
	Excluded []replicaReason `json:"excludedReferences"`
	// ComparedMetrics counts the metrics with a baseline, for a workload,
	// whose Comparisons list only the metrics that stand out.
	ComparedMetrics *int             `json:"comparedMetrics,omitempty"`
	Comparisons     []comparedMetric `json:"comparisons"`
}

type replicaReason struct {
	Pod    string `json:"pod"`
	Reason string `json:"reason"`
}

type comparedMetric struct {
	Metric        replicabaseline.Metric        `json:"metric"`
	Unit          string                        `json:"unit"`
	State         string                        `json:"state"`
	Candidate     *float64                      `json:"candidate,omitempty"`
	ReferencePods []string                      `json:"referencePods,omitempty"`
	Omitted       []replicaReason               `json:"omittedReferences,omitempty"`
	Distribution  *replicabaseline.Distribution `json:"distribution,omitempty"`
	Difference    *float64                      `json:"difference,omitempty"`
	ModifiedScore *float64                      `json:"modifiedScore,omitempty"`
	Method        string                        `json:"method,omitempty"`
	Outlier       string                        `json:"outlier"`
	Confidence    string                        `json:"confidence"`
}

// replicaLabels maps the report's identifiers to what the view shows: Pod
// names for UIDs, and group numbers for revisions and shapes.
type replicaLabels struct {
	names             map[string]string
	revisions, shapes map[string]int
}

func labelsOf(report replicabaseline.Report) replicaLabels {
	labels := replicaLabels{names: map[string]string{}, revisions: map[string]int{}, shapes: map[string]int{}}
	for _, peer := range report.Peers {
		labels.names[peer.Peer.UID] = peer.Peer.Name
		numberOnce(labels.revisions, peer.Revision)
		numberOnce(labels.shapes, peer.Shape)
	}
	return labels
}

// numberOnce gives value the next number the first time it is seen. An empty
// value, one the collector did not report, gets none.
func numberOnce(numbers map[string]int, value string) {
	if _, seen := numbers[value]; !seen && value != "" {
		numbers[value] = len(numbers) + 1
	}
}

// comparisonDocument builds the agent's view of a validated report.
func comparisonDocument(report replicabaseline.Report, request memoryhistory.Request, scope output.Scope) output.Document {
	labels := labelsOf(report)
	view := replicaComparison{SchemaVersion: 1, PolicyVersion: report.PolicyVersion, Workload: replicaWorkload{Kind: report.Workload.Kind, Name: report.Workload.Name},
		ObservedAt: report.ObservedAt, Replicas: []comparedReplica{}, Caveats: report.Caveats}
	var truncation []output.Truncation
	available := len(report.Peers)
	for _, peer := range report.Peers {
		if request.Scope == memoryhistory.Pod && peer.Peer.Name != request.Name {
			continue
		}
		view.Replicas = append(view.Replicas, comparedReplicaOf(peer, labels, request.Scope == memoryhistory.Workload))
	}
	if request.Scope == memoryhistory.Pod && available > len(view.Replicas) {
		truncation = append(truncation, output.Truncation{Field: "data.replicas", Reason: output.TruncatedByLimit, Returned: len(view.Replicas),
			Available: &available, Limit: 1, NextCommands: []string{}})
	}
	// Replicas that stand out most come first, so a cut for size drops the
	// quiet ones.
	slices.SortStableFunc(view.Replicas, func(a, b comparedReplica) int { return cmp.Compare(outliers(b), outliers(a)) })
	for len(view.Replicas) > 1 && encodedSize(view) > maxComparisonBytes {
		view.Replicas = view.Replicas[:len(view.Replicas)-1]
		truncation = []output.Truncation{{Field: "data.replicas", Reason: output.TruncatedBySize, Returned: len(view.Replicas),
			Available: &available, Limit: len(view.Replicas), NextCommands: []string{}}}
	}
	doc := output.New(kindReplicaComparison, time.Now().UTC(), output.SourceDeep, scope, view)
	doc.Truncation = truncation
	doc.Coverage = comparisonCoverage(report, view.Replicas)
	return doc
}

// comparedReplicaOf names the replica's references by Pod name. For a
// workload only the metrics that stand out are kept, without their
// references, which a Pod comparison lists.
func comparedReplicaOf(peer replicabaseline.PeerReport, labels replicaLabels, outliersOnly bool) comparedReplica {
	replica := comparedReplica{Pod: peer.Peer.Name, CapturedAt: peer.CapturedAt, StableSince: peer.StableSince, DeltaStartedAt: peer.DeltaStartedAt,
		History: peer.History, RevisionGroup: labels.revisions[peer.Revision], ShapeGroup: labels.shapes[peer.Shape], Exclusion: peer.Exclusion, Excluded: []replicaReason{}, Comparisons: []comparedMetric{}}
	for _, excluded := range peer.Excluded {
		replica.Excluded = append(replica.Excluded, replicaReason{Pod: excluded.Peer.Name, Reason: excluded.Reason})
	}
	compared := 0
	for _, c := range peer.Comparisons {
		if c.State == "compared" {
			compared++
		}
		if outliersOnly && c.Outlier == "none" {
			continue
		}
		metric := comparedMetric{Metric: c.Metric, Unit: c.Unit, State: c.State, Candidate: c.Candidate, Distribution: c.Distribution,
			Difference: c.Difference, ModifiedScore: c.ModifiedScore, Method: c.Method, Outlier: c.Outlier, Confidence: c.Confidence}
		if !outliersOnly {
			for _, uid := range c.References {
				metric.ReferencePods = append(metric.ReferencePods, labels.names[uid])
			}
			for _, omitted := range c.Omitted {
				metric.Omitted = append(metric.Omitted, replicaReason{Pod: labels.names[omitted.PeerUID], Reason: omitted.Reason})
			}
		}
		replica.Comparisons = append(replica.Comparisons, metric)
	}
	if outliersOnly {
		replica.ComparedMetrics = &compared
	}
	return replica
}

func outliers(replica comparedReplica) int {
	count := 0
	for _, metric := range replica.Comparisons {
		if metric.Outlier != "none" {
			count++
		}
	}
	return count
}

// encodedSize is the view's size as JSON. A view that cannot be encoded
// counts as too large, so the guard cuts it rather than letting it through.
func encodedSize(view replicaComparison) int {
	encoded, err := json.Marshal(view)
	if err != nil {
		return math.MaxInt
	}
	return len(encoded)
}

// comparisonCoverage judges the replicas the result returns. It is partial
// when one of them was not compared at all, or had no metric with a baseline,
// so that no difference is never read as no difference found.
func comparisonCoverage(report replicabaseline.Report, returned []comparedReplica) output.Coverage {
	coverage := output.Coverage{Completeness: output.CompletenessComplete, Freshness: output.FreshnessFresh, Reasons: []string{}}
	shown := map[string]bool{}
	for _, replica := range returned {
		shown[replica.Pod] = true
	}
	for _, peer := range report.Peers {
		switch {
		case !shown[peer.Peer.Name]:
		case peer.Exclusion != "":
			coverage.Reasons = appendOnce(coverage.Reasons, "replicas-excluded")
		case !slices.ContainsFunc(peer.Comparisons, func(c replicabaseline.Comparison) bool { return c.State == "compared" }):
			coverage.Reasons = appendOnce(coverage.Reasons, "too-few-comparable-replicas")
		}
	}
	if len(coverage.Reasons) > 0 {
		coverage.Completeness = output.CompletenessPartial
	}
	if time.Since(report.ObservedAt) > triageStaleAfter {
		coverage.Freshness = output.FreshnessStale
		coverage.Reasons = append(coverage.Reasons, "comparison-stale")
	}
	return coverage
}

func appendOnce(values []string, value string) []string {
	if slices.Contains(values, value) {
		return values
	}
	return append(values, value)
}
