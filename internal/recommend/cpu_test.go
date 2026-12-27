package recommend

import (
	"regexp"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/explain"
)

// ADR 0041: one step for a throttled Pod, which never names a value to set.
func TestAThrottledPodGetsOneStepThatNamesNoValue(t *testing.T) {
	steps := ForFinding(explain.Result{Diagnosis: explain.DiagnosisCPUThrottled, CPUThrottling: &explain.CPUThrottling{Share: 0.98, LimitKnown: true, LimitMillis: 100}})
	if len(steps) != 2 || steps[0].ID != "review-cpu-limit" || steps[0].Priority != "investigate" || steps[1].ID != "no-automatic-mutation" {
		t.Fatalf("steps = %+v", steps)
	}
	text := steps[0].Action + steps[0].Rationale
	for _, condition := range steps[0].Conditions {
		text += condition
	}
	if regexp.MustCompile(`[0-9]`).MatchString(text) {
		t.Fatalf("the step names a number: %s", text)
	}
}
