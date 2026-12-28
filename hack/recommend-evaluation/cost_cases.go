package main

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/cost"
)

// The cost cases price observed amounts (ADR 0043). They are not
// recommendation rules, so they have their own file and their own gate: every
// labelled amount and caveat must equal what internal/cost returns.

// costPriceFile is the one price file every case is priced from.
const costPriceFile = "apiVersion: memlens.kubememlens.io/v1\nkind: Prices\ncurrency: USD\nmemory:\n  perGiBMonth: \"3.20\"\n"
const costCPUPrice = "cpu:\n  perCoreMonth: \"25.00\"\n"

var costID = regexp.MustCompile(`^cost-[a-z0-9-]{1,64}$`)
var costAmount = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{2}$`)
var costCaveats = []string{cost.PeakWindowShort, cost.PeakWindowUnknown, cost.RequestNotSet, cost.PeakUnavailable, cost.ReplicasDiffer}

type CostCorpus struct {
	SchemaVersion int        `json:"schemaVersion"`
	Cases         []CostCase `json:"cases"`
}
type CostCase struct {
	ID         string          `json:"id"`
	Containers []CostContainer `json:"containers"`
	Pods       int             `json:"pods"`
	// StartedAgeSeconds is how long ago the youngest container started; left
	// out, the start is not known.
	StartedAgeSeconds *int         `json:"startedAgeSeconds,omitempty"`
	CPUPriced         bool         `json:"cpuPriced,omitempty"`
	Expected          CostExpected `json:"expected"`
}

// A value left out is a value that was not read, never zero.
type CostContainer struct {
	RequestBytes     *uint64 `json:"requestBytes,omitempty"`
	PeakBytes        *uint64 `json:"peakBytes,omitempty"`
	CPURequestMillis *int64  `json:"cpuRequestMillis,omitempty"`
}
type CostExpected struct {
	Requested          cost.Amount  `json:"requested"`
	Peak               *cost.Amount `json:"peak,omitempty"`
	RequestedAbovePeak *cost.Amount `json:"requestedAbovePeak,omitempty"`
	PeakSinceKnown     bool         `json:"peakSinceKnown"`
	CPU                *CostCPU     `json:"cpu,omitempty"`
	Caveats            []string     `json:"caveats"`
}
type CostCPU struct {
	RequestedMillis          int64  `json:"requestedMillis"`
	RequestedPerMonth        string `json:"requestedPerMonth"`
	ContainersWithoutRequest int    `json:"containersWithoutRequest"`
}
type CostCaseResult struct {
	ID          string   `json:"id"`
	Passed      bool     `json:"passed"`
	Differences []string `json:"differences"`
}
type CostReport struct {
	SchemaVersion int              `json:"schemaVersion"`
	Passed        bool             `json:"passed"`
	Cases         []CostCaseResult `json:"cases"`
	// MissingCaveats lists caveat codes no case is labelled with.
	MissingCaveats []string `json:"missingCaveats"`
}

func loadCostCorpus(input io.Reader) (CostCorpus, error) {
	var corpus CostCorpus
	raw, err := io.ReadAll(io.LimitReader(input, (64<<10)+1))
	if err != nil || len(raw) > 64<<10 || duplicateKeys(json.NewDecoder(bytes.NewReader(raw)), 0) != nil {
		return corpus, errCorpus
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&corpus) != nil || d.Decode(new(any)) != io.EOF {
		return corpus, errCorpus
	}
	if corpus.SchemaVersion != 1 || len(corpus.Cases) == 0 || len(corpus.Cases) > 64 {
		return corpus, errCorpus
	}
	seen := map[string]bool{}
	for _, c := range corpus.Cases {
		if !costID.MatchString(c.ID) || seen[c.ID] || validateCostCase(c) != nil {
			return corpus, errCorpus
		}
		seen[c.ID] = true
	}
	return corpus, nil
}

func validateCostCase(c CostCase) error {
	const maxBytes, maxMillis = 1 << 50, 1 << 20
	if len(c.Containers) == 0 || len(c.Containers) > 16 || c.Pods < 1 || c.Pods > len(c.Containers) ||
		(c.StartedAgeSeconds != nil && (*c.StartedAgeSeconds < 0 || *c.StartedAgeSeconds > 10*365*24*3600)) {
		return errCorpus
	}
	for _, item := range c.Containers {
		if (item.RequestBytes != nil && *item.RequestBytes > maxBytes) || (item.PeakBytes != nil && *item.PeakBytes > maxBytes) ||
			(item.CPURequestMillis != nil && (*item.CPURequestMillis < 0 || *item.CPURequestMillis > maxMillis)) {
			return errCorpus
		}
	}
	e := c.Expected
	amounts := []*cost.Amount{&e.Requested, e.Peak, e.RequestedAbovePeak}
	for _, a := range amounts {
		if a != nil && (a.Bytes > maxBytes*16 || !costAmount.MatchString(a.PerMonth)) {
			return errCorpus
		}
	}
	if (e.Peak == nil) != (e.RequestedAbovePeak == nil) || (e.CPU != nil) != c.CPUPriced ||
		(e.CPU != nil && !costAmount.MatchString(e.CPU.RequestedPerMonth)) || e.Caveats == nil {
		return errCorpus
	}
	for i, code := range e.Caveats {
		if !slices.Contains(costCaveats, code) || slices.Contains(e.Caveats[:i], code) {
			return errCorpus
		}
	}
	return nil
}

// duplicateKeys refuses an object that names a key twice, in any case.
func duplicateKeys(d *json.Decoder, depth int) error {
	if depth > 8 {
		return errCorpus
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for d.More() {
		if delim == '{' {
			key, err := d.Token()
			name, isString := key.(string)
			if err != nil || !isString || seen[strings.ToLower(name)] {
				return errCorpus
			}
			seen[strings.ToLower(name)] = true
		}
		if err := duplicateKeys(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

// estimateCost prices one case through the production parser and estimate.
func estimateCost(c CostCase) (cost.Block, error) {
	file := costPriceFile
	if c.CPUPriced {
		file += costCPUPrice
	}
	prices, err := cost.ParsePrices([]byte(file))
	if err != nil {
		return cost.Block{}, err
	}
	input := cost.Input{Pods: c.Pods, Now: fixtureTime}
	if c.StartedAgeSeconds != nil {
		input.StartedAt = fixtureTime.Add(-time.Duration(*c.StartedAgeSeconds) * time.Second)
	}
	for _, item := range c.Containers {
		var container cost.Container
		if item.RequestBytes != nil {
			container.MemoryRequestBytes, container.MemoryRequestKnown = *item.RequestBytes, true
		}
		if item.PeakBytes != nil {
			container.PeakBytes, container.PeakKnown = *item.PeakBytes, true
		}
		if item.CPURequestMillis != nil {
			container.CPURequestMillis, container.CPURequestKnown = *item.CPURequestMillis, true
		}
		input.Containers = append(input.Containers, container)
	}
	return cost.Estimate(prices, input), nil
}

func sameAmount(want, got *cost.Amount) bool {
	return (want == nil) == (got == nil) && (want == nil || *want == *got)
}

// evaluateCost compares every label with the estimate and names what differs.
func evaluateCost(corpus CostCorpus) (CostReport, error) {
	report := CostReport{SchemaVersion: 1, Passed: true, Cases: []CostCaseResult{}, MissingCaveats: []string{}}
	labelled := map[string]bool{}
	for _, c := range corpus.Cases {
		block, err := estimateCost(c)
		if err != nil {
			return report, err
		}
		result := CostCaseResult{ID: c.ID, Differences: []string{}}
		differ := func(same bool, field string) {
			if !same {
				result.Differences = append(result.Differences, field)
			}
		}
		e := c.Expected
		differ(e.Requested == block.Memory.Requested, "requested")
		differ(sameAmount(e.Peak, block.Memory.Peak), "peak")
		differ(sameAmount(e.RequestedAbovePeak, block.Memory.RequestedAbovePeak), "requestedAbovePeak")
		differ(e.PeakSinceKnown == (block.Memory.PeakSince != nil), "peakSince")
		differ((e.CPU == nil) == (block.CPU == nil) && (e.CPU == nil || *e.CPU == CostCPU{block.CPU.RequestedMillis, block.CPU.RequestedPerMonth, block.CPU.ContainersWithoutRequest}), "cpu")
		codes := []string{}
		for _, caveat := range block.Caveats {
			codes = append(codes, caveat.Code)
			differ(caveat.Text != "", "caveat text of "+caveat.Code)
		}
		differ(slices.Equal(e.Caveats, codes), "caveats")
		// 730 is written out: the label is the documented month, not the constant.
		differ(block.Currency == "USD" && block.HoursPerMonth == 730, "currency or month")
		for _, code := range e.Caveats {
			labelled[code] = true
		}
		result.Passed = len(result.Differences) == 0
		report.Passed = report.Passed && result.Passed
		report.Cases = append(report.Cases, result)
	}
	for _, code := range costCaveats {
		if !labelled[code] {
			report.MissingCaveats = append(report.MissingCaveats, code)
			report.Passed = false
		}
	}
	return report, nil
}
