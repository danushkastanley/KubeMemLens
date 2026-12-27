package nodeanalysis

// PressureSummary names one resource a Node is under pressure for, with no
// numbers and no Pods. The collector puts it in a Node's status so that a
// reader can tell which Nodes are worth an analysis read.
type PressureSummary struct {
	Resource Resource `json:"resource"`
	Severity Severity `json:"severity"`
}

// SummariseAgentPressure judges an agent's reading at the analysis
// thresholds. Only a warning or a critical resource is returned; a reading
// that was not read, or is not a percentage, is left out.
func SummariseAgentPressure(pressure AgentPressure) []PressureSummary {
	var summary []PressureSummary
	for _, item := range []struct {
		resource Resource
		reading  PressureReading
		hasFull  bool
	}{{MemoryResource, pressure.Memory, true}, {CPUResource, pressure.CPU, false}, {IOResource, pressure.IO, true}} {
		if !usable(item.reading) {
			continue
		}
		if _, _, severity := classify(item.reading, item.hasFull); severity == Warning || severity == Critical {
			summary = append(summary, PressureSummary{Resource: item.resource, Severity: severity})
		}
	}
	return summary
}
