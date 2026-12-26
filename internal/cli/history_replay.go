package cli

import (
	"fmt"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// renderHistoryReplay reports what agents gave this collector generation back
// from their history buffers. A collector nothing was replayed to, or one too
// old to report it, sends no block and the lines are left out.
func renderHistoryReplay(replay *api.HistoryReplay) string {
	if replay == nil {
		return ""
	}
	text := fmt.Sprintf("  history replayed by agents: %d of %d nodes, %d points", replay.NodesReplayed, replay.NodesExpected, replay.PointsAccepted)
	if !replay.ReplayedFrom.IsZero() {
		text += ", from " + replay.ReplayedFrom.UTC().Format(time.RFC3339)
	}
	if replay.PointsRejected > 0 {
		text += fmt.Sprintf("; %d points refused", replay.PointsRejected)
	}
	return text + "\n"
}

// replayedHistoryNote says how much of a printed Pod series came from the
// node's agent after a collector restart, or nothing when none did.
func replayedHistoryNote(points []api.MemoryHistoryPoint) string {
	replayed := 0
	var last time.Time
	for _, point := range points {
		if point.Replayed {
			replayed++
			if point.CapturedAt.After(last) {
				last = point.CapturedAt
			}
		}
	}
	if replayed == 0 {
		return ""
	}
	return fmt.Sprintf("%d of %d points, up to %s, are marked *: the collector restarted, and the node's agent gave them back from its own buffer.\n",
		replayed, len(points), last.UTC().Format("15:04:05"))
}
