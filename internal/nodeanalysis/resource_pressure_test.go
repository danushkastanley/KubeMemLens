package nodeanalysis

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/nodecontext"
)

func reading(some10, full10, full60 float64) PressureReading {
	return PressureReading{Available: true, SomeAvg10: some10, FullAvg10: full10, FullAvg60: full60}
}

// agentOnlyInput is a Node on a default install: no node context component,
// an agent snapshot, and a reader who may list every Pod.
func agentOnlyInput(pressure AgentPressure, containers ...Container) Input {
	now := time.Unix(1800000000, 0).UTC()
	pressure.NodeUID, pressure.CapturedAt = "uid-a", now
	return Input{Now: now, NodeName: "node-a", NodeUID: "uid-a", SourceAvailability: capability.Unreported, Access: ClusterPods, AgentPressure: &pressure,
		Cgroup: CgroupFrame{NodeUID: "uid-a", CapturedAt: now, Coverage: Complete, Containers: containers}}
}

func pressureFor(t *testing.T, a Analysis, resource Resource) *ResourcePressure {
	t.Helper()
	for index := range a.Pressure {
		if a.Pressure[index].Resource == resource {
			return &a.Pressure[index]
		}
	}
	return nil
}

func signalCodes(a Analysis) []string {
	codes := []string{}
	for _, signal := range a.Signals {
		codes = append(codes, fmt.Sprintf("%s/%s/%s", signal.Code, signal.Severity, signal.Source))
	}
	slices.Sort(codes)
	return codes
}

// Each resource is judged at the thresholds memory has always used. CPU has
// no full stall for a whole Node, so it is a warning at most.
func TestAgentPressureThresholdsForEachResource(t *testing.T) {
	for name, test := range map[string]struct {
		reading          PressureReading
		memory, cpu, io  Severity
		memoryCode, ioCd string
	}{
		"nothing stalled":            {reading(0, 0, 0), Normal, "", "", "node-low-reported-stall-10s", ""},
		"some just below warning":    {reading(9.99, 0.99, 0.99), Normal, "", "", "node-low-reported-stall-10s", ""},
		"some at warning":            {reading(10, 0, 0), Warning, Warning, Warning, "node-some-stall-10s", "node-io-some-stall-10s"},
		"full at warning":            {reading(0, 1, 0.5), Warning, "", Warning, "node-full-stall-10s", "node-io-full-stall-10s"},
		"full just below critical":   {reading(50, 9.99, 0.99), Warning, Warning, Warning, "node-full-stall-10s", "node-io-full-stall-10s"},
		"full at critical":           {reading(0, 10, 0), Critical, "", Critical, "node-full-stall-10s", "node-io-full-stall-10s"},
		"sustained full at critical": {reading(0, 0.5, 1), Critical, "", Critical, "node-sustained-full-stall-60s", "node-io-sustained-full-stall-60s"},
		"everything stalled":         {reading(100, 100, 100), Critical, Warning, Critical, "node-full-stall-10s", "node-io-full-stall-10s"},
	} {
		for _, resource := range []Resource{MemoryResource, CPUResource, IOResource} {
			pressure := AgentPressure{}
			want, code := test.memory, test.memoryCode
			switch resource {
			case MemoryResource:
				pressure.Memory = test.reading
			case CPUResource:
				pressure.CPU, want, code = test.reading, test.cpu, "node-cpu-some-stall-10s"
			case IOResource:
				pressure.IO, want, code = test.reading, test.io, test.ioCd
			}
			a, err := Analyse(agentOnlyInput(pressure))
			if err != nil {
				t.Fatal(err)
			}
			entry := pressureFor(t, a, resource)
			pressured := want == Warning || want == Critical
			if (entry != nil) != pressured || len(a.Pressure) > 1 {
				t.Fatalf("%s, %s: pressure %+v, want pressured=%t", name, resource, a.Pressure, pressured)
			}
			wantSeverity := want
			if want == "" {
				wantSeverity = Unknown
			}
			if a.Severity != wantSeverity {
				t.Fatalf("%s, %s: severity %s, want %s", name, resource, a.Severity, wantSeverity)
			}
			wantSignals := []string{}
			if want != "" {
				wantSignals = []string{fmt.Sprintf("%s/%s/%s", code, want, capability.Cgroup)}
			}
			if got := signalCodes(a); !slices.Equal(got, wantSignals) {
				t.Fatalf("%s, %s: signals %v, want %v", name, resource, got, wantSignals)
			}
			if entry == nil {
				continue
			}
			if entry.Severity != want || entry.Source != capability.Cgroup || entry.SomeAvg10 != test.reading.SomeAvg10 || !entry.CapturedAt.Equal(a.EvaluatedAt) {
				t.Fatalf("%s, %s: entry %+v", name, resource, entry)
			}
			if hasFull := resource != CPUResource; (entry.FullAvg10 != nil) != hasFull || (entry.FullAvg60 != nil) != hasFull ||
				hasFull && (*entry.FullAvg10 != test.reading.FullAvg10 || *entry.FullAvg60 != test.reading.FullAvg60) {
				t.Fatalf("%s, %s: full averages %v %v", name, resource, entry.FullAvg10, entry.FullAvg60)
			}
		}
	}
}

