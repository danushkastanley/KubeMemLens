package cli

import (
	"fmt"

	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
)

// shapeCheck applies rule R2 of the agent output threat model as values are
// copied into a document an agent reads: a name, kind or reason chosen by
// whoever deployed the workload either has the shape such a value must have
// or is written as the empty string. It is never shortened or rewritten,
// because part of a value can still carry an instruction. Text output for
// people is built from the snapshot and still shows the value.
type shapeCheck struct {
	// notShown has one fixed sentence per value left out, naming its field.
	notShown []string
}

func (c *shapeCheck) leaveOut(path, what string, values ...*string) {
	for _, value := range values {
		*value = ""
	}
	c.notShown = append(c.notShown, fmt.Sprintf("%s was not shown because it is not a plain %s", path, what))
}

// name checks a Pod, container, namespace, Node or runtime class name.
func (c *shapeCheck) name(path string, value *string) {
	if *value != "" && !nextcommand.SafeNames(*value) {
		c.leaveOut(path, "Kubernetes name", value)
	}
}

// owner checks a kind and name pair. A name without its kind, or a kind
// without its name, would mislead, so both go when either fails.
func (c *shapeCheck) owner(path string, kind, name *string) {
	if *kind == "" && *name == "" {
		return
	}
	if !nextcommand.SafeKind(*kind) {
		c.leaveOut(path, "Kubernetes kind", kind, name)
		return
	}
	if !nextcommand.SafeNames(*name) {
		c.leaveOut(path, "Kubernetes name", kind, name)
	}
}

// reason checks a termination or state reason: a letter followed by letters
// or digits, at most 64 bytes, as OOMKilled and ContainerCannotRun are.
func (c *shapeCheck) reason(path string, value *string) {
	if *value != "" && !safeReason(*value) {
		c.leaveOut(path, "reason", value)
	}
}

func safeReason(value string) bool {
	if len(value) > 64 {
		return false
	}
	for index := range len(value) {
		char := value[index]
		letter := (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
		if !letter && (index == 0 || char < '0' || char > '9') {
			return false
		}
	}
	return true
}

func (c *shapeCheck) target(target *explanationTarget, kindIsOurs bool) {
	if kindIsOurs {
		c.name("target.name", &target.Name)
	} else {
		c.owner("target", &target.Kind, &target.Name)
	}
	c.name("target.namespace", &target.Namespace)
}

// checkExplanationShapes leaves out every tenant-chosen value in an
// explanation that fails its shape and says so in the finding's caveats.
// The target's kind is ours for a Pod ("Pod") and the workload's own
// otherwise.
func checkExplanationShapes(document *explanationDocument, podTarget bool) {
	var check shapeCheck
	check.target(&document.Target, podTarget)
	if kubernetes := document.Kubernetes; kubernetes != nil {
		check.name("kubernetes.node", &kubernetes.Node)
		check.owner("kubernetes.workload", &kubernetes.WorkloadKind, &kubernetes.WorkloadName)
		check.name("kubernetes.runtimeClassName", &kubernetes.RuntimeClassName)
		check.reason("kubernetes.lastTerminationReason", &kubernetes.LastTerminationReason)
	}
	for index := range document.Containers {
		check.name(fmt.Sprintf("containers[%d].name", index), &document.Containers[index].Name)
	}
	for index := range document.Replicas {
		replica := &document.Replicas[index]
		check.name(fmt.Sprintf("replicas[%d].podName", index), &replica.PodName)
		check.name(fmt.Sprintf("replicas[%d].node", index), &replica.Node)
		for container := range replica.MemoryQoS {
			check.name(fmt.Sprintf("replicas[%d].memoryQoS[%d].containerName", index, container), &replica.MemoryQoS[container].ContainerName)
		}
	}
	document.Finding.Caveats = append(document.Finding.Caveats, check.notShown...)
}
