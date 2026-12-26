package podhistory_test

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/agent"
	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/podhistory"
)

// TestPointsMatchTheCollectorsHistory feeds one node's generated snapshot
// sequence to a collector store and to an agent's history buffer. Every Pod's
// points must be identical: an agent that replays its own points (ADR 0039)
// must hand the collector the points the collector would have built. There are
// no approved differences.
func TestPointsMatchTheCollectorsHistory(t *testing.T) {
	for seed := uint64(1); seed <= 200; seed++ {
		checkSequence(t, seed)
	}
}

func FuzzPointsMatchTheCollectorsHistory(f *testing.F) {
	for _, seed := range []uint64{1, 7, 42, 1 << 40} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, seed uint64) { checkSequence(t, seed) })
}

type pod struct {
	namespace, name, uid string
	containers           []container
}

type container struct {
	name, id, cgroup string
	memory           model.MemoryBreakdown
}

func checkSequence(t testing.TB, seed uint64) {
	t.Helper()
	random := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	const node = "node-a"
	store := collector.NewStoreWithHistory(collector.HistoryOptions{Duration: time.Hour, MaxSeries: 1000, MaxPoints: 181, MaxResponseSeries: 1000})
	at := time.Unix(1_700_000_000, 0).UTC()
	pods := []pod{}
	next := 0
	buffer := agent.NewHistoryBuffer(agent.HistoryBufferOptions{Window: time.Hour, MaxPoints: 181, MaxPods: 1000, MaxBytes: 1 << 30})
	steps := 2 + random.IntN(30)
	for step := 0; step < steps; step++ {
		at = at.Add(time.Duration(1+random.IntN(40)) * time.Second)
		pods = evolve(random, pods, &next)
		snapshot := api.AgentSnapshot{NodeName: node, CapturedAt: at}
		for _, p := range pods {
			for _, c := range p.containers {
				snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{
					Namespace: p.namespace, PodName: p.name, PodUID: p.uid,
					ContainerName: c.name, ContainerID: c.id, CgroupPath: c.cgroup, Memory: c.memory,
				})
			}
		}
		random.Shuffle(len(snapshot.Containers), func(i, j int) {
			snapshot.Containers[i], snapshot.Containers[j] = snapshot.Containers[j], snapshot.Containers[i]
		})
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatalf("seed %d step %d: the collector refused the snapshot: %v", seed, step, err)
		}
		buffer.Record(snapshot)
	}
	want := map[string][]api.MemoryHistoryPoint{}
	identity := map[string]pod{}
	for _, series := range buffer.Series() {
		key := podhistory.Key(series.Namespace, series.PodName, series.PodUID, series.NodeName)
		want[key] = series.Points
		identity[key] = pod{namespace: series.Namespace, name: series.PodName, uid: series.PodUID}
	}
	got := map[string][]api.MemoryHistoryPoint{}
	seen := map[string]bool{}
	for _, p := range identity {
		if seen[p.namespace+"/"+p.name] {
			continue
		}
		seen[p.namespace+"/"+p.name] = true
		for _, series := range store.ListPodHistory(p.namespace, p.name, "", at) {
			got[podhistory.Key(series.Namespace, series.PodName, series.PodUID, series.NodeName)] = series.Points
		}
	}
	if len(got) != len(want) {
		t.Fatalf("seed %d: the collector holds %d series, the agent buffer holds %d", seed, len(got), len(want))
	}
	for key, points := range want {
		if !reflect.DeepEqual(got[key], points) {
			t.Fatalf("seed %d: Pod %q differs\ncollector: %+v\nagent buffer: %+v", seed, identity[key].namespace+"/"+identity[key].name, got[key], points)
		}
	}
}