// Where the node context is on, the kubelet stays the source for memory and
// the agent is the source for CPU and I/O. Where it is off, or reports no
// PSI, the agent is the source for all three.
func TestMemoryComesFromTheKubeletWhereItReportsPSI(t *testing.T) {
	agent := AgentPressure{Memory: reading(0, 50, 50), CPU: reading(40, 0, 0), IO: reading(20, 0, 0)}
	input := testInput()
	agent.NodeUID, agent.CapturedAt = input.NodeUID, input.Now
	input.AgentPressure = &agent
	input.Current.Stats.Memory.PSI = &nodecontext.PSI{Some: nodecontext.PSIData{Avg10: 12}}
	a, err := Analyse(input)
	if err != nil {
		t.Fatal(err)
	}
	memory := pressureFor(t, a, MemoryResource)
	if memory == nil || memory.Source != nodecontext.Source || memory.Severity != Warning || memory.SomeAvg10 != 12 || *memory.FullAvg10 != 0 {
		t.Fatalf("memory with the kubelet reporting PSI = %+v", memory)
	}
	want := []string{"kubernetes-no-memory-pressure/normal/kubernetes-status", "node-cpu-some-stall-10s/warning/cgroup", "node-io-some-stall-10s/warning/cgroup", "node-some-stall-10s/warning/" + string(nodecontext.Source)}
	if got := signalCodes(a); !slices.Equal(got, want) {
		t.Fatalf("signals %v, want %v", got, want)
	}
	if a.Severity != Warning || pressureFor(t, a, CPUResource) == nil || pressureFor(t, a, IOResource).Source != capability.Cgroup {
		t.Fatalf("severity %s, pressure %+v", a.Severity, a.Pressure)
	}

	input.Current.Stats.Memory.PSI = nil
	a, err = Analyse(input)
	if err != nil {
		t.Fatal(err)
	}
	if memory := pressureFor(t, a, MemoryResource); memory == nil || memory.Source != capability.Cgroup || memory.Severity != Critical || a.Severity != Critical {
		t.Fatalf("memory with no kubelet PSI = %+v, severity %s", memory, a.Severity)
	}

	// With no node context at all the agent's reading answers, at medium
	// confidence, and the document still says the kubelet source is missing.
	a, err = Analyse(agentOnlyInput(AgentPressure{Memory: reading(15, 0, 0)}))
	if err != nil {
		t.Fatal(err)
	}
	if a.Severity != Warning || a.Confidence != Medium || !slices.Contains(a.Caveats, SourceMissing) || slices.Contains(a.Caveats, NoPressureEvidence) {
		t.Fatalf("agent only: severity %s, confidence %s, caveats %v", a.Severity, a.Confidence, a.Caveats)
	}
}

