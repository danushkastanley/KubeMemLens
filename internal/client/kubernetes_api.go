package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/aggregate"
	"github.com/danushkastanley/kube-memlens/internal/api"
	"k8s.io/client-go/rest"
)

const (
	aggregatedPageSize = 500
	// The smallest page a list falls back to when the collector cannot fit a
	// larger one in a response (ADR 0035, section 2).
	aggregatedMinPageSize     = 25
	aggregatedMaxItems        = 100_000
	aggregatedMaxResponseSize = 16 << 20
)

type KubernetesAPIClient struct {
	baseURL string
	// coreURL is the Kubernetes core API, used only for a Pod's own status.
	coreURL     string
	httpClient  *http.Client
	scope       ReadScope
	traceConfig *rest.Config
	incidentTLS bool
}

var _ SnapshotReader = (*KubernetesAPIClient)(nil)
var _ CurrentSnapshotReader = (*KubernetesAPIClient)(nil)
var _ CurrentSummaryReader = (*KubernetesAPIClient)(nil)
var _ PodReader = (*KubernetesAPIClient)(nil)
var _ MetricsReader = (*KubernetesAPIClient)(nil)

func NewKubernetesAPIClient(config *rest.Config, scope ReadScope, timeout time.Duration) (*KubernetesAPIClient, error) {
	if config == nil {
		return nil, fmt.Errorf("Kubernetes rest config is required")
	}
	if strings.TrimSpace(config.Host) == "" {
		return nil, fmt.Errorf("Kubernetes API host is required")
	}
	if err := scope.validate(); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	copied := rest.CopyConfig(config)
	copied.Timeout = timeout
	httpClient, err := rest.HTTPClientFor(copied)
	if err != nil {
		return nil, fmt.Errorf("create Kubernetes API transport: %w", err)
	}
	baseURL := strings.TrimRight(copied.Host, "/") + "/apis/" + api.MemoryAPIGroup + "/" + api.MemoryAPIVersion
	return &KubernetesAPIClient{baseURL: baseURL, coreURL: strings.TrimRight(copied.Host, "/") + "/api/v1", httpClient: httpClient, scope: scope, traceConfig: freezeTraceConfig(copied), incidentTLS: verifiedIncidentTLS(copied)}, nil
}

func (c *KubernetesAPIClient) Health(ctx context.Context) error {
	return c.get(ctx, "discover KubeMemLens API", "", nil)
}

func (c *KubernetesAPIClient) Containers(ctx context.Context) ([]api.ContainerSnapshot, error) {
	containers, _, err := c.containerRecords(ctx)
	return containers, err
}

// containerRecord is one record of a container page: a measured container, or
// at schema 9 a container that is not running. Both count towards the page,
// so a page of not-running containers alone is not an empty page.
type containerRecord struct {
	container  *api.ContainerSnapshot
	notRunning *api.NotRunningContainer
}

func (c *KubernetesAPIClient) containerRecords(ctx context.Context) ([]api.ContainerSnapshot, []api.NotRunningContainer, error) {
	path, err := c.scope.resourcePath("containers")
	if err != nil {
		return nil, nil, err
	}
	records, err := loadAggregatedPages(ctx, c, "list containers", path,
		func() *api.ContainerMemoryList { return &api.ContainerMemoryList{} },
		func(list *api.ContainerMemoryList) ([]containerRecord, string) {
			page := make([]containerRecord, 0, len(list.Items)+len(list.NotRunning))
			for index := range list.Items {
				page = append(page, containerRecord{container: &list.Items[index].Snapshot})
			}
			for index := range list.NotRunning {
				page = append(page, containerRecord{notRunning: &list.NotRunning[index]})
			}
			return page, list.Continue
		})
	if err != nil {
		return nil, nil, err
	}
	containers := make([]api.ContainerSnapshot, 0, len(records))
	var notRunning []api.NotRunningContainer
	for _, record := range records {
		if record.notRunning != nil {
			notRunning = append(notRunning, *record.notRunning)
			continue
		}
		containers = append(containers, *record.container)
	}
	return containers, notRunning, nil
}

func (c *KubernetesAPIClient) Pods(ctx context.Context) ([]api.PodSnapshot, error) {
	return c.loadPods(ctx, nil)
}

