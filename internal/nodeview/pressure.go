package nodeview

import (
	"fmt"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
)

// pressureLines prints each resource the Node is under pressure for, then the
// Pods that used it most or stalled on it most. Use and stall stay two
// numbers, and the last line says what the list does not show (ADR 0042).
func pressureLines(a nodeanalysis.Analysis, now time.Time) []string {
	if len(a.Pressure) == 0 {
		return nil
	}
	lines := []string{"", "Node under pressure (PSI: share of time tasks waited for the resource):"}
	listed := false
	for _, p := range a.Pressure {
		line := fmt.Sprintf("%s: %s; some avg10 %.2f%%", p.Resource, p.Severity, p.SomeAvg10)
		if p.FullAvg10 != nil && p.FullAvg60 != nil {
			line += fmt.Sprintf("; full avg10 %.2f%%; full avg60 %.2f%%", *p.FullAvg10, *p.FullAvg60)
		}
		lines = append(lines, line+"; source "+string(p.Source)+"; "+sample(p.CapturedAt, now))
		if len(p.Contributors) == 0 {
			if a.ContributorAccess == nodeanalysis.ClusterPods {
				lines = append(lines, "  No mapped Pod used or stalled on "+string(p.Resource)+".")
			}
			continue
		}
		listed = true
		heading := "  Pods by " + p.OrderedBy
		if p.CoveredUsePercent != nil {
			heading += fmt.Sprintf("; the listed Pods cover %.1f%% of mapped use", *p.CoveredUsePercent)
		}
		lines = append(lines, heading+":")
		if p.UseFormula != "" {
			lines = append(lines, "  Use: "+p.UseFormula)
		}
		for index, c := range p.Contributors {
			line := fmt.Sprintf("  %d. %s/%s: uses %s; stalled some avg10 %s", index+1, c.Namespace, c.Name, percent(c.UsePercent, 1), percent(c.StalledSomeAvg10, 2))
			// A Pod's CPU pressure has no full stall worth reading here, as the Node's has none.
			if p.Resource != nodeanalysis.CPUResource {
				line += "; full avg10 " + percent(c.StalledFullAvg10, 2)
			}
			lines = append(lines, line)
		}
		if p.Truncated {
			lines = append(lines, fmt.Sprintf("  List limited to %d Pods.", len(p.Contributors)))
		}
	}
	if a.ContributorAccess != nodeanalysis.ClusterPods {
		lines = append(lines, "Contributors need permission to list Pods in every namespace.")
	}
	if listed {
		lines = append(lines, "These Pods used the most, or stalled the most, while the Node was under pressure. That does not show which Pod caused it.")
	}
	return lines
}

func percent(value *float64, digits int) string {
	if value == nil {
		return "not known"
	}
	return fmt.Sprintf("%.*f%%", digits, *value)
}

func cpuTime(micros *uint64) string {
	if micros == nil {
		return "not known"
	}
	return fmt.Sprintf("%.0f ms", float64(*micros)/1000)
}