// A reading that is stale, from another Node instance, not read or not a
// percentage is never used.
func TestAgentPressureThatCannotBeTrustedIsIgnored(t *testing.T) {
	hot := AgentPressure{Memory: reading(90, 90, 90), CPU: reading(90, 0, 0), IO: reading(90, 90, 90)}
	for name, test := range map[string]struct {
		edit   func(*Input)
		caveat Caveat
	}{
		"stale":            {func(i *Input) { i.AgentPressure.CapturedAt = i.Now.Add(-CgroupStaleAfter - time.Second) }, AgentStale},
		"from the future":  {func(i *Input) { i.AgentPressure.CapturedAt = i.Now.Add(time.Minute) }, AgentStale},
		"another instance": {func(i *Input) { i.AgentPressure.NodeUID = "uid-b" }, IdentityMismatch},
		"not read":         {func(i *Input) { i.AgentPressure = &AgentPressure{NodeUID: i.NodeUID, CapturedAt: i.Now} }, NoPressureEvidence},
		"none sent":        {func(i *Input) { i.AgentPressure = nil }, NoPressureEvidence},
		"not a percentage": {func(i *Input) {
			for _, r := range []*PressureReading{&i.AgentPressure.Memory, &i.AgentPressure.CPU, &i.AgentPressure.IO} {
				r.SomeAvg10 = math.NaN()
			}
		}, NoPressureEvidence},
		"over 100": {func(i *Input) {
			for _, r := range []*PressureReading{&i.AgentPressure.Memory, &i.AgentPressure.CPU, &i.AgentPressure.IO} {
				r.FullAvg60 = 100.5
			}
		}, NoPressureEvidence},
	} {
		input := agentOnlyInput(hot)
		test.edit(&input)
		a, err := Analyse(input)
		if err != nil {
			t.Fatal(name, err)
		}
		if len(a.Pressure) != 0 || len(a.Signals) != 0 || a.Severity != Unknown || a.Confidence != Low || !slices.Contains(a.Caveats, test.caveat) {
			t.Fatalf("%s: pressure %+v, signals %v, severity %s, confidence %s, caveats %v", name, a.Pressure, a.Signals, a.Severity, a.Confidence, a.Caveats)
		}
	}
}

func pod(name string, charge uint64, cpuUsed *uint64, stalls ...*float64) Container {
	for len(stalls) < 5 {
		stalls = append(stalls, nil)
	}
	return Container{ID: "id-" + name, Namespace: "team", PodName: name, PodUID: "uid-" + name, ContainerName: "app", Charge: Charges{Total: charge}, CompositionConsistent: true,
		CPUUsageMicros: cpuUsed, CPUSomeAvg10: stalls[0], MemorySomeAvg10: stalls[1], PSIFullAvg10: stalls[2], IOSomeAvg10: stalls[3], IOFullAvg10: stalls[4]}
}

func names(entry *ResourcePressure) []string {
	result := []string{}
	for _, c := range entry.Contributors {
		result = append(result, c.Name)
	}
	return result
}

