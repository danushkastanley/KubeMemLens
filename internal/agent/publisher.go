package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/buildinfo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

type SnapshotPublisher struct {
	client  *http.Client
	baseURL *url.URL
	retry   retryPolicy

	mu            sync.Mutex
	epoch         string
	sequence      uint64
	schemaVersion int
	replay        historyReplay
}

// ReplayHistoryFrom makes the publisher send the buffer's Pod history to each
// new collector generation, a page beside each snapshot.
func (p *SnapshotPublisher) ReplayHistoryFrom(buffer *HistoryBuffer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replay.source = buffer
}

// ReplayRemovedFrom makes the publisher also send the buffer's removed-
// container records to each new collector generation.
func (p *SnapshotPublisher) ReplayRemovedFrom(buffer *RemovedBuffer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replay.removed = buffer
}

// ReplayedRemovals is how many removed-container records collectors have
// accepted a post for.
func (p *SnapshotPublisher) ReplayedRemovals() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.replay.removals
}

// ReplayedSeries is how many Pod series collectors have accepted a post for.
func (p *SnapshotPublisher) ReplayedSeries() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.replay.series
}

func NewSnapshotPublisher(config *rest.Config) (*SnapshotPublisher, error) {
	if config == nil {
		return nil, fmt.Errorf("Kubernetes config is required")
	}
	clientConfig := rest.CopyConfig(config)
	clientConfig.DisableCompression = true
	client, err := rest.HTTPClientFor(clientConfig)
	if err != nil {
		return nil, fmt.Errorf("create authenticated ingestion client: %w", err)
	}
	return newSnapshotPublisher(client, config.Host)
}

func newSnapshotPublisher(client *http.Client, rawBaseURL string) (*SnapshotPublisher, error) {
	if client == nil {
		return nil, fmt.Errorf("authenticated HTTP client is required")
	}
	baseURL, err := url.Parse(strings.TrimRight(rawBaseURL, "/"))
	if err != nil || baseURL.Scheme == "" || baseURL.Host == "" {
		return nil, fmt.Errorf("Kubernetes API URL is invalid")
	}
	return &SnapshotPublisher{client: client, baseURL: baseURL, retry: defaultRetryPolicy(), schemaVersion: api.LegacySchemaVersion}, nil
}

