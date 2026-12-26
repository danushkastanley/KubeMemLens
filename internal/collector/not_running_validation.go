package collector

import (
	"fmt"
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// validateNotRunning holds the schema 9 NotRunning list to the rules its
// containers counterpart follows (ADR 0037): the same length and text limits,
// one record per container ID across both lists, this snapshot's Node, the
// same Pod resources and Pod cgroup on every record of a Pod, and both lists
// together within the per-snapshot container limit. A Pod is identified by
// namespace, name and UID, as the containers checks identify it, so an old and
// a new Pod of one name can be reported together while one replaces the other.
func validateNotRunning(snapshot api.AgentSnapshot, opts HandlerOptions) error {
	if len(snapshot.NotRunning) == 0 {
		return nil
	}
	if snapshot.SchemaVersion < api.NotRunningSnapshotSchemaVersion {
		return fmt.Errorf("notRunning requires snapshot schema %d", api.NotRunningSnapshotSchemaVersion)
	}
	if len(snapshot.Containers)+len(snapshot.NotRunning) > opts.MaxContainers {
		return fmt.Errorf("containers and notRunning together exceed maximum of %d", opts.MaxContainers)
	}
	agreement := newPodAgreement()
	containerIDs := make(map[string]struct{}, len(snapshot.Containers)+len(snapshot.NotRunning))
	for _, container := range snapshot.Containers {
		containerIDs[container.ContainerID] = struct{}{}
		if err := agreement.add(container.Namespace, container.PodName, container.PodUID, container.Context.Resources.Pod, container.PodCgroup); err != nil {
			return err
		}
	}
	for i, entry := range snapshot.NotRunning {
		if err := validateNotRunningEntry(entry, snapshot.NodeName); err != nil {
			return fmt.Errorf("notRunning[%d].%w", i, err)
		}
		identity := entry.ContainerID
		if identity == "" {
			// Only an evicted Pod's container may have no ID; it is
			// identified within its Pod by name (ADR 0040).
			identity = "\x00" + entry.PodUID + "\x00" + entry.ContainerName
		}
		if _, exists := containerIDs[identity]; exists {
			return fmt.Errorf("notRunning[%d].containerID is duplicated", i)
		}
		containerIDs[identity] = struct{}{}
		if err := agreement.add(entry.Namespace, entry.PodName, entry.PodUID, entry.Context.Resources.Pod, entry.PodCgroup); err != nil {
			return fmt.Errorf("notRunning[%d]: %w", i, err)
		}
	}
	return nil
}

func validateNotRunningEntry(entry api.NotRunningContainer, nodeName string) error {
	for _, field := range []struct {
		name  string
		value string
		limit int
	}{
		{"namespace", entry.Namespace, 63}, {"podName", entry.PodName, 253}, {"podUID", entry.PodUID, 128},
		{"containerName", entry.ContainerName, 63}, {"containerID", entry.ContainerID, 256},
	} {
		if strings.TrimSpace(field.value) == "" {
			if field.name == "containerID" && field.value == "" && entry.Context.PodDisruption.Evicted {
				continue
			}
			return fmt.Errorf("%s is required", field.name)
		}
		if len(field.value) > field.limit {
			return fmt.Errorf("%s exceeds %d bytes", field.name, field.limit)
		}
	}
	if entry.NodeName != "" && entry.NodeName != nodeName {
		return fmt.Errorf("nodeName does not match snapshot nodeName")
	}
	if err := entry.State.Validate(); err != nil {
		return fmt.Errorf("state: %w", err)
	}
	if err := validateContainerContext(entry.Context); err != nil {
		return fmt.Errorf("context: %w", err)
	}
	if err := entry.PodCgroup.Validate(); err != nil {
		return fmt.Errorf("podCgroup: %w", err)
	}
	return printableFields(notRunningText(entry)...)
}

func notRunningText(entry api.NotRunningContainer) []textField {
	context := entry.Context
	fields := []textField{
		{"namespace", entry.Namespace}, {"podName", entry.PodName}, {"podUID", entry.PodUID},
		{"containerName", entry.ContainerName}, {"containerID", entry.ContainerID}, {"nodeName", entry.NodeName},
		{"state.reason", entry.State.Reason},
		{"context.qosClass", context.QoSClass}, {"context.lastTerminationReason", context.LastTerminationReason},
		{"context.podPhase", context.PodPhase}, {"context.ownerKind", context.OwnerKind}, {"context.ownerName", context.OwnerName},
		{"context.workloadKind", context.WorkloadKind}, {"context.workloadName", context.WorkloadName},
		{"context.nodeMemoryPressure", context.NodeMemoryPressure}, {"context.runtimeClassName", context.RuntimeClassName},
	}
	for key, value := range context.Labels {
		fields = append(fields, textField{"context.labels key", key}, textField{"context.labels value", value})
	}
	return fields
}

// podAgreement checks that every record of one Pod, measured or not, carries
// the same Pod resources and Pod cgroup.
type podAgreement struct {
	resources map[podResourceKey]model.PodMemoryResources
	cgroups   map[podResourceKey]model.PodCgroupMemory
}

func newPodAgreement() *podAgreement {
	return &podAgreement{resources: map[podResourceKey]model.PodMemoryResources{}, cgroups: map[podResourceKey]model.PodCgroupMemory{}}
}

func (a *podAgreement) add(namespace, podName, podUID string, resources model.PodMemoryResources, podCgroup model.PodCgroupMemory) error {
	key := podResourceKey{namespace, podName, podUID}
	if !resources.IsZero() {
		if previous, found := a.resources[key]; found && previous != resources {
			return fmt.Errorf("Pod resource context differs between records of the same Pod")
		}
		a.resources[key] = resources
	}
	if podCgroup != (model.PodCgroupMemory{}) {
		if previous, found := a.cgroups[key]; found && previous != podCgroup {
			return fmt.Errorf("Pod cgroup differs between records of the same Pod")
		}
		a.cgroups[key] = podCgroup
	}
	return nil
}