// Contributors are ordered by what they used where that is known, and by how
// much they stalled otherwise. Use and stall stay two numbers: the heaviest
// user here is the one that stalls least.
func TestContributorsAreOrderedByUseAndByStallWhereUseIsNotKnown(t *testing.T) {
	everything := AgentPressure{Memory: reading(20, 0, 0), CPU: reading(30, 0, 0), IO: reading(40, 0, 0)}
	input := agentOnlyInput(everything,
		pod("heavy", 600, number(7000), fraction(1), fraction(2), fraction(0), fraction(3), fraction(0)),
		pod("stalled", 100, number(1000), fraction(80), fraction(70), fraction(60), fraction(60), fraction(40)),
		pod("second", 300, number(2000), fraction(5), nil, nil, fraction(50), fraction(45)),
		pod("idle", 0, number(0)),
		pod("unread", 0, nil),
	)
	two := pod("heavy", 0, number(0), fraction(9), fraction(4), fraction(1))
	two.ID, two.ContainerName = "id-heavy-sidecar", "sidecar"
	input.Cgroup.Containers = append(input.Cgroup.Containers, two, Container{ID: "unmapped", Charge: Charges{Total: 5000}, CPUUsageMicros: number(90000), CPUSomeAvg10: fraction(99)})
	a, err := Analyse(input)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(a.Caveats, ContributionIsCorrelation) {
		t.Fatalf("caveats %v", a.Caveats)
	}

	memory := pressureFor(t, a, MemoryResource)
	if got := names(memory); !slices.Equal(got, []string{"heavy", "second", "stalled"}) || memory.OrderedBy != OrderedByUse || memory.UseFormula != memoryUseFormula || memory.Truncated {
		t.Fatalf("memory contributors %v, ordered by %q", got, memory.OrderedBy)
	}
	heavy := memory.Contributors[0]
	if *heavy.UsePercent != 60 || *heavy.StalledSomeAvg10 != 4 || *heavy.StalledFullAvg10 != 1 || heavy.Namespace != "team" || heavy.UID != "uid-heavy" || *memory.CoveredUsePercent != 100 {
		t.Fatalf("heavy for memory = %+v, covered %v", heavy, *memory.CoveredUsePercent)
	}
	if second := memory.Contributors[1]; second.StalledSomeAvg10 != nil || second.StalledFullAvg10 != nil || *second.UsePercent != 30 {
		t.Fatalf("a Pod whose memory pressure was not read = %+v", second)
	}

	cpu := pressureFor(t, a, CPUResource)
	if got := names(cpu); !slices.Equal(got, []string{"heavy", "second", "stalled"}) || cpu.OrderedBy != OrderedByUse || cpu.UseFormula != cpuUseFormula {
		t.Fatalf("CPU contributors %v, ordered by %q, formula %q", got, cpu.OrderedBy, cpu.UseFormula)
	}
	if c := cpu.Contributors[0]; *c.UsePercent != 70 || *c.StalledSomeAvg10 != 9 || c.StalledFullAvg10 != nil {
		t.Fatalf("heavy for CPU = %+v", c)
	}
	if c := cpu.Contributors[2]; *c.UsePercent != 10 || *c.StalledSomeAvg10 != 80 {
		t.Fatalf("stalled for CPU = %+v", c)
	}

	io := pressureFor(t, a, IOResource)
	if got := names(io); !slices.Equal(got, []string{"second", "stalled", "heavy"}) || io.OrderedBy != OrderedByStall || io.UseFormula != "" || io.CoveredUsePercent != nil {
		t.Fatalf("I/O contributors %v, ordered by %q", got, io.OrderedBy)
	}
	if c := io.Contributors[0]; c.UsePercent != nil || *c.StalledFullAvg10 != 45 || *c.StalledSomeAvg10 != 50 {
		t.Fatalf("the most stalled for I/O = %+v", c)
	}

	// With no CPU time known for any Pod, CPU falls back to stall order.
	for index := range input.Cgroup.Containers {
		input.Cgroup.Containers[index].CPUUsageMicros = nil
	}
	a, _ = Analyse(input)
	if cpu := pressureFor(t, a, CPUResource); !slices.Equal(names(cpu), []string{"stalled", "heavy", "second"}) || cpu.OrderedBy != OrderedByStall || cpu.CoveredUsePercent != nil || cpu.Contributors[0].UsePercent != nil {
		t.Fatalf("CPU with no usage known: %v by %q", names(cpu), cpu.OrderedBy)
	}

	// The limit applies to each list, and the covered share says what is left out.
	input.Limit = 1
	a, _ = Analyse(input)
	if memory := pressureFor(t, a, MemoryResource); len(memory.Contributors) != 1 || !memory.Truncated || *memory.CoveredUsePercent != 60 {
		t.Fatalf("limited memory list = %+v", memory)
	}
}

// A reader who may not list every Pod gets the Node's pressure and no names.
// So does anyone when the cgroup frame is missing or belongs to another Node.
func TestPressureContributorsNeedClusterPodAccessAndAUsableFrame(t *testing.T) {
	build := func() Input {
		return agentOnlyInput(AgentPressure{CPU: reading(55, 0, 0)}, pod("busy", 10, number(10), fraction(50)))
	}
	for name, edit := range map[string]func(*Input){
		"node-only reader":      func(i *Input) { i.Access = NodeOnly },
		"frame missing":         func(i *Input) { i.Cgroup.Coverage = Missing },
		"frame of another Node": func(i *Input) { i.Cgroup.NodeUID = "uid-b" },
	} {
		input := build()
		edit(&input)
		a, err := Analyse(input)
		if err != nil {
			t.Fatal(name, err)
		}
		cpu := pressureFor(t, a, CPUResource)
		if cpu == nil || cpu.Severity != Warning || len(cpu.Contributors) != 0 || cpu.CoveredUsePercent != nil || cpu.OrderedBy != "" || slices.Contains(a.Caveats, ContributionIsCorrelation) {
			t.Fatalf("%s: CPU pressure %+v, caveats %v", name, cpu, a.Caveats)
		}
	}
	a, _ := Analyse(build())
	if cpu := pressureFor(t, a, CPUResource); !slices.Equal(names(cpu), []string{"busy"}) {
		t.Fatalf("with access and a frame: %+v", cpu)
	}
	// A partial frame still lists what it mapped; the coverage caveat says so.
	partial := build()
	partial.Cgroup.Coverage = Partial
	a, _ = Analyse(partial)
	if cpu := pressureFor(t, a, CPUResource); !slices.Equal(names(cpu), []string{"busy"}) || !slices.Contains(a.Caveats, AgentPartial) {
		t.Fatalf("partial frame: %+v, caveats %v", cpu, a.Caveats)
	}
}