func (p *SnapshotPublisher) Publish(ctx context.Context, nodeUID string, snapshot api.AgentSnapshot) error {
	if strings.TrimSpace(nodeUID) == "" {
		return fmt.Errorf("authenticated ingestion requires the Kubernetes node UID")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.epoch == "" {
		if err := p.refreshEpoch(ctx); err != nil {
			return err
		}
		p.replay.start()
	}
	if p.sequence == math.MaxUint64 {
		return fmt.Errorf("authenticated ingestion sequence is exhausted")
	}
	p.sequence++
	request := api.NodeSnapshotRequest{
		TypeMeta: metav1.TypeMeta{APIVersion: api.MemoryAPIGroup + "/" + api.MemoryAPIVersion, Kind: "NodeSnapshot"},
		NodeUID:  nodeUID,
		Epoch:    p.epoch,
		Sequence: p.sequence,
		Snapshot: snapshot,
		Replay:   p.replay.page(p.schemaVersion, snapshot.CapturedAt),
	}
	response, apiErr, err := p.postWithRetry(ctx, request)
	if err != nil {
		return err
	}
	if p.needsEpochRefresh(apiErr) {
		previousEpoch, previousSchema := p.epoch, p.schemaVersion
		if err := p.refreshEpoch(ctx); err != nil {
			return err
		}
		// A rolled-back strict decoder can reject schema 2 before inspecting
		// the epoch. Retry only when negotiation confirms a changed contract.
		if p.epoch != previousEpoch || p.schemaVersion != previousSchema {
			if p.epoch != previousEpoch {
				// A new generation: its replay starts on the post after this.
				p.replay.start()
				request.Replay = nil
			}
			request.Epoch = p.epoch
			response, apiErr, err = p.postWithRetry(ctx, request)
		}
	}
	if err != nil {
		return err
	}
	if apiErr != nil {
		// A replay is best effort. If the collector refuses a post that
		// carried a page, the page is not tried again: it must not cost the
		// node more than this one snapshot. A collector that is only
		// unavailable has refused nothing, and gets the page again.
		if request.Replay != nil && !transientHTTPFailure(apiErr.Status, nil) {
			p.replay.active = false
		}
		return fmt.Errorf("authenticated ingestion rejected request: code=%s status=%d", apiErr.Code, apiErr.Status)
	}
	if !response.Accepted || response.APIVersion != api.MemoryAPIGroup+"/"+api.MemoryAPIVersion || response.Kind != "NodeSnapshotResult" {
		return fmt.Errorf("authenticated ingestion returned an invalid success response")
	}
	p.replay.accepted(snapshot.CapturedAt, request.Replay)
	return nil
}

func (p *SnapshotPublisher) needsEpochRefresh(apiErr *responseError) bool {
	if apiErr == nil {
		return false
	}
	return apiErr.Code == "epoch_mismatch" ||
		(apiErr.Code == "invalid_json" && p.schemaVersion > api.LegacySchemaVersion)
}

func (p *SnapshotPublisher) refreshEpoch(ctx context.Context) error {
	for attempt := 1; ; attempt++ {
		var epoch api.IngestionEpoch
		status, err := p.requestJSON(ctx, http.MethodGet, ingestionPath("ingestionepochs/current"), nil, &epoch)
		if err == nil && status >= 200 && status <= 299 {
			if epoch.APIVersion != api.MemoryAPIGroup+"/"+api.MemoryAPIVersion || epoch.Kind != "IngestionEpoch" || epoch.ObjectMeta.Name != "current" || epoch.Epoch == "" {
				return fmt.Errorf("get ingestion epoch: response is invalid")
			}
			if !api.SupportedSnapshotSchema(epoch.SchemaVersion) {
				return fmt.Errorf("get ingestion epoch: unsupported snapshot schema %d", epoch.SchemaVersion)
			}
			p.epoch = epoch.Epoch
			p.schemaVersion = epoch.SchemaVersion
			if epoch.LastSequence > p.sequence {
				p.sequence = epoch.LastSequence
			}
			return nil
		}
		if ctx.Err() != nil {
			return fmt.Errorf("get ingestion epoch: %w", ctx.Err())
		}
		if !transientHTTPFailure(status, err) || !p.retry.canRetry(attempt) {
			if err != nil {
				return fmt.Errorf("get ingestion epoch: %w", err)
			}
			return fmt.Errorf("get ingestion epoch: status=%d", status)
		}
		if err := p.retry.waitBeforeRetry(ctx, attempt); err != nil {
			return fmt.Errorf("get ingestion epoch: %w", err)
		}
	}
}

type responseError struct {
	Status int
	Code   string
}

func (p *SnapshotPublisher) postWithRetry(ctx context.Context, request api.NodeSnapshotRequest) (api.NodeSnapshotResponse, *responseError, error) {
	for attempt := 1; ; attempt++ {
		response, apiErr, err := p.post(ctx, request)
		status := 0
		if apiErr != nil {
			status = apiErr.Status
		}
		if ctx.Err() != nil {
			return response, apiErr, ctx.Err()
		}
		if !transientHTTPFailure(status, err) || !p.retry.canRetry(attempt) {
			return response, apiErr, err
		}
		if err := p.retry.waitBeforeRetry(ctx, attempt); err != nil {
			return response, apiErr, err
		}
	}
}

func (p *SnapshotPublisher) post(ctx context.Context, request api.NodeSnapshotRequest) (api.NodeSnapshotResponse, *responseError, error) {
	var response api.NodeSnapshotResponse
	if request.Snapshot.NodeContext != nil && p.schemaVersion < 3 {
		return response, nil, fmt.Errorf("Node-context ingestion requires collector snapshot schema 3")
	}
	request.Snapshot = api.AgentSnapshotForSchema(request.Snapshot, p.schemaVersion)
	status, body, err := p.doJSON(ctx, http.MethodPost, ingestionPath("nodesnapshots"), request)
	if err != nil {
		return response, nil, fmt.Errorf("post authenticated snapshot: %w", err)
	}
	if status >= 200 && status <= 299 {
		if err := json.Unmarshal(body, &response); err != nil {
			return response, nil, fmt.Errorf("decode authenticated snapshot response: %w", err)
		}
		return response, nil, nil
	}
	var apiError metav1.Status
	if err := json.Unmarshal(body, &apiError); err != nil || apiError.Reason == "" {
		return response, &responseError{Status: status, Code: "unknown"}, nil
	}
	return response, &responseError{Status: status, Code: string(apiError.Reason)}, nil
}

func (p *SnapshotPublisher) requestJSON(ctx context.Context, method, path string, requestBody any, response any) (int, error) {
	status, body, err := p.doJSON(ctx, method, path, requestBody)
	if err != nil {
		return 0, err
	}
	if status >= 200 && status <= 299 {
		if err := json.Unmarshal(body, response); err != nil {
			return status, fmt.Errorf("decode response: %w", err)
		}
	}
	return status, nil
}

func (p *SnapshotPublisher) doJSON(ctx context.Context, method, path string, requestBody any) (int, []byte, error) {
	var body io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return 0, nil, fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}
	endpoint := p.baseURL.ResolveReference(&url.URL{Path: path})
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return 0, nil, fmt.Errorf("create request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set(api.SnapshotSchemaHeader, fmt.Sprint(api.CurrentSnapshotSchemaVersion))
	request.Header.Set("User-Agent", "kube-memlens-agent/"+buildinfo.Version)
	if requestBody != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := p.client.Do(request)
	if err != nil {
		return 0, nil, &requestTransportError{err: err}
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
	if err != nil {
		return 0, nil, &requestTransportError{err: fmt.Errorf("read response: %w", err)}
	}
	if len(responseBody) > 64<<10 {
		return 0, nil, fmt.Errorf("response exceeds 65536 bytes")
	}
	return response.StatusCode, responseBody, nil
}

func ingestionPath(resource string) string {
	return "/apis/" + api.MemoryAPIGroup + "/" + api.MemoryAPIVersion + "/" + resource
}
