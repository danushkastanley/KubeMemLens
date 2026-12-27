package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/cgroup"
	"github.com/danushkastanley/kube-memlens/internal/kube"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

type Scanner struct {
	CgroupRoot          string
	NodeName            string
	Kube                bool
	infrastructurePaths map[string]struct{}
}

type ScanResult struct {
	Snapshot              api.AgentSnapshot
	ContainersFound       int
	Mapped                int
	Unmapped              int
	InfrastructureCgroups int
	TotalMemory           model.MemoryBreakdown
	RootFallback          bool
	WalkError             error
}

func (s Scanner) ScanOnce(name string) (model.MemoryBreakdown, error) {
	if s.CgroupRoot == "" {
		return model.MemoryBreakdown{}, fmt.Errorf("cgroup root is required")
	}

	if !LooksLikeCgroupDir(s.CgroupRoot) {
		return model.MemoryBreakdown{}, fmt.Errorf("%s does not look like a cgroup v2 memory directory", s.CgroupRoot)
	}

	return cgroup.ParseDirectory(name, s.CgroupRoot)
}

func (s *Scanner) Scan(ctx context.Context, idx kube.PodIndex) (ScanResult, error) {
	if strings.TrimSpace(s.CgroupRoot) == "" {
		return ScanResult{}, fmt.Errorf("cgroup root is required")
	}

	// A cancelled scan must not touch the cgroup tree, as the walk already
	// guarantees, now that detection reads the root before it.
	if err := ctx.Err(); err != nil {
		return ScanResult{}, err
	}

	capturedAt := time.Now().UTC()
	// Detected on every scan: the tree is the host's, and a failed check must
	// not stick.
	version, err := cgroup.DetectVersion(s.CgroupRoot)
	if err != nil {
		return ScanResult{}, fmt.Errorf("detect cgroup version: %w", err)
	}
	switch version {
	case cgroup.VersionV1:
		return cgroupV1Scan(s.NodeName, capturedAt, idx), nil
	case cgroup.VersionUnknown:
		return ScanResult{}, fmt.Errorf("%s is neither a cgroup v2 nor a cgroup v1 hierarchy", s.CgroupRoot)
	}
	entries, walkErr := (cgroup.Walker{Root: s.CgroupRoot}).WalkContext(ctx)
	if errors.Is(walkErr, context.Canceled) || errors.Is(walkErr, context.DeadlineExceeded) {
		return ScanResult{}, walkErr
	}
	if len(entries) == 0 {
		if walkErr == nil {
			s.infrastructurePaths = nil
		}
		breakdown, err := s.ScanOnce("local")
		if err != nil {
			if walkErr != nil {
				return ScanResult{}, fmt.Errorf("walk cgroups: %w", walkErr)
			}
			return ScanResult{}, err
		}

		return ScanResult{
			Snapshot: api.AgentSnapshot{
				SchemaVersion: api.CurrentSnapshotSchemaVersion,
				NodeName:      s.NodeName,
				CapturedAt:    capturedAt,
				Environment: api.NodeEnvironment{
					CgroupVersion:          cgroup.VersionV2,
					CgroupDriver:           detectCgroupDriver(nil),
					ContainerRuntimes:      []string{"unknown"},
					CgroupReadErrors:       boolCount(walkErr != nil),
					NodeContextAvailable:   idx.NodeContext.Available,
					MemoryPressureStatus:   idx.NodeContext.MemoryPressureStatus,
					MemoryPressureSince:    idx.NodeContext.MemoryPressureSince,
					MemoryAllocatableBytes: idx.NodeContext.MemoryAllocatableBytes,
					MemoryAllocatableKnown: idx.NodeContext.MemoryAllocatableKnown,
				},
			},
			TotalMemory:  breakdown,
			RootFallback: true,
			WalkError:    walkErr,
		}, nil
	}

	type mapping struct {
		ref kube.PodRef
		ok  bool
	}
	type parentMapping struct {
		cgroupPodUID  string
		mappedPodUID  string
		mapped        int
		mappedRunning int
		unmapped      []int
		ambiguous     bool
	}
	mappings := make([]mapping, len(entries))
	parents := map[string]*parentMapping{}
	for i, entry := range entries {
		ref, ok := idx.Lookup(entry.ContainerID)
		mappings[i] = mapping{ref: ref, ok: ok}
		parent := filepath.Dir(entry.RelativePath)
		state := parents[parent]
		if state == nil {
			state = &parentMapping{cgroupPodUID: entry.PodUID}
			parents[parent] = state
		}
		if entry.PodUID == "" || state.cgroupPodUID != entry.PodUID {
			state.ambiguous = true
		}
		if ok {
			if state.mappedPodUID == "" {
				state.mappedPodUID = ref.PodUID
			} else if ref.PodUID == "" || state.mappedPodUID != ref.PodUID {
				state.ambiguous = true
			}
			state.mapped++
			if ref.Running {
				state.mappedRunning++
			}
		} else {
			state.unmapped = append(state.unmapped, i)
		}
	}
	infrastructureCandidates := map[int]struct{}{}
	unambiguousGroups := map[string]struct{}{}
	for parent, state := range parents {
		if !state.ambiguous {
			unambiguousGroups[parent] = struct{}{}
		}
		// A Pod with no mapped container is identified by its cgroup path
		// alone: one that cannot pull its image, or whose containers have all
		// exited, still has a sandbox.
		podUID, podKnown := state.mappedPodUID, false
		if podUID == "" {
			podUID, podKnown = idx.PodUIDs[state.cgroupPodUID]
		}
		expectedRunning := 0
		for _, ref := range idx.ByPodUID[podUID] {
			if ref.Running {
				expectedRunning++
			}
		}
		if !state.ambiguous && (expectedRunning > 0 || podKnown) && state.mappedRunning == expectedRunning &&
			len(state.unmapped) == 1 {
			infrastructureCandidates[state.unmapped[0]] = struct{}{}
		}
	}

	podCgroups := newPodCgroupReader(s.CgroupRoot, unambiguousGroups, idx)
	notRunning := newNotRunningScan()
	snapshots := make([]api.ContainerSnapshot, 0, len(entries))
	memories := make([]model.MemoryBreakdown, 0, len(entries))
	mapped := 0
	unmapped := 0
	infrastructure := 0
	currentInfrastructure := map[string]struct{}{}
	runtimes := map[string]struct{}{}
	for i, entry := range entries {
		select {
		case <-ctx.Done():
			_ = podCgroups.close()
			return ScanResult{}, ctx.Err()
		default:
		}

		memory := entry.Memory
		ref, ok := mappings[i].ref, mappings[i].ok
		if ok {
			mapped++
			notRunning.measuredContainer(entry.ContainerID)
			ref.Context.NodeMemoryPressure = idx.NodeContext.MemoryPressureStatus
			ref.Context.NodeMemoryAllocatable = idx.NodeContext.MemoryAllocatableBytes
			ref.Context.NodeMemoryAllocatableKnown = idx.NodeContext.MemoryAllocatableKnown
			runtimes[chooseString(ref.Runtime, "unknown")] = struct{}{}
			memory.Name = ref.Namespace + "/" + ref.PodName + "/" + ref.ContainerName
			snapshots = append(snapshots, api.ContainerSnapshot{
				Namespace:     ref.Namespace,
				PodName:       ref.PodName,
				PodUID:        ref.PodUID,
				ContainerName: ref.ContainerName,
				ContainerID:   entry.ContainerID,
				NodeName:      chooseString(ref.NodeName, s.NodeName),
				CgroupPath:    entry.RelativePath,
				CapturedAt:    capturedAt,
				Context:       ref.Context,
				Memory:        memory,
				PodCgroup:     podCgroups.forContainer(entry, ref.PodUID),
			})
		} else if _, sandboxCandidate := infrastructureCandidates[i]; sandboxCandidate {
			// CRI Pod sandboxes are charged in a sibling cgroup but are not
			// exposed as Kubernetes containers. Classify only the single
			// unmatched cgroup of a Pod once every container the Pod reports
			// as running has mapped, which includes a known Pod reporting none.
			infrastructure++
			currentInfrastructure[entry.RelativePath] = struct{}{}
			notRunning.sandbox(entry, idx)
			continue
		} else if _, knownInfrastructure := s.infrastructurePaths[entry.RelativePath]; knownInfrastructure {
			// Sandbox cgroups can outlive their mapped siblings while the
			// runtime tears down a deleted Pod. Retain only prior positive
			// classifications so an unrelated unknown cgroup stays visible.
			infrastructure++
			currentInfrastructure[entry.RelativePath] = struct{}{}
			continue
		} else {
			unmapped++
			memory.Name = entry.ContainerID
			snapshots = append(snapshots, api.ContainerSnapshot{
				ContainerID: entry.ContainerID,
				NodeName:    s.NodeName,
				CgroupPath:  entry.RelativePath,
				CapturedAt:  capturedAt,
				Memory:      memory,
			})
		}
		memories = append(memories, memory)
	}
	if walkErr == nil {
		s.infrastructurePaths = currentInfrastructure
	}
	notRunningContainers := notRunning.containers(idx, s.NodeName, capturedAt, podCgroups)
	// A Pod cgroup that cannot be read leaves that Pod's cgroup unknown and is
	// counted as a read error, but it hides no container, so it neither changes
	// the infrastructure classification above nor withholds the snapshot.
	podCgroupErr := podCgroups.close()

	return ScanResult{
		Snapshot: api.AgentSnapshot{
			SchemaVersion: api.CurrentSnapshotSchemaVersion,
			NodeName:      s.NodeName,
			CapturedAt:    capturedAt,
			NodePressure:  cgroup.ReadNodePressureDirectory(s.CgroupRoot),
			Environment: api.NodeEnvironment{
				CgroupVersion:            cgroup.VersionV2,
				CgroupDriver:             detectCgroupDriver(entries),
				ContainerRuntimes:        sortedStrings(runtimes),
				CgroupReadErrors:         boolCount(walkErr != nil || podCgroupErr != nil),
				NodeContextAvailable:     idx.NodeContext.Available,
				MemoryPressureStatus:     idx.NodeContext.MemoryPressureStatus,
				MemoryPressureSince:      idx.NodeContext.MemoryPressureSince,
				MemoryAllocatableBytes:   idx.NodeContext.MemoryAllocatableBytes,
				MemoryAllocatableKnown:   idx.NodeContext.MemoryAllocatableKnown,
				WorkloadContextAvailable: idx.WorkloadContextAvailable,
				WorkloadContextErrors:    idx.WorkloadContextErrors,
			},
			Containers: snapshots,
			NotRunning: notRunningContainers,
		},
		ContainersFound:       len(entries),
		Mapped:                mapped,
		Unmapped:              unmapped,
		InfrastructureCgroups: infrastructure,
		TotalMemory:           model.SumMemory("containers", memories),
		WalkError:             walkErr,
	}, nil
}