// For any mix of Pods: shares are each Pod's use over the mapped total, the
// list is in descending order of share, the covered share is their sum, and
// the result does not depend on the order the containers arrived in.
func TestGeneratedContributorsKeepTheirShares(t *testing.T) {
	for seed := int64(0); seed < 200; seed++ {
		random := rand.New(rand.NewSource(seed))
		count := 1 + random.Intn(30)
		containers := make([]Container, 0, count)
		var total uint64
		used := map[string]uint64{}
		for index := range count {
			name := fmt.Sprintf("pod-%d", random.Intn(12))
			cpu := uint64(random.Intn(5000))
			c := pod(name, uint64(random.Intn(1000)), &cpu, fraction(float64(random.Intn(100))))
			c.ID = fmt.Sprintf("id-%d", index)
			containers = append(containers, c)
			total += cpu
			used[name] += cpu
		}
		input := agentOnlyInput(AgentPressure{CPU: reading(10+float64(random.Intn(90)), 0, 0)}, containers...)
		input.Limit = 1 + random.Intn(15)
		a, err := Analyse(input)
		if err != nil {
			t.Fatal(seed, err)
		}
		cpu := pressureFor(t, a, CPUResource)
		covered, previous := 0.0, math.Inf(1)
		for _, c := range cpu.Contributors {
			if c.UsePercent != nil {
				if want := float64(used[c.Name]) / float64(total) * 100; math.Abs(*c.UsePercent-want) > 1e-9 || *c.UsePercent > previous {
					t.Fatalf("seed %d: %s uses %v, want %v, after %v", seed, c.Name, *c.UsePercent, want, previous)
				}
				previous = *c.UsePercent
				covered += *c.UsePercent
			} else {
				previous = 0
			}
		}
		if len(cpu.Contributors) > input.Limit || total > 0 && math.Abs(*cpu.CoveredUsePercent-covered) > 1e-9 || covered > 100+1e-9 {
			t.Fatalf("seed %d: %d rows over limit %d, covered %v against %v", seed, len(cpu.Contributors), input.Limit, cpu.CoveredUsePercent, covered)
		}
		random.Shuffle(len(input.Cgroup.Containers), func(i, j int) {
			input.Cgroup.Containers[i], input.Cgroup.Containers[j] = input.Cgroup.Containers[j], input.Cgroup.Containers[i]
		})
		again, _ := Analyse(input)
		if !slices.Equal(names(pressureFor(t, again, CPUResource)), names(cpu)) {
			t.Fatalf("seed %d: the order of the input changed the list", seed)
		}
	}
}

