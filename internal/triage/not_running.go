package triage

import (
	"fmt"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
)

const (
	nameShape   = "Kubernetes name"
	reasonShape = "reason"
)

func (f *Finding) hide(field, what string) {
	f.hidden = append(f.hidden, hiddenValue{field: field, what: what})
}

// setNotRunning shows the Pod's not-running containers with their state, in
// place of byte counts. A name or reason that fails its shape is left empty
// and a value-not-shown warning names the field (threat model R2).
func (f *Finding) setNotRunning(pod api.PodSnapshot) {
	if len(pod.NotRunning) == 0 {
		return
	}
	f.NotRunning = explain.NotRunningContainers(pod)
	for index := range f.NotRunning {
		item := &f.NotRunning[index]
		if item.Name != "" && !nextcommand.SafeNames(item.Name) {
			item.Name = ""
			f.hide(fmt.Sprintf("notRunning[%d].name", index), nameShape)
		}
		if item.Reason != "" && !nextcommand.SafeReason(item.Reason) {
			item.Reason = ""
			f.hide(fmt.Sprintf("notRunning[%d].reason", index), reasonShape)
		}
		if item.LastTerminationReason != "" && !nextcommand.SafeReason(item.LastTerminationReason) {
			item.LastTerminationReason = ""
			f.hide(fmt.Sprintf("notRunning[%d].lastTerminationReason", index), reasonShape)
		}
	}
}
