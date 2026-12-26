package cli

import (
	"context"
	"sort"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/mcpserver"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
	"github.com/danushkastanley/kube-memlens/internal/output"
)

const kindPodMemoryHistory = "PodMemoryHistory"

// maxHistoryInstances bounds how many instances of one Pod name a result
// carries. A recreated Pod keeps its name and starts a new instance.
const maxHistoryInstances = 3

// historyWindowSlack is how much later than the start of the window the
// first sample may be before the history counts as shorter than the window.
const historyWindowSlack = time.Minute

// podMemoryHistory is the recent history every collector keeps for a Pod: the
// points `history pod` prints, as a document. Field names are those of the
// triage numbers and the explanation, so the glossary defines them.
type podMemoryHistory struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Instances     []podHistoryInstance `json:"instances"`
}

// podHistoryInstance is one Pod of that name, newest first.
type podHistoryInstance struct {
	Node string `json:"node"`
	// Samples is how many points the collector held in the window, before
	// they were thinned to Points.
	Samples int               `json:"samples"`
	Points  []podHistoryPoint `json:"points"`
}

// podHistoryPoint is the memory at one sample. When points were thinned, the
// event counts are summed and the pressure is the highest seen since the
// point before, so that no event or stall is lost between two points.
type podHistoryPoint struct {
	At               time.Time `json:"at"`
	TotalBytes       uint64    `json:"totalBytes"`
	AnonBytes        uint64    `json:"anonBytes"`
	FileCacheBytes   uint64    `json:"fileCacheBytes"`
	ShmemBytes       uint64    `json:"shmemBytes"`
	ResidualBytes    uint64    `json:"residualBytes"`
	SwapBytes        uint64    `json:"swapBytes"`
	PSISomeAvg10     float64   `json:"psiSomeAvg10"`
	PSIFullAvg10     float64   `json:"psiFullAvg10"`
	OOMKills         uint64    `json:"oomKills"`
	MemoryHighEvents uint64    `json:"memoryHighEvents"`
	MemoryMaxEvents  uint64    `json:"memoryMaxEvents"`
	// Replayed marks a sample the node's agent gave back after a collector
	// restart, from its own buffer.
	Replayed bool `json:"replayed,omitempty"`
}

// podHistoryFor reads the collector's own history of one Pod and returns it
// bounded for an agent. window 0 means all the collector holds.
func podHistoryFor(ctx context.Context, opts client.Options, namespace, pod string, window time.Duration, scope output.Scope) (output.Document, error) {
	reader, _, err := client.NewSnapshotReader(ctx, opts)
	if err != nil {
		return output.Document{}, err
	}
	series, err := reader.PodHistory(ctx, namespace, pod)
	if err != nil {
		return output.Document{}, err
	}
	now := time.Now().UTC()
	if window > 0 {
		series = filterHistorySince(series, now.Add(-window))
	}
	if len(series) == 0 && podNotRunning(ctx, reader, namespace, pod) {
		return output.Document{}, &toolRefusal{code: output.CodeEvidenceUnavailable, message: "The collector records no history for this Pod while none of its containers is running: nothing is measured.",
			remedy: "Call memlens_explain for this Pod to see its containers' state, restarts and last termination."}
	}
	if len(series) == 0 {
		return output.Document{}, &toolRefusal{code: output.CodeEvidenceUnavailable, message: "The collector holds no recent history for this Pod in that window.",
			remedy: "Check the name and namespace with memlens_triage, ask for a longer window, or wait for a few samples after the Pod starts."}
	}
	oldest := now
	for _, item := range series {
		for _, point := range item.Points {
			if point.CapturedAt.Before(oldest) {
				oldest = point.CapturedAt
			}
		}
	}
	history, newest, available := boundedPodHistory(series)
	doc := output.New(kindPodMemoryHistory, now, output.SourceDeep, scope, history)
	// The collector's own account of how reliable its history is, for
	// example after a restart, is not read here, so the result never claims
	// to be complete. It does say when it cannot cover the window asked for.
	doc.Coverage = output.Coverage{Completeness: output.Unknown, Freshness: output.FreshnessFresh, Reasons: []string{"history-reliability-not-read"}}
	if window > 0 && oldest.After(now.Add(-window).Add(historyWindowSlack)) {
		doc.Coverage.Completeness = output.CompletenessPartial
		doc.Coverage.Reasons = append(doc.Coverage.Reasons, "history-shorter-than-window")
	}
	if now.Sub(newest) > triageStaleAfter {
		doc.Coverage.Freshness = output.FreshnessStale
		doc.Coverage.Reasons = append(doc.Coverage.Reasons, "history-stale")
	}
	if available > maxHistoryInstances {
		doc.Truncation = []output.Truncation{{Field: "data.instances", Reason: output.TruncatedByLimit, Returned: maxHistoryInstances,
			Available: &available, Limit: maxHistoryInstances, NextCommands: []string{}}}
	}
	return doc, nil
}

