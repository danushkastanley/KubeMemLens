package agent

import (
	"os"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/collector"
	"sigs.k8s.io/yaml"
)

// The chart passes the agent a history buffer flag only for a value that
// differs from the chart's default, so that the default arguments are ones an
// older agent image still accepts. That is only right while the agent's own
// defaults are the chart's, and the collector's history defaults too.
func TestHistoryBufferDefaultsAreTheChartsDefaults(t *testing.T) {
	raw, err := os.ReadFile("../../charts/kube-memlens/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		Agent struct {
			HistoryReplay struct {
				Enabled bool `json:"enabled"`
				MaxPods int  `json:"maxPods"`
			} `json:"historyReplay"`
		} `json:"agent"`
		Collector struct {
			History struct {
				Duration  string `json:"duration"`
				MaxPoints int    `json:"maxPoints"`
			} `json:"history"`
		} `json:"collector"`
	}
	if err := yaml.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	window, err := time.ParseDuration(values.Collector.History.Duration)
	if err != nil {
		t.Fatal(err)
	}
	chart := HistoryBufferOptions{Window: window, MaxPoints: values.Collector.History.MaxPoints, MaxPods: values.Agent.HistoryReplay.MaxPods}
	agent := DefaultHistoryBufferOptions()
	agent.MaxBytes = 0
	if !values.Agent.HistoryReplay.Enabled || chart != agent {
		t.Fatalf("chart defaults enabled=%t %+v, agent defaults %+v: the chart passes no flag for a default, so the two must be equal", values.Agent.HistoryReplay.Enabled, chart, agent)
	}
	if defaults := collector.DefaultHistoryOptions(); defaults.Duration != agent.Window || defaults.MaxPoints != agent.MaxPoints {
		t.Fatalf("collector history defaults %s and %d points, agent buffer defaults %s and %d", defaults.Duration, defaults.MaxPoints, agent.Window, agent.MaxPoints)
	}
}
