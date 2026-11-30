package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

const maxFuzzPagedPods = 2 << 10

// sizedPodPages serves Pods in pages the way the collector does: the
// continuation token is a position in the list, not a page, and a page whose
// Pods weigh more than the budget is refused with 507.
type sizedPodPages struct {
	t       *testing.T
	weights []int
	budget  int
	limits  []int
	refused []bool
}

func (s *sizedPodPages) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	query := request.URL.Query()
	limit, err := strconv.Atoi(query.Get("limit"))
	if err != nil {
		s.t.Fatalf("request limit %q is not a number", query.Get("limit"))
	}
	s.limits = append(s.limits, limit)
	start := 0
	if token := query.Get("continue"); token != "" {
		if start, err = strconv.Atoi(token); err != nil {
			s.t.Fatalf("continuation token %q was not issued by this server", token)
		}
	}
	end := min(start+limit, len(s.weights))
	tooLarge := weight(s.weights[start:end]) > s.budget
	s.refused = append(s.refused, tooLarge)
	if tooLarge {
		recorder.WriteHeader(http.StatusInsufficientStorage)
		return recorder.Result(), nil
	}
	list := api.PodMemoryList{Items: make([]api.PodMemory, 0, end-start)}
	for index := start; index < end; index++ {
		list.Items = append(list.Items, api.PodMemory{Snapshot: api.PodSnapshot{Namespace: "team-a", PodName: strconv.Itoa(index)}})
	}
	if end < len(s.weights) {
		list.Continue = strconv.Itoa(end)
	}
	writeTestJSON(s.t, recorder, list)
	return recorder.Result(), nil
}

func weight(weights []int) int {
	total := 0
	for _, value := range weights {
		total += value
	}
	return total
}

// heaviestMinimumPage is the heaviest page the client can be left asking for
// once it has halved down to the minimum size.
func heaviestMinimumPage(weights []int) int {
	heaviest := 0
	for start := range weights {
		heaviest = max(heaviest, weight(weights[start:min(start+aggregatedMinPageSize, len(weights))]))
	}
	return heaviest
}

// A page the collector cannot fit in one response is read again in smaller
// pages (ADR 0035, section 2). Whatever the Pods weigh, a list read must
// return every Pod once and in order, must not fail while a smaller page
// could still fit, and must fail as "too large" when even the smallest
// page does not. One oversized page must not slow the rest of the list: the
// page size grows back as pages succeed.
func FuzzAggregatedPagesRetrySmallerOnTooLarge(f *testing.F) {
	uniform := func(count int, value byte) []byte {
		data := make([]byte, count)
		for index := range data {
			data[index] = value
		}
		return data
	}
	oneHeavyPod := uniform(700, 0)
	oneHeavyPod[333] = 200
	for _, seed := range []struct {
		data   []byte
		budget uint16
	}{
		{data: nil, budget: 0},
		{data: uniform(60, 0), budget: 40},
		{data: uniform(1200, 0), budget: 130},
		{data: uniform(30, 9), budget: 5},
		{data: oneHeavyPod, budget: 250},
		{data: oneHeavyPod, budget: 100},
	} {
		f.Add(seed.data, seed.budget)
	}

	f.Fuzz(func(t *testing.T, data []byte, rawBudget uint16) {
		if len(data) > maxFuzzPagedPods {
			return
		}
		server := &sizedPodPages{t: t, budget: int(rawBudget), weights: make([]int, len(data))}
		for index, value := range data {
			server.weights[index] = int(value) + 1
		}
		client := &KubernetesAPIClient{baseURL: "http://collector.invalid", httpClient: &http.Client{Transport: server}, scope: AllNamespacesScope()}

		pods, err := client.Pods(context.Background())

		for index, limit := range server.limits {
			if limit < aggregatedMinPageSize || limit > aggregatedPageSize {
				t.Fatalf("page sizes %v: %d is outside %d to %d", server.limits, limit, aggregatedMinPageSize, aggregatedPageSize)
			}
			if index == 0 {
				continue
			}
			previous := server.limits[index-1]
			if server.refused[index-1] && limit >= previous {
				t.Fatalf("page sizes %v: %d follows a refused page of %d and is not smaller", server.limits, limit, previous)
			}
			if !server.refused[index-1] && limit <= previous && previous != aggregatedPageSize {
				t.Fatalf("page sizes %v: %d follows a page of %d that fitted and did not grow back", server.limits, limit, previous)
			}
		}
		if err != nil {
			var readErr *ReadError
			if !errors.As(err, &readErr) || readErr.StatusCode != http.StatusInsufficientStorage {
				t.Fatalf("%d Pods, budget %d: error = %T %v, want the collector's 507", len(data), server.budget, err, err)
			}
			if heaviest := heaviestMinimumPage(server.weights); heaviest <= server.budget {
				t.Fatalf("%d Pods, budget %d: gave up after page sizes %v, but every page of %d Pods fits (heaviest weighs %d)",
					len(data), server.budget, server.limits, aggregatedMinPageSize, heaviest)
			}
			if last := server.limits[len(server.limits)-1]; last != aggregatedMinPageSize {
				t.Fatalf("%d Pods, budget %d: gave up at page size %d after %v, before trying %d", len(data), server.budget, last, server.limits, aggregatedMinPageSize)
			}
			return
		}
		if len(pods) != len(data) {
			t.Fatalf("%d Pods, budget %d: read %d Pods with page sizes %v", len(data), server.budget, len(pods), server.limits)
		}
		for index, pod := range pods {
			if pod.PodName != strconv.Itoa(index) {
				t.Fatalf("%d Pods, budget %d: position %d holds Pod %q; a Pod was skipped, repeated or reordered (page sizes %v)",
					len(data), server.budget, index, pod.PodName, server.limits)
			}
		}
	})
}