// The status summary uses the analysis thresholds: CPU never counts a full
// stall, a calm or unread resource is left out, and so is a reading that is
// not a percentage.
func TestSummariseAgentPressure(t *testing.T) {
	got := SummariseAgentPressure(AgentPressure{Memory: reading(0, 12, 0), CPU: reading(5, 50, 50), IO: reading(15, 0, 0)})
	want := []PressureSummary{{Resource: MemoryResource, Severity: Critical}, {Resource: IOResource, Severity: Warning}}
	if !slices.Equal(got, want) {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
	if got := SummariseAgentPressure(AgentPressure{CPU: reading(10, 0, 0)}); !slices.Equal(got, []PressureSummary{{Resource: CPUResource, Severity: Warning}}) {
		t.Fatalf("CPU at the threshold = %+v", got)
	}
	invalid := reading(0, 150, 0)
	unread := PressureReading{SomeAvg10: 90, FullAvg10: 90, FullAvg60: 90}
	if got := SummariseAgentPressure(AgentPressure{Memory: invalid, CPU: unread, IO: reading(1, 0, 0)}); got != nil {
		t.Fatalf("invalid, unread and calm readings gave %+v", got)
	}
}

// --rank cpu orders Pods and workloads by the CPU time they used in the last
// scan interval, and --rank io by how stalled they are on I/O. A Pod whose
// value was not read sorts last, never as zero. Neither needs the Node to be
// under pressure.
func TestRankingsByCPUTimeAndIOStall(t *testing.T) {
	input := agentOnlyInput(AgentPressure{},
		pod("light", 900, number(100), nil, nil, nil, fraction(2), fraction(1)),
		pod("busy", 10, number(6000), fraction(4), nil, nil, fraction(5), fraction(0)),
		pod("blocked", 10, number(500), nil, nil, nil, fraction(20), fraction(15)),
		pod("unread", 10, nil),
		pod("zero", 10, number(0), nil, nil, nil, fraction(0), fraction(0)),
	)
	second := pod("busy", 0, number(1000), fraction(9), nil, nil, fraction(30), fraction(3))
	second.ID, second.ContainerName = "id-busy-sidecar", "sidecar"
	input.Cgroup.Containers = append(input.Cgroup.Containers, second)
	order := func(metric Metric) (*Rankings, []string) {
		t.Helper()
		input.Rank = metric
		a, err := Analyse(input)
		if err != nil || a.Rankings == nil || a.Rankings.Metric != metric {
			t.Fatalf("rank %s: %v, %+v", metric, err, a.Rankings)
		}
		got := []string{}
		for _, row := range a.Rankings.Pods {
			got = append(got, row.Name)
		}
		return a.Rankings, got
	}
	cpu, names := order(CPU)
	if !slices.Equal(names, []string{"busy", "blocked", "light", "zero", "unread"}) || cpu.Formula != "sum(container cpu.stat usage_usec in the last scan interval)" {
		t.Fatalf("rank cpu = %v, formula %q", names, cpu.Formula)
	}
	if busy := cpu.Pods[0]; *busy.CPUUsageMicros != 7000 || *busy.CPUSomeAvg10 != 9 || *busy.IOSomeAvg10 != 30 || *busy.IOFullAvg10 != 3 {
		t.Fatalf("busy = %+v", busy)
	}
	if unread := cpu.Pods[4]; unread.CPUUsageMicros != nil || unread.CPUSomeAvg10 != nil || unread.IOSomeAvg10 != nil || unread.IOFullAvg10 != nil {
		t.Fatalf("a Pod with nothing read = %+v", unread)
	}
	io, names := order(IO)
	if !slices.Equal(names, []string{"blocked", "busy", "light", "zero", "unread"}) || io.Formula != "max(observed container io.pressure full avg10), then some avg10" {
		t.Fatalf("rank io = %v, formula %q", names, io.Formula)
	}
	if len(io.Workloads) != 5 || io.Workloads[0].Name != "blocked" {
		t.Fatalf("workloads by io = %+v", io.Workloads)
	}
	// The memory rankings are unchanged by the new fields.
	if _, names := order(Total); !slices.Equal(names, []string{"light", "blocked", "busy", "unread", "zero"}) {
		t.Fatalf("rank total = %v", names)
	}
	input.Rank = "gpu"
	if _, err := Analyse(input); err == nil {
		t.Fatal("an unknown rank was accepted")
	}
}

// An analysis is built once and may be written for readers at several
// schemas, so the older view must not take the columns from the newer one.
func TestTheOlderViewOfAnAnalysisLeavesTheAnalysisAsItWas(t *testing.T) {
	use, stall := uint64(5_000), 12.5
	analysis := Analysis{
		Pressure: []ResourcePressure{{Resource: CPUResource}},
		Rankings: &Rankings{
			Pods:      []Contributor{{Name: "api", CPUUsageMicros: &use, CPUSomeAvg10: &stall, IOSomeAvg10: &stall, IOFullAvg10: &stall}},
			Workloads: []Contributor{{Name: "api", CPUUsageMicros: &use}},
		},
	}
	older := analysis.WithoutResourcePressure()
	if older.Pressure != nil || older.Rankings.Pods[0].CPUUsageMicros != nil || older.Rankings.Pods[0].IOFullAvg10 != nil || older.Rankings.Workloads[0].CPUUsageMicros != nil {
		t.Fatalf("the older view keeps pressure evidence: %+v", older.Rankings.Pods[0])
	}
	if len(analysis.Pressure) != 1 || analysis.Rankings.Pods[0].CPUUsageMicros != &use || analysis.Rankings.Pods[0].IOFullAvg10 != &stall || analysis.Rankings.Workloads[0].CPUUsageMicros != &use {
		t.Fatal("taking the older view changed the analysis itself")
	}
	if older.Rankings.Pods[0].Name != "api" || (Analysis{}).WithoutResourcePressure().Rankings != nil {
		t.Fatal("the older view lost a contributor, or invented rankings for an analysis that has none")
	}
}
