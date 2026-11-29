package tui

import (
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/risk"
)

type riskPresentation struct {
	score   int
	label   string
	reasons []string
	stale   bool
}

func podRisk(pod api.PodSnapshot, now time.Time, staleAfter time.Duration) riskPresentation {
	return presentRisk(risk.Pod(pod, now, staleAfter))
}

func memoryRisk(memory model.MemoryBreakdown, severity explain.Severity) riskPresentation {
	return presentRisk(risk.Memory(memory, severity))
}

func presentRisk(assessment risk.Assessment) riskPresentation {
	label := severityLabel(assessment.Severity)
	if assessment.Stale {
		label = "STALE"
	}
	return riskPresentation{score: assessment.Score, label: label, reasons: assessment.Reasons, stale: assessment.Stale}
}

func (m appModel) staleAfter() time.Duration {
	interval := m.opts.RefreshInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	threshold := interval * 3
	if threshold < 15*time.Second {
		threshold = 15 * time.Second
	}
	if threshold > time.Minute {
		threshold = time.Minute
	}
	return threshold
}

func (m appModel) riskNow() time.Time {
	if !m.lastRefresh.IsZero() {
		return m.lastRefresh
	}
	return time.Now()
}

func riskReasonsText(risk riskPresentation) string {
	return strings.Join(risk.reasons, "; ")
}
