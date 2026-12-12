package extension

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/kube"
	"k8s.io/apiserver/pkg/authorization/authorizer"
)

// The collector serves one volume read at a time. A caller who may not read
// the object, or whose request is not a supported volume read, must get the
// same refusal whether or not that slot is taken: answering "retry later"
// hides the refusal and tells the caller that someone else is reading.
func TestVolumeReadRefusalDoesNotDependOnABusySlot(t *testing.T) {
	h := NewReadHandler(collector.NewStore(), collector.DefaultHandlerOptions(time.Minute))
	h.volumeWorkloadsEnabled = true
	h.volumeNamespaces = map[string]bool{"team-a": true}
	h.podAuthorizer = authorizer.AuthorizerFunc(func(_ context.Context, a authorizer.Attributes) (authorizer.Decision, string, error) {
		if a.GetName() == "private" {
			return authorizer.DecisionDeny, "", nil
		}
		return authorizer.DecisionAllow, "", nil
	})
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var resolverCalls atomic.Int32
	h.volumeResolver = workloadResolverFunc(func(context.Context, string, string, string) (kube.ResolvedWorkloadVolumes, error) {
		// Only the first, permitted read may get this far. Fail, not hang, on any other.
		if resolverCalls.Add(1) > 1 {
			t.Error("a request reached the resolver while another volume read held the slot")
			return kube.ResolvedWorkloadVolumes{}, kube.ErrVolumeWorkloadNotFound
		}
		entered <- struct{}{}
		<-release
		return kube.ResolvedWorkloadVolumes{}, kube.ErrVolumeWorkloadNotFound
	})
	const base = "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-a"
	status := func(path, schema string) int {
		r := readRequest(t, base+path, true)
		r.Header.Set(api.SnapshotSchemaHeader, schema)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	finished := make(chan int, 1)
	go func() { finished <- status("/workloads/app/volumes?kind=deployment", "6") }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("the permitted volume read did not reach the resolver")
	}
	for _, c := range []struct {
		name, path, schema string
		want               int
	}{
		{"workload the caller may not read", "/workloads/private/volumes?kind=deployment", "6", http.StatusForbidden},
		{"Pod the caller may not read", "/pods/private/volumes", "4", http.StatusForbidden},
		{"representation without volumes", "/pods/app/volumes", "3", http.StatusNotFound},
		{"unsupported workload kind", "/workloads/app/volumes?kind=gadget", "6", http.StatusBadRequest},
		{"second permitted read", "/workloads/app/volumes?kind=deployment", "6", http.StatusTooManyRequests},
	} {
		if got := status(c.path, c.schema); got != c.want {
			t.Errorf("%s while another volume read is in progress: status %d, want %d", c.name, got, c.want)
		}
	}
	close(release)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("the permitted volume read did not finish")
	}
}
