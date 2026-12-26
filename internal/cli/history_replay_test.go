package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

func TestHistoryPodMarksThePointsAnAgentGaveBack(t *testing.T) {
	restart := time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)
	series := api.PodHistory{Namespace: "team-a", PodName: "api", NodeName: "node-a", PodUID: "uid-api"}
	for offset := -10; offset <= 5; offset += 5 {
		at := restart.Add(time.Duration(offset) * time.Second)
		series.Points = append(series.Points, api.MemoryHistoryPoint{CapturedAt: at, TotalBytes: 1 << 20, Replayed: at.Before(restart)})
	}
	var out bytes.Buffer
	printPodHistory(&out, []api.PodHistory{series})
	text := out.String()
	for _, want := range []string{"15 Jan 07:59:50 *", "15 Jan 07:59:55 *", "2 of 4 points, up to 07:59:55, are marked *"} {
		if !strings.Contains(text, want) {
			t.Errorf("history pod output lacks %q:\n%s", want, text)
		}
	}
	for _, live := range []string{"15 Jan 08:00:00 *", "15 Jan 08:00:05 *"} {
		if strings.Contains(text, live) {
			t.Errorf("a point this collector recorded itself is marked as replayed (%q):\n%s", live, text)
		}
	}

	for index := range series.Points {
		series.Points[index].Replayed = false
	}
	out.Reset()
	printPodHistory(&out, []api.PodHistory{series})
	if strings.Contains(out.String(), "*") || strings.Contains(out.String(), "gave them back") {
		t.Errorf("history with no replayed point mentions replay:\n%s", out.String())
	}
}

func TestMCPPodHistoryMarksReplayedSamples(t *testing.T) {
	restart := time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)
	series := api.PodHistory{Namespace: "team-a", PodName: "api", NodeName: "node-a"}
	for offset := -10; offset <= 5; offset += 5 {
		at := restart.Add(time.Duration(offset) * time.Second)
		series.Points = append(series.Points, api.MemoryHistoryPoint{CapturedAt: at, Replayed: at.Before(restart)})
	}
	history, _, _ := boundedPodHistory([]api.PodHistory{series})
	var got []bool
	for _, point := range history.Instances[0].Points {
		got = append(got, point.Replayed)
	}
	if want := []bool{true, true, false, false}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
		t.Fatalf("replayed flags %v, want %v", got, want)
	}
}

func TestStatusSaysWhatAgentsReplayed(t *testing.T) {
	from := time.Date(2027, 1, 15, 7, 45, 0, 0, time.UTC)
	report := statusReport{Store: &api.StoreDebug{}}
	if text := renderStatusReport(report); strings.Contains(text, "replayed") {
		t.Fatalf("status mentions replay for a collector that reports none:\n%s", text)
	}
	report.Store.Reliability.History.Replay = &api.HistoryReplay{NodesReplayed: 2, NodesExpected: 3, ReplayedFrom: from, PointsAccepted: 540}
	text := renderStatusReport(report)
	if want := "  history replayed by agents: 2 of 3 nodes, 540 points, from 2027-01-15T07:45:00Z\n"; !strings.Contains(text, want) {
		t.Fatalf("status lacks %q:\n%s", want, text)
	}
	if strings.Contains(text, "refused") {
		t.Fatalf("status reports refused points when there were none:\n%s", text)
	}
	report.Store.Reliability.History.Replay.PointsRejected = 7
	if text := renderStatusReport(report); !strings.Contains(text, "540 points, from 2027-01-15T07:45:00Z; 7 points refused\n") {
		t.Fatalf("status does not report the 7 refused points:\n%s", text)
	}
}

func TestStatusCountsTheRemovedRecordsAgentsGaveBack(t *testing.T) {
	report := statusReport{Store: &api.StoreDebug{Removed: &api.RemovedDebug{Held: 5, Max: 2000}}}
	if text := renderStatusReport(report); strings.Contains(text, "given back") {
		t.Fatalf("status mentions records given back when there are none:\n%s", text)
	}
	report.Store.Removed.Replayed = 3
	if text := renderStatusReport(report); !strings.Contains(text, "  given back by agents after a collector restart: 3\n") {
		t.Fatalf("status does not count the 3 records agents gave back:\n%s", text)
	}
}
