package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"
)

// podStatusMaxBytes bounds one Pod object read from the Kubernetes API.
// etcd refuses objects much above 1.5 MiB, so a larger answer is not a Pod.
const podStatusMaxBytes = 2 << 20

// ContainerStartReader reads when a Pod's running containers started, from
// the Pod's own status in the Kubernetes API, with the caller's access.
type ContainerStartReader interface {
	ContainerStartTimes(ctx context.Context, namespace, podName string) (PodContainerStarts, error)
}

// PodContainerStarts is the start time of each running container of one Pod.
// UID identifies the Pod instance the times belong to: a Pod of the same name
// can be a replacement.
type PodContainerStarts struct {
	UID       string
	StartedAt map[string]time.Time
}

var _ ContainerStartReader = (*KubernetesAPIClient)(nil)

// ContainerStartTimes reads one Pod from the core API. It is the only read
// this client makes outside the KubeMemLens API group; the evidence does not
// carry a running container's start time (ADR 0043).
func (c *KubernetesAPIClient) ContainerStartTimes(ctx context.Context, namespace, podName string) (PodContainerStarts, error) {
	const operation = "read Pod status"
	if len(validation.IsDNS1123Label(namespace)) != 0 || len(validation.IsDNS1123Subdomain(podName)) != 0 {
		return PodContainerStarts{}, fmt.Errorf("%s: invalid namespace or Pod name", operation)
	}
	if c.scope.Namespace != "" && c.scope.Namespace != namespace {
		return PodContainerStarts{}, fmt.Errorf("%s: namespace is outside the read scope", operation)
	}
	endpoint := c.coreURL + "/namespaces/" + url.PathEscape(namespace) + "/pods/" + url.PathEscape(podName)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return PodContainerStarts{}, readTransportError(operation, err)
	}
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return PodContainerStarts{}, readTransportError(operation, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return PodContainerStarts{}, readStatusError(operation, response.StatusCode)
	}
	// A Pod larger than the bound is cut short and fails to decode.
	limited := io.LimitReader(response.Body, podStatusMaxBytes)
	type statuses []struct {
		Name  string `json:"name"`
		State struct {
			Running *struct {
				StartedAt time.Time `json:"startedAt"`
			} `json:"running"`
		} `json:"state"`
	}
	var pod struct {
		Metadata struct {
			UID string `json:"uid"`
		} `json:"metadata"`
		Status struct {
			ContainerStatuses     statuses `json:"containerStatuses"`
			InitContainerStatuses statuses `json:"initContainerStatuses"`
		} `json:"status"`
	}
	if err := json.NewDecoder(limited).Decode(&pod); err != nil {
		return PodContainerStarts{}, readDecodeError(operation, err)
	}
	starts := PodContainerStarts{UID: pod.Metadata.UID, StartedAt: map[string]time.Time{}}
	// A sidecar is an init container that keeps running, so both lists count.
	for _, list := range []statuses{pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses} {
		for _, status := range list {
			if status.State.Running != nil && !status.State.Running.StartedAt.IsZero() && len(status.Name) <= 253 {
				starts.StartedAt[status.Name] = status.State.Running.StartedAt.UTC()
			}
		}
	}
	return starts, nil
}