func detectCgroupDriver(entries []cgroup.Entry) string {
	for _, entry := range entries {
		if strings.Contains(entry.RelativePath, ".slice") || strings.Contains(entry.RelativePath, ".scope") {
			return "systemd"
		}
	}
	return "cgroupfs"
}

func sortedStrings(values map[string]struct{}) []string {
	if len(values) == 0 {
		return []string{"unknown"}
	}
	items := make([]string, 0, len(values))
	for value := range values {
		items = append(items, value)
	}
	sort.Strings(items)
	return items
}

func boolCount(value bool) int {
	if value {
		return 1
	}
	return 0
}

func PostSnapshot(ctx context.Context, collectorURL string, snapshot api.AgentSnapshot) error {
	if strings.TrimSpace(collectorURL) == "" {
		return fmt.Errorf("collector URL is required")
	}

	payload, err := json.Marshal(api.AgentSnapshotForSchema(snapshot, api.LegacySchemaVersion))
	if err != nil {
		return fmt.Errorf("encode snapshot: %w", err)
	}

	endpoint := strings.TrimRight(collectorURL, "/") + "/api/v1/snapshots"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("create snapshot request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("post snapshot: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("post snapshot: status=%d body=%q", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	return nil
}

func LooksLikeCgroupDir(dir string) bool {
	for _, name := range []string{"memory.current", "memory.stat"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.IsDir() {
			return false
		}
	}

	return true
}

func chooseString(value string, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