// boundedPodHistory keeps the most recent instances, each thinned to the
// tool's points per series. It returns the time of the newest sample and how
// many instances there were.
func boundedPodHistory(series []api.PodHistory) (podMemoryHistory, time.Time, int) {
	for index := range series {
		points := series[index].Points
		sort.Slice(points, func(a, b int) bool { return points[a].CapturedAt.Before(points[b].CapturedAt) })
	}
	last := func(item api.PodHistory) time.Time {
		if len(item.Points) == 0 {
			return time.Time{}
		}
		return item.Points[len(item.Points)-1].CapturedAt
	}
	sort.SliceStable(series, func(a, b int) bool { return last(series[a]).After(last(series[b])) })
	history := podMemoryHistory{SchemaVersion: 1, Instances: []podHistoryInstance{}}
	for _, item := range series[:min(len(series), maxHistoryInstances)] {
		instance := podHistoryInstance{Samples: len(item.Points), Points: thinned(item.Points, mcpserver.MaxHistoryPoints)}
		// The Node's name is shown only if it is a plain Kubernetes name
		// (agent output threat model, rule R2).
		if nextcommand.SafeNames(item.NodeName) {
			instance.Node = item.NodeName
		}
		history.Instances = append(history.Instances, instance)
	}
	return history, last(series[0]), len(series)
}

// thinned keeps at most limit points, evenly spaced and always the first and
// the last. Each kept point carries the events of the samples dropped before
// it and the highest pressure among them.
func thinned(samples []api.MemoryHistoryPoint, limit int) []podHistoryPoint {
	points := make([]podHistoryPoint, 0, min(len(samples), limit))
	var pending podHistoryPoint
	kept := 0
	for index, sample := range samples {
		pending.OOMKills += sample.OOMKillEventsDelta
		pending.MemoryHighEvents += sample.HighEventsDelta
		pending.MemoryMaxEvents += sample.MaxEventsDelta
		pending.PSISomeAvg10 = max(pending.PSISomeAvg10, sample.PSISomeAvg10)
		pending.PSIFullAvg10 = max(pending.PSIFullAvg10, sample.PSIFullAvg10)
		// Sample index is kept when it is the next of limit evenly spaced
		// positions over the whole series.
		if len(samples) > limit && index != len(samples)-1 && index*(limit-1) < kept*(len(samples)-1) {
			continue
		}
		pending.At, pending.TotalBytes, pending.AnonBytes = sample.CapturedAt, sample.TotalBytes, sample.AnonBytes
		pending.FileCacheBytes, pending.ShmemBytes = sample.FileCacheBytes, sample.ShmemBytes
		pending.ResidualBytes, pending.SwapBytes = sample.ResidualBytes, sample.SwapBytes
		pending.Replayed = sample.Replayed
		points = append(points, pending)
		pending = podHistoryPoint{}
		kept++
	}
	return points
}