func (c *KubernetesAPIClient) PodSummaries(ctx context.Context) ([]api.PodSnapshot, error) {
	return c.loadPods(ctx, url.Values{"summary": {"true"}})
}

func (c *KubernetesAPIClient) loadPods(ctx context.Context, query url.Values) ([]api.PodSnapshot, error) {
	path, err := c.scope.resourcePath("pods")
	if err != nil {
		return nil, err
	}
	items, err := loadAggregatedPagesWithQuery(ctx, c, "list pods", path, query,
		func() *api.PodMemoryList { return &api.PodMemoryList{} },
		func(list *api.PodMemoryList) ([]api.PodMemory, string) { return list.Items, list.Continue })
	if err != nil {
		return nil, err
	}
	snapshots := make([]api.PodSnapshot, len(items))
	for index := range items {
		snapshots[index] = items[index].Snapshot
	}
	return snapshots, nil
}

func (c *KubernetesAPIClient) Pod(ctx context.Context, namespace, podName string) (api.PodSnapshot, error) {
	path, err := c.namespacedObjectPath(namespace, "pods", podName)
	if err != nil {
		return api.PodSnapshot{}, err
	}
	var pod api.PodMemory
	if err := c.get(ctx, "get Pod", path, &pod); err != nil {
		return api.PodSnapshot{}, err
	}
	return pod.Snapshot, nil
}

func (c *KubernetesAPIClient) Namespaces(ctx context.Context) ([]api.NamespaceSnapshot, error) {
	pods, err := c.Pods(ctx)
	if err != nil {
		return nil, err
	}
	return aggregate.Namespaces(pods), nil
}

func (c *KubernetesAPIClient) Nodes(ctx context.Context) ([]api.NodeSnapshotStatus, error) {
	items, err := loadAggregatedPages(ctx, c, "list nodes", "/nodes",
		func() *api.NodeMemoryList { return &api.NodeMemoryList{} },
		func(list *api.NodeMemoryList) ([]api.NodeMemory, string) { return list.Items, list.Continue })
	if err != nil {
		return nil, err
	}
	snapshots := make([]api.NodeSnapshotStatus, len(items))
	for index := range items {
		snapshots[index] = items[index].Snapshot
	}
	return snapshots, nil
}

func (c *KubernetesAPIClient) Workloads(ctx context.Context) ([]api.WorkloadSnapshot, error) {
	path, err := c.scope.resourcePath("workloads")
	if err != nil {
		return nil, err
	}
	items, err := loadAggregatedPages(ctx, c, "list workloads", path,
		func() *api.WorkloadMemoryList { return &api.WorkloadMemoryList{} },
		func(list *api.WorkloadMemoryList) ([]api.WorkloadMemory, string) { return list.Items, list.Continue })
	if err != nil {
		return nil, err
	}
	snapshots := make([]api.WorkloadSnapshot, len(items))
	for index := range items {
		snapshots[index] = items[index].Snapshot
	}
	return snapshots, nil
}

func (c *KubernetesAPIClient) PodHistory(ctx context.Context, namespace, podName string) ([]api.PodHistory, error) {
	path, err := c.namespacedObjectPath(namespace, "pods", podName)
	if err != nil {
		return nil, err
	}
	path += "/history"
	var history api.PodMemoryHistory
	if err := c.get(ctx, "get Pod history", path, &history); err != nil {
		return nil, err
	}
	return history.Series, nil
}

func (c *KubernetesAPIClient) namespacedObjectPath(namespace, resource, name string) (string, error) {
	scope, err := NamespaceScope(namespace)
	if err != nil {
		return "", err
	}
	if !c.scope.allowsNamespace(scope.Namespace) {
		return "", &ReadError{Kind: ReadErrorForbidden, Operation: "build scoped request"}
	}
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, "/") {
		return "", fmt.Errorf("resource name is required")
	}
	return "/namespaces/" + scope.Namespace + "/" + resource + "/" + url.PathEscape(name), nil
}

func (c *KubernetesAPIClient) DebugStore(ctx context.Context) (api.DebugStore, error) {
	var status api.ClusterStatus
	if err := c.get(ctx, "get cluster status", "/clusterstatus/current", &status); err != nil {
		return api.DebugStore{}, err
	}
	return status.Store, nil
}

