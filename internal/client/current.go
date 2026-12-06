package client

import (
	"context"
	"fmt"
	"net/url"
	"slices"

	"github.com/danushkastanley/kube-memlens/internal/aggregate"
	"github.com/danushkastanley/kube-memlens/internal/api"
)

const (
	clientContainerPageSize = 500
	clientMaxContainers     = 100_000
)

type CurrentSnapshot struct {
	Namespaces []api.NamespaceSnapshot
	Workloads  []api.WorkloadSnapshot
	Pods       []api.PodSnapshot
	Containers []api.ContainerSnapshot
}

type CurrentSummary struct {
	Namespaces []api.NamespaceSnapshot
	Workloads  []api.WorkloadSnapshot
	Pods       []api.PodSnapshot
}

type CurrentSnapshotReader interface {
	CurrentSnapshot(ctx context.Context) (CurrentSnapshot, error)
}

type CurrentSummaryReader interface {
	CurrentSummary(ctx context.Context) (CurrentSummary, error)
}

type pageGetter func(context.Context, string, any) error

func loadCurrentSnapshot(ctx context.Context, get pageGetter) (CurrentSnapshot, error) {
	return loadCurrentSnapshotForScope(ctx, get, AllNamespacesScope())
}

func loadCurrentSnapshotForScope(ctx context.Context, get pageGetter, scope ReadScope) (CurrentSnapshot, error) {
	if err := scope.validate(); err != nil {
		return CurrentSnapshot{}, err
	}
	containers, notRunning, err := loadContainerPages(ctx, get)
	if err != nil {
		return CurrentSnapshot{}, err
	}
	if !scope.AllNamespaces {
		containers = slices.DeleteFunc(containers, func(item api.ContainerSnapshot) bool { return item.Namespace != scope.Namespace })
		notRunning = slices.DeleteFunc(notRunning, func(item api.NotRunningContainer) bool { return item.Namespace != scope.Namespace })
	}
	return currentSnapshot(containers, notRunning), nil
}

// currentSnapshot builds Pods from measured containers and attaches the
// not-running containers of a schema 9 read (ADR 0037). Namespaces and
// workloads sum measured Pods only.
func currentSnapshot(containers []api.ContainerSnapshot, notRunning []api.NotRunningContainer) CurrentSnapshot {
	pods := aggregate.WithNotRunning(aggregate.Pods(containers), notRunning)
	return CurrentSnapshot{
		Containers: containers,
		Pods:       pods,
		Namespaces: aggregate.Namespaces(pods),
		Workloads:  aggregate.Workloads(pods),
	}
}

// loadContainerPages reads every container page. At schema 9 a page's
// not-running containers are records of the page too: a page holding only
// them is not empty, and they count towards the page and client maxima.
func loadContainerPages(ctx context.Context, get pageGetter) ([]api.ContainerSnapshot, []api.NotRunningContainer, error) {
	items := make([]api.ContainerSnapshot, 0, clientContainerPageSize)
	var notRunning []api.NotRunningContainer
	continuation := ""
	seen := map[string]struct{}{}
	for {
		path := fmt.Sprintf("/api/v1/pages/containers?limit=%d", clientContainerPageSize)
		if continuation != "" {
			path += "&continue=" + url.QueryEscape(continuation)
		}
		var page api.ContainerPage
		if err := get(ctx, path, &page); err != nil {
			return nil, nil, err
		}
		records := len(page.Items) + len(page.NotRunning)
		if records > clientContainerPageSize {
			return nil, nil, fmt.Errorf("collector returned %d containers in one page; maximum is %d", records, clientContainerPageSize)
		}
		if len(items)+len(notRunning)+records > clientMaxContainers {
			return nil, nil, fmt.Errorf("collector response exceeds client maximum of %d containers", clientMaxContainers)
		}
		items = append(items, page.Items...)
		notRunning = append(notRunning, page.NotRunning...)
		if page.Continue == "" {
			return items, notRunning, nil
		}
		if records == 0 {
			return nil, nil, fmt.Errorf("collector returned an empty page with a continuation token")
		}
		if _, duplicate := seen[page.Continue]; duplicate {
			return nil, nil, fmt.Errorf("collector repeated a continuation token")
		}
		seen[page.Continue] = struct{}{}
		continuation = page.Continue
	}
}
