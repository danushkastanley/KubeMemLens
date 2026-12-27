package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/cost"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/output"
)

const pricesFlagHelp = "price file to add a cost section from; prices are read from this file only and never fetched"

var errPricesNeedDeepEvidence = errors.New("--prices requires deep container evidence: restricted mode has no request or peak to price")

// loadPrices reads the operator's price file. A file that cannot be read or
// is not valid is the caller's mistake: an invalid argument, exit status 2.
func loadPrices(path string) (*cost.Prices, error) {
	if path == "" {
		return nil, nil
	}
	prices, err := cost.LoadPrices(path)
	if err != nil {
		return nil, &output.ExitError{Code: output.ExitUsage, Err: output.InvalidArgument("%s", err.Error())}
	}
	return &prices, nil
}

// maxStartReads bounds the Pod status reads one cost block makes. A workload
// with more Pods than this reports the peak's period as not known.
const maxStartReads = 20

// podCost prices the request and peak of the Pods' running containers. A
// container that is not running has no peak reading and is not in
// Containers, so it is not priced.
//
// When each container started is not in the evidence. It is read from each
// Pod's status with the caller's own access (ADR 0043). The peak's period is
// reported only when every container that has a peak has a start time, from
// the same Pod instance; one that is missing, refused or from a replacement
// Pod leaves the whole period not known.
func podCost(ctx context.Context, reader any, prices *cost.Prices, pods []api.PodSnapshot, now time.Time) *cost.Block {
	if prices == nil {
		return nil
	}
	input := cost.Input{Pods: len(pods), Now: now}
	starts, canRead := reader.(client.ContainerStartReader)
	known := canRead && len(pods) <= maxStartReads
	for _, pod := range pods {
		var podStarts client.PodContainerStarts
		if known {
			var err error
			if podStarts, err = starts.ContainerStartTimes(ctx, pod.Namespace, pod.PodName); err != nil || podStarts.UID == "" || podStarts.UID != pod.PodUID {
				known = false
			}
		}
		for _, container := range pod.Containers {
			if known && container.Context.MemoryRequestKnown && container.Context.MemoryRequestBytes > 0 && container.Memory.PeakKnown {
				started, ok := podStarts.StartedAt[container.ContainerName]
				switch {
				case !ok:
					known = false
				case started.After(input.StartedAt):
					// The youngest container bounds how long the peak covers.
					input.StartedAt = started
				}
			}
			input.Containers = append(input.Containers, cost.Container{
				MemoryRequestBytes: container.Context.MemoryRequestBytes, MemoryRequestKnown: container.Context.MemoryRequestKnown,
				PeakBytes: container.Memory.PeakBytes, PeakKnown: container.Memory.PeakKnown,
				CPURequestMillis: container.Context.CPU.RequestMillis, CPURequestKnown: container.Context.CPU.RequestKnown,
			})
		}
	}
	if !known {
		input.StartedAt = time.Time{}
	}
	block := cost.Estimate(*prices, input)
	return &block
}

// costLines is the text form of the cost block.
func costLines(block *cost.Block) []string {
	if block == nil {
		return nil
	}
	money := func(value string) string { return value + " " + block.Currency }
	scope := "this Pod"
	if block.Pods > 1 {
		scope = fmt.Sprintf("the %d Pods observed now", block.Pods)
	}
	m := block.Memory
	lines := []string{
		fmt.Sprintf("Cost per month (%d hours), for %s, from your price file:", block.HoursPerMonth, scope),
		fmt.Sprintf("  Memory price: %s per GiB", money(m.PricePerGiBMonth)),
		fmt.Sprintf("  Requested: %s, %s", model.FormatBytes(m.Requested.Bytes), money(m.Requested.PerMonth)),
	}
	if m.Peak != nil {
		since := "since the containers started"
		if m.PeakSince != nil {
			since = "since " + m.PeakSince.Format(time.RFC3339)
		}
		lines = append(lines,
			fmt.Sprintf("  Peak used %s: %s, %s", since, model.FormatBytes(m.Peak.Bytes), money(m.Peak.PerMonth)),
			fmt.Sprintf("  Requested and not used %s: %s, %s", since, model.FormatBytes(m.RequestedAbovePeak.Bytes), money(m.RequestedAbovePeak.PerMonth)))
	}
	if block.CPU != nil {
		lines = append(lines, fmt.Sprintf("  CPU requested: %dm at %s per core, %s", block.CPU.RequestedMillis, money(block.CPU.PricePerCoreMonth), money(block.CPU.RequestedPerMonth)))
	}
	for _, caveat := range block.Caveats {
		lines = append(lines, "  - "+caveat.Text)
	}
	return append(lines, "  These are prices of what was observed. They do not say what the request should be.")
}
