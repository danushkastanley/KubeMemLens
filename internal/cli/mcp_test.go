package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/mcpserver"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/output"
)

// twoContextKubeconfig has contexts dev (namespace payments) and prod, both
// pointing at server, with current as the current context.
func twoContextKubeconfig(t *testing.T, path, server, current string) string {
	t.Helper()
	content := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: %s
clusters:
- name: test
  cluster:
    server: %s
contexts:
- name: dev
  context:
    cluster: test
    user: test
    namespace: payments
- name: prod
  context:
    cluster: test
    user: test
users:
- name: test
  user:
    token: test
`, current, server)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// podListServer serves one Pod near its limit in namespace payments, through
// the aggregated API path, and counts the reads.
func podListServer(t *testing.T, reads *int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if !strings.HasSuffix(request.URL.Path, "/namespaces/payments/pods") {
			http.NotFound(w, request)
			return
		}
		*reads++
		pod := api.PodSnapshot{Namespace: "payments", PodName: "api-7f9c4", NodeName: "node-a", CapturedAt: time.Now().UTC(),
			Freshness: api.EvidenceFreshnessFresh, Completeness: api.EvidenceComplete,
			Memory: model.MemoryBreakdown{TotalBytes: 95 << 20, AnonBytes: 90 << 20, MaxKnown: true, MaxBytes: 100 << 20}}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(api.PodMemoryList{Items: []api.PodMemory{{Snapshot: pod}}}); err != nil {
			t.Errorf("encode Pod list: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func decodedWithoutTime(t *testing.T, encoded []byte) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, encoded)
	}
	delete(decoded, "generatedAt")
	return decoded
}

// The server adds no logic of its own: for the same request, a tool call
// returns the document the command writes (ADR 0036, section 6). The
// differences that are approved: generatedAt.
func TestMCPTriageReturnsTheDocumentTheCommandWrites(t *testing.T) {
	reads := 0
	kubeconfig := twoContextKubeconfig(t, filepath.Join(t.TempDir(), "config"), podListServer(t, &reads).URL, "dev")
	for name, request := range map[string]struct {
		input mcpserver.TriageInput
		args  []string
	}{
		"defaults, namespace from the context": {mcpserver.TriageInput{}, nil},
		"explicit scope and options": {mcpserver.TriageInput{Namespace: "payments", MinSeverity: "info", Limit: 5, Node: "node-a"},
			[]string{"-n", "payments", "--min-severity", "info", "--limit", "5", "--node", "node-a"}},
		"an argument the command refuses": {mcpserver.TriageInput{Namespace: "payments", Workload: "not-a-kind-and-name"},
			[]string{"-n", "payments", "--workload", "not-a-kind-and-name"}},
	} {
		session, err := newMCPSession(&collectorFlags{kubeconfig: kubeconfig, evidenceMode: "deep", requestTimeout: 5 * time.Second}, nil)
		if err != nil {
			t.Fatal(err)
		}
		document, _ := session.triage(context.Background(), request.input)
		fromTool, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		root := NewRootCommand(&stdout, &stderr)
		root.SetArgs(append([]string{"triage", "--connect-mode=kubernetes-api", "--mode=deep", "--kubeconfig", kubeconfig, "-o", "json"}, request.args...))
		_ = root.Execute() // A refused argument is an error for the command and an Error document for both.

		tool, command := decodedWithoutTime(t, fromTool), decodedWithoutTime(t, stdout.Bytes())
		if !reflect.DeepEqual(tool, command) {
			t.Errorf("%s: the tool and the command disagree\ntool:    %v\ncommand: %v", name, tool, command)
		}
	}
	if reads != 4 {
		t.Fatalf("the Pod list was read %d times, want 4: one per accepted request from each side", reads)
	}
}

// The server stays on the context it was started with. An agent steered by
// text it read cannot move it to another cluster, and neither can someone
// switching the kubeconfig's current context in another terminal: only a
// context the user listed with --allow-context is accepted (threat model,
// rule R6). A refused call reads nothing.
func TestMCPStaysOnItsContextUnlessTheUserAllowedAnother(t *testing.T) {
	reads := 0
	path := filepath.Join(t.TempDir(), "config")
	server := podListServer(t, &reads).URL
	flags := &collectorFlags{kubeconfig: twoContextKubeconfig(t, path, server, "dev"), evidenceMode: "deep", requestTimeout: 5 * time.Second}
	pinned, err := newMCPSession(flags, nil)
	if err != nil {
		t.Fatal(err)
	}
	twoContextKubeconfig(t, path, server, "prod") // kubectl config use-context prod, elsewhere

	if _, name, err := pinned.triageFlags(mcpserver.TriageInput{}); err != nil || name != "dev" {
		t.Fatalf("after the current context changed the server reads context %q (%v), want dev", name, err)
	}
	document, failed := pinned.triage(context.Background(), mcpserver.TriageInput{Context: "prod", Namespace: "payments"})
	refusal, ok := document.(output.Document)
	if !failed || !ok || refusal.Kind != output.KindError || refusal.Data.(output.ErrorData).Code != output.CodeInvalidArgument {
		t.Fatalf("a call naming a context that was not allowed returned %+v (failed=%t), want an invalid-argument Error", document, failed)
	}
	if reads != 0 {
		t.Fatalf("the refused call still read the cluster %d time(s)", reads)
	}
	// An agent can only act on a refusal that says what to change, and the
	// wording must not repeat the name it sent.
	if data := refusal.Data.(output.ErrorData); !strings.Contains(data.Remedy, "--allow-context") || strings.Contains(data.Message+data.Remedy, "prod") {
		t.Fatalf("refusal says %q, remedy %q; want fixed wording that names --allow-context", data.Message, data.Remedy)
	}

	allowing, err := newMCPSession(flags, []string{"prod"})
	if err != nil {
		t.Fatal(err)
	}
	if _, name, err := allowing.triageFlags(mcpserver.TriageInput{Context: "prod"}); err != nil || name != "prod" {
		t.Fatalf("an allowed context was read as %q (%v)", name, err)
	}
	if _, err := newMCPSession(flags, []string{"staging"}); err == nil {
		t.Fatal("a context that is not in the kubeconfig was accepted for --allow-context")
	}
}

// A namespace together with allNamespaces is ambiguous: the server asks the
// agent to choose rather than quietly reading the whole cluster.
func TestMCPRefusesANamespaceTogetherWithAllNamespaces(t *testing.T) {
	reads := 0
	kubeconfig := twoContextKubeconfig(t, filepath.Join(t.TempDir(), "config"), podListServer(t, &reads).URL, "dev")
	session, err := newMCPSession(&collectorFlags{kubeconfig: kubeconfig, evidenceMode: "deep", requestTimeout: 5 * time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	document, failed := session.triage(context.Background(), mcpserver.TriageInput{Namespace: "payments", AllNamespaces: true})
	if refusal, ok := document.(output.Document); !failed || !ok || refusal.Data.(output.ErrorData).Code != output.CodeInvalidArgument || reads != 0 {
		t.Fatalf("document = %+v, failed = %t, reads = %d; want an invalid-argument Error and no read", document, failed, reads)
	}
}

// A result goes into the agent's context. Twenty findings with their whole
// explanations is already large, so a call cannot ask for more of them than
// that (threat model, rule R9).
func TestMCPBoundsHowMuchFullDetailACallCanAskFor(t *testing.T) {
	reads := 0
	kubeconfig := twoContextKubeconfig(t, filepath.Join(t.TempDir(), "config"), podListServer(t, &reads).URL, "dev")
	session, err := newMCPSession(&collectorFlags{kubeconfig: kubeconfig, evidenceMode: "deep", requestTimeout: 5 * time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	document, failed := session.triage(context.Background(), mcpserver.TriageInput{Namespace: "payments", Detail: "full", Limit: mcpserver.MaxFullDetailLimit + 1})
	if refusal, ok := document.(output.Document); !failed || !ok || refusal.Data.(output.ErrorData).Code != output.CodeInvalidArgument || reads != 0 {
		t.Fatalf("document = %+v, failed = %t, reads = %d; want an invalid-argument Error and no read", document, failed, reads)
	}
	if _, failed := session.triage(context.Background(), mcpserver.TriageInput{Namespace: "payments", Detail: "full", Limit: mcpserver.MaxFullDetailLimit}); failed || reads != 1 {
		t.Fatalf("full detail at the bound was refused (failed = %t, reads = %d)", failed, reads)
	}
}
