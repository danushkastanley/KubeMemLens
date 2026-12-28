package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func TestContainerStartTimesReadsRunningContainersFromThePodsOwnStatus(t *testing.T) {
	var body string
	status := http.StatusOK
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	scope, err := NamespaceScope("team-a")
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewKubernetesAPIClient(&rest.Config{Host: server.URL}, scope, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	body = `{"metadata":{"uid":"pod-uid","name":"app","annotations":{"a":"b"}},"spec":{"nodeName":"n"},"status":{
	  "initContainerStatuses":[
	    {"name":"migrate","state":{"terminated":{"exitCode":0}}},
	    {"name":"proxy","state":{"running":{"startedAt":"2026-12-20T08:00:00Z"}}}],
	  "containerStatuses":[
	    {"name":"app","state":{"running":{"startedAt":"2026-12-21T09:30:00+01:00"}}},
	    {"name":"waiting","state":{"waiting":{"reason":"CrashLoopBackOff"}}},
	    {"name":"unset","state":{"running":{}}}]}}`
	starts, err := c.ContainerStartTimes(context.Background(), "team-a", "app")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]time.Time{"app": time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC), "proxy": time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)}
	if starts.UID != "pod-uid" || len(starts.StartedAt) != len(want) {
		t.Fatalf("starts = %+v", starts)
	}
	for name, at := range want {
		if got := starts.StartedAt[name]; !got.Equal(at) || got.Location() != time.UTC {
			t.Errorf("%s started %v, want %v in UTC", name, got, at)
		}
	}
	if len(paths) != 1 || paths[0] != "GET /api/v1/namespaces/team-a/pods/app" {
		t.Fatalf("requests = %v", paths)
	}

	// Refusals: nothing is sent for a name that is not a Pod's, or for a
	// namespace outside the read scope.
	paths = nil
	for name, target := range map[string][2]string{
		"another namespace":   {"team-b", "app"},
		"a path in the name":  {"team-a", "app/../../secrets/x"},
		"a query in the name": {"team-a", "app?watch=true"},
		"an empty name":       {"team-a", ""},
		"an upper-case name":  {"team-a", "App"},
	} {
		if _, err := c.ContainerStartTimes(context.Background(), target[0], target[1]); err == nil {
			t.Errorf("%s was read", name)
		}
	}
	if len(paths) != 0 {
		t.Fatalf("a refused target reached the server: %v", paths)
	}

	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"forbidden":         {http.StatusForbidden, `{"kind":"Status"}`},
		"not found":         {http.StatusNotFound, `{"kind":"Status"}`},
		"a server error":    {http.StatusInternalServerError, ``},
		"not JSON":          {http.StatusOK, `<html>`},
		"an oversized body": {http.StatusOK, `{"metadata":{"uid":"u","name":"` + strings.Repeat("a", podStatusMaxBytes) + `"}}`},
	} {
		status, body = tc.status, tc.body
		if starts, err := c.ContainerStartTimes(context.Background(), "team-a", "app"); err == nil {
			t.Errorf("%s gave %+v with no error", name, starts)
		}
	}
}
