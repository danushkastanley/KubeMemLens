package incident

import (
	"fmt"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
	"github.com/danushkastanley/kube-memlens/internal/nodecontext"
)

// validateNodePressure bounds the per-resource pressure of ADR 0042: at most
// one entry for each resource, percentages a kernel reports, contributors
// only for a reader who may see every Pod, and no Pod identity once redacted.
func validateNodePressure(a nodeanalysis.Analysis, redacted bool) error {
	invalid := fmt.Errorf("invalid Node resource pressure")
	seen := map[nodeanalysis.Resource]bool{}
	for _, p := range a.Pressure {
		cgroupOnly := p.Resource != nodeanalysis.MemoryResource
		switch {
		case !oneOf(string(p.Resource), "memory", "cpu", "io") || seen[p.Resource] || !oneOf(string(p.Severity), "warning", "critical"):
			return invalid
		case p.Source != capability.Cgroup && (cgroupOnly || p.Source != nodecontext.Source):
			return invalid
		case p.CapturedAt.IsZero() || p.CapturedAt.After(a.EvaluatedAt.Add(30*time.Second)) || !nodePercent(p.SomeAvg10):
			return invalid
		case (p.FullAvg10 == nil) != (p.Resource == nodeanalysis.CPUResource) || (p.FullAvg60 == nil) != (p.FullAvg10 == nil):
			return invalid
		case !optionalPercent(p.FullAvg10) || !optionalPercent(p.FullAvg60) || !optionalPercent(p.CoveredUsePercent):
			return invalid
		case len(p.Contributors) > nodeanalysis.MaxContributors || !oneOf(p.OrderedBy, "", nodeanalysis.OrderedByUse, nodeanalysis.OrderedByStall) || len(p.UseFormula) > 256:
			return invalid
		}
		seen[p.Resource] = true
		if a.ContributorAccess != nodeanalysis.ClusterPods && (len(p.Contributors) > 0 || p.CoveredUsePercent != nil || p.Truncated) {
			return fmt.Errorf("Node-only incident contains pressure contributors")
		}
		rows := map[string]bool{}
		for _, c := range p.Contributors {
			key := c.Namespace + "/" + c.Name + "/" + c.UID
			if !dns(c.Namespace) || len(c.Namespace) > 63 || !dns(c.Name) || len(c.UID) > 128 || rows[key] ||
				!optionalPercent(c.UsePercent) || !optionalPercent(c.StalledSomeAvg10) || !optionalPercent(c.StalledFullAvg10) {
				return fmt.Errorf("invalid pressure contributor")
			}
			rows[key] = true
			if redacted && (c.UID != "" || !nodeAliasPattern.MatchString(c.Namespace) || !nodeAliasPattern.MatchString(c.Name) ||
				!strings.HasPrefix(c.Namespace, "namespace-") || !strings.HasPrefix(c.Name, "pod-")) {
				return fmt.Errorf("redacted Node incident contains contributor identity")
			}
		}
	}
	return nil
}

func optionalPercent(value *float64) bool { return value == nil || nodePercent(*value) }
