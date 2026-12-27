package triage

import (
	"sort"

	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
)

const (
	// MaxPressureNodes bounds the section and the analysis reads behind it.
	MaxPressureNodes = 10
	// MaxPressureContributors is how many Pods are named for each resource.
	MaxPressureContributors = 5
)

// NodePressure is the report's section for Nodes under pressure in the scope
// (ADR 0042). It is not a finding: a finding names a Pod and a diagnosis, and
// a contributor here only used the most, or stalled the most, at the time.
type NodePressure struct {
	Nodes []PressuredNode `json:"nodes"`
	// NodesNotListed counts Nodes under pressure beyond MaxPressureNodes.
	NodesNotListed int `json:"nodesNotListed"`
	// Caveat is set when any contributor is listed.
	Caveat string `json:"caveat,omitempty"`
}

type PressuredNode struct {
	Node      string              `json:"node"`
	Resources []PressuredResource `json:"resources"`
}

// PressuredResource uses node analysis's severities, warning and critical,
// not a finding's. The averages and contributors are absent when only the
// Node's status could be read.
type PressuredResource struct {
	Resource              string            `json:"resource"`
	Severity              string            `json:"severity"`
	SomeAvg10             *float64          `json:"someAvg10,omitempty"`
	FullAvg10             *float64          `json:"fullAvg10,omitempty"`
	OrderedBy             string            `json:"orderedBy,omitempty"`
	Contributors          []NodeContributor `json:"contributors,omitempty"`
	ContributorsTruncated bool              `json:"contributorsTruncated,omitempty"`
}

// NodeContributor keeps use and stall as two numbers; they are never a score.
type NodeContributor struct {
	Namespace        string   `json:"namespace"`
	Name             string   `json:"name"`
	UsePercent       *float64 `json:"usePercent,omitempty"`
	StalledSomeAvg10 *float64 `json:"stalledSomeAvg10,omitempty"`
	StalledFullAvg10 *float64 `json:"stalledFullAvg10,omitempty"`
}

// NodePressureInput is one Node whose status says it is under pressure.
// Analysis is nil when the analysis could not be read.
type NodePressureInput struct {
	Node     string
	Summary  []nodeanalysis.PressureSummary
	Analysis *nodeanalysis.Analysis
}

// BuildNodePressure makes the section. A Node whose analysis no longer shows
// pressure is left out: the status was read a moment earlier. With no Node to
// list and none left out there is no section.
func BuildNodePressure(inputs []NodePressureInput, notListed int) *NodePressure {
	section := &NodePressure{Nodes: []PressuredNode{}, NodesNotListed: notListed}
	for _, input := range inputs {
		node := PressuredNode{Node: input.Node}
		switch {
		case input.Analysis == nil:
			for _, item := range input.Summary {
				node.Resources = append(node.Resources, PressuredResource{Resource: string(item.Resource), Severity: string(item.Severity)})
			}
		default:
			for _, pressure := range input.Analysis.Pressure {
				some := pressure.SomeAvg10
				resource := PressuredResource{Resource: string(pressure.Resource), Severity: string(pressure.Severity), SomeAvg10: &some, FullAvg10: pressure.FullAvg10,
					ContributorsTruncated: pressure.Truncated || len(pressure.Contributors) > MaxPressureContributors}
				for _, contributor := range pressure.Contributors[:min(len(pressure.Contributors), MaxPressureContributors)] {
					resource.Contributors = append(resource.Contributors, NodeContributor{Namespace: contributor.Namespace, Name: contributor.Name,
						UsePercent: contributor.UsePercent, StalledSomeAvg10: contributor.StalledSomeAvg10, StalledFullAvg10: contributor.StalledFullAvg10})
				}
				if len(resource.Contributors) > 0 {
					resource.OrderedBy = pressure.OrderedBy
					section.Caveat = string(nodeanalysis.ContributionIsCorrelation)
				}
				node.Resources = append(node.Resources, resource)
			}
		}
		if len(node.Resources) > 0 {
			section.Nodes = append(section.Nodes, node)
		}
	}
	if len(section.Nodes) == 0 && notListed == 0 {
		return nil
	}
	sort.SliceStable(section.Nodes, func(i, j int) bool {
		left, right := critical(section.Nodes[i]), critical(section.Nodes[j])
		if left != right {
			return left
		}
		return section.Nodes[i].Node < section.Nodes[j].Node
	})
	return section
}

func critical(node PressuredNode) bool {
	for _, resource := range node.Resources {
		if resource.Severity == string(nodeanalysis.Critical) {
			return true
		}
	}
	return false
}
