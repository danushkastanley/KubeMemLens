package risk

import (
	"fmt"

	"github.com/danushkastanley/kube-memlens/internal/explain"
)

// withPodCgroupEvents scores recent Pod cgroup events with the weights
// Memory gives the containers' own events. They are counted in the Pod's
// memory.events.local, which no container reports, so nothing is counted twice.
func withPodCgroupEvents(risk Assessment, events explain.PodCgroupEvents) Assessment {
	if !events.Recorded() {
		return risk
	}
	if len(risk.Reasons) == 1 && risk.Reasons[0] == severityOnlyReason {
		risk.Reasons = nil
	}
	if events.OOMKill > 0 {
		risk.Score += 40
		risk.Reasons = append(risk.Reasons, fmt.Sprintf("%d recent Pod cgroup OOM kill event(s)", events.OOMKill))
	} else if events.OOM > 0 {
		risk.Score += 30
		risk.Reasons = append(risk.Reasons, fmt.Sprintf("%d recent Pod cgroup OOM event(s)", events.OOM))
	}
	if events.Max > 0 {
		risk.Score += 20
		risk.Reasons = append(risk.Reasons, fmt.Sprintf("%d recent Pod cgroup memory.max event(s)", events.Max))
	}
	return risk
}