// evolve changes the node's Pods the way a node does between scans: counters
// grow or reset, containers restart under a new ID or the same one, Pods are
// replaced under the same name, and some records lack a Pod identity.
func evolve(random *rand.Rand, pods []pod, next *int) []pod {
	kept := pods[:0]
	for _, p := range pods {
		switch random.IntN(12) {
		case 0:
			continue
		case 1:
			*next++
			p.uid = fmt.Sprintf("uid-%d", *next)
			for index := range p.containers {
				*next++
				p.containers[index] = newContainer(random, p.containers[index].name, *next)
			}
		}
		for index := range p.containers {
			c := &p.containers[index]
			switch random.IntN(10) {
			case 0:
				*next++
				*c = newContainer(random, c.name, *next)
			case 1:
				c.cgroup = fmt.Sprintf("/kubepods/restarted-%d", random.IntN(1000))
				c.memory = memory(random, model.MemoryBreakdown{})
			default:
				c.memory = memory(random, c.memory)
			}
		}
		kept = append(kept, p)
	}
	pods = kept
	for len(pods) < 1+random.IntN(6) {
		*next++
		p := pod{namespace: fmt.Sprintf("team-%d", random.IntN(3)), name: fmt.Sprintf("pod-%d", random.IntN(8)), uid: fmt.Sprintf("uid-%d", *next)}
		if random.IntN(15) == 0 {
			p.uid = ""
		}
		for index := 0; index <= random.IntN(3); index++ {
			*next++
			p.containers = append(p.containers, newContainer(random, fmt.Sprintf("c%d", index), *next))
		}
		pods = append(pods, p)
	}
	return pods
}

func newContainer(random *rand.Rand, name string, serial int) container {
	return container{name: name, id: fmt.Sprintf("id-%d", serial), cgroup: fmt.Sprintf("/kubepods/%d", serial), memory: memory(random, model.MemoryBreakdown{})}
}

// memory moves every field a history point reads. Counters usually grow and
// sometimes fall, as they do when a cgroup is recreated.
func memory(random *rand.Rand, before model.MemoryBreakdown) model.MemoryBreakdown {
	counter := func(value uint64) uint64 {
		if random.IntN(20) == 0 {
			return uint64(random.IntN(3))
		}
		return value + uint64(random.IntN(5))
	}
	size := func() uint64 { return uint64(random.IntN(1 << 20)) }
	m := before
	m.AnonBytes, m.FileBytes, m.ShmemBytes = size(), size(), size()
	m.SlabReclaimableBytes, m.SlabUnreclaimableBytes = size(), size()
	m.KernelBytes, m.SocketBytes, m.PageTableBytes = size(), size(), size()
	m.FileMappedBytes, m.AnonTHPBytes, m.FileTHPBytes, m.ShmemTHPBytes = size(), size(), size(), size()
	m.TotalBytes = m.AnonBytes + m.FileBytes + m.KernelBytes + size()
	m.SwapCurrentBytes, m.PeakBytes = size(), m.TotalBytes+size()
	m.PSISomeAvg10, m.PSIFullAvg10 = float64(random.IntN(1000))/10, float64(random.IntN(500))/10
	m.OOMEvents, m.OOMKillEvents = counter(m.OOMEvents), counter(m.OOMKillEvents)
	m.HighEvents, m.MaxEvents = counter(m.HighEvents), counter(m.MaxEvents)
	m.LocalEventsKnown = random.IntN(4) != 0
	m.LocalOOMEvents, m.LocalOOMKillEvents = counter(m.LocalOOMEvents), counter(m.LocalOOMKillEvents)
	m.LocalHighEvents, m.LocalMaxEvents = counter(m.LocalHighEvents), counter(m.LocalMaxEvents)
	m.ReclaimCountersKnown = random.IntN(5) != 0
	m.WorkingsetRefaultAnon, m.WorkingsetRefaultFile = counter(m.WorkingsetRefaultAnon), counter(m.WorkingsetRefaultFile)
	m.PageScan, m.PageSteal, m.MajorPageFaults = counter(m.PageScan), counter(m.PageSteal), counter(m.MajorPageFaults)
	return m
}