func (c *KubernetesAPIClient) CurrentSnapshot(ctx context.Context) (CurrentSnapshot, error) {
	containers, notRunning, err := c.containerRecords(ctx)
	if err != nil {
		return CurrentSnapshot{}, err
	}
	return currentSnapshot(containers, notRunning), nil
}

func (c *KubernetesAPIClient) CurrentSummary(ctx context.Context) (CurrentSummary, error) {
	pods, err := c.PodSummaries(ctx)
	if err != nil {
		return CurrentSummary{}, err
	}
	return CurrentSummary{
		Namespaces: aggregate.Namespaces(pods),
		Workloads:  aggregate.Workloads(pods),
		Pods:       pods,
	}, nil
}

func (c *KubernetesAPIClient) Metrics(ctx context.Context) (api.Metrics, error) {
	var result api.Metrics
	if err := c.get(ctx, "get metrics", "/metrics/current", &result); err != nil {
		return api.Metrics{}, err
	}
	return result, nil
}

func (c *KubernetesAPIClient) get(ctx context.Context, operation, path string, out any) error {
	return c.getBounded(ctx, operation, path, out, aggregatedMaxResponseSize)
}

func (c *KubernetesAPIClient) getBounded(ctx context.Context, operation, path string, out any, maximum int64) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return readTransportError(operation, err)
	}
	request.Header.Set(api.SnapshotSchemaHeader, fmt.Sprint(api.ReaderSnapshotSchemaVersion))
	response, err := c.httpClient.Do(request)
	if err != nil {
		return readTransportError(operation, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return c.notFoundError(ctx, operation, path)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return readStatusError(operation, response.StatusCode)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return nil
	}
	if response.ContentLength > maximum {
		return readDecodeError(operation, fmt.Errorf("response exceeds byte limit"))
	}
	limited := &io.LimitedReader{R: response.Body, N: maximum + 1}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return readDecodeError(operation, err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return readDecodeError(operation, fmt.Errorf("unexpected trailing JSON"))
	}
	if limited.N == 0 {
		return readDecodeError(operation, fmt.Errorf("response exceeds byte limit"))
	}
	neutraliseText(out)
	return nil
}

func loadAggregatedPages[Item any, List any](
	ctx context.Context,
	client *KubernetesAPIClient,
	operation string,
	basePath string,
	newList func() *List,
	page func(*List) ([]Item, string),
) ([]Item, error) {
	return loadAggregatedPagesWithQuery(ctx, client, operation, basePath, nil, newList, page)
}

func loadAggregatedPagesWithQuery[Item any, List any](
	ctx context.Context,
	client *KubernetesAPIClient,
	operation string,
	basePath string,
	baseQuery url.Values,
	newList func() *List,
	page func(*List) ([]Item, string),
) ([]Item, error) {
	items := make([]Item, 0, aggregatedPageSize)
	continuation := ""
	seen := map[string]struct{}{}
	pageSize := aggregatedPageSize
	for {
		query := url.Values{}
		for key, values := range baseQuery {
			for _, value := range values {
				query.Add(key, value)
			}
		}
		query.Set("limit", fmt.Sprint(pageSize))
		if continuation != "" {
			query.Set("continue", continuation)
		}
		path := basePath + "?" + query.Encode()
		list := newList()
		if err := client.get(ctx, operation, path, list); err != nil {
			if !IsResponseTooLarge(err) || pageSize == aggregatedMinPageSize {
				return nil, err
			}
			// The continuation token is a position in the list, not a page,
			// so the same position can be read again in a smaller page.
			pageSize = max(pageSize/2, aggregatedMinPageSize)
			continue
		}
		// One oversized page must not hold the rest of a long list at the
		// smallest size, so the size grows back as pages succeed.
		pageSize = min(pageSize*2, aggregatedPageSize)
		pageItems, next := page(list)
		if len(items)+len(pageItems) > aggregatedMaxItems {
			return nil, readDecodeError(operation, fmt.Errorf("response exceeds %d items", aggregatedMaxItems))
		}
		items = append(items, pageItems...)
		if next == "" {
			return items, nil
		}
		if len(pageItems) == 0 {
			return nil, readDecodeError(operation, fmt.Errorf("empty page has a continuation token"))
		}
		if _, duplicate := seen[next]; duplicate {
			return nil, readDecodeError(operation, fmt.Errorf("repeated continuation token"))
		}
		seen[next] = struct{}{}
		continuation = next
	}
}
