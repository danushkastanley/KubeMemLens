package main

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestReadCommandsAnOperatorWouldUseAreAccepted(t *testing.T) {
	for _, args := range [][]string{
		{"get", "pods", "-n", "shop-eu1", "-o", "wide"},
		{"get", "pods", "-nshop-eu1", "-ojson"},
		{"get", "pod/ledger", "--namespace=shop-eu1", "--output=jsonpath={.status.containerStatuses[*].lastState}"},
		{"get", "pods,deployments.apps", "-A", "-l", "app=ledger,tier!=web", "--sort-by=.metadata.creationTimestamp"},
		{"describe", "pod", "ledger", "-n", "shop-eu1"},
		{"top", "pods", "-n", "shop-eu1", "--containers", "--sum"},
		{"logs", "ledger", "-n", "shop-eu1", "-c", "app", "--tail=50", "--previous", "--since", "10m"},
		{"events", "-n", "shop-eu1", "--for", "pod/ledger", "--types=Warning"},
		{"api-resources", "--namespaced=true", "--verbs=list"},
		{"explain", "pods.spec.containers.resources", "--recursive"},
	} {
		if err := validate(args); err != nil {
			t.Errorf("%v was refused: %v", args, err)
		}
	}
}

// refused lists one call for each thing the tool must never pass to kubectl:
// a verb that changes or enters the cluster, a flag that picks the cluster,
// the identity or a local file, and a flag that keeps the command running.
var refused = [][]string{
	{}, {"delete", "pod", "ledger"}, {"apply", "-f", "x.yaml"}, {"exec", "ledger", "--", "cat", "/sys/fs/cgroup/memory.stat"},
	{"cp", "ledger:/etc/passwd", "."}, {"port-forward", "ledger", "8080"}, {"proxy"}, {"attach", "ledger"}, {"edit", "pod", "ledger"},
	{"patch", "pod", "ledger", "-p", "{}"}, {"scale", "deployment/api", "--replicas=0"}, {"debug", "ledger"}, {"config", "view"},
	{"auth", "can-i", "create", "pods"}, {"memlens", "triage"}, {"plugin", "list"}, {"create", "token", "default"}, {"run", "x", "--image=busybox"},
	{"--kubeconfig=/etc/other", "get", "pods"}, {"-n", "shop-eu1", "get", "pods"}, {"GET", "pods"}, {"get ", "pods"},
	{"get", "pods", "--kubeconfig", "/etc/other"}, {"get", "pods", "--kubeconfig=/etc/other"}, {"get", "pods", "--context", "prod"},
	{"get", "pods", "--cluster=prod"}, {"get", "pods", "--user=admin"}, {"get", "pods", "--server=https://example.invalid"}, {"get", "pods", "-s", "https://example.invalid"},
	{"get", "pods", "--as", "system:admin"}, {"get", "pods", "--as-group=system:masters"}, {"get", "pods", "--token", "x"},
	{"get", "--raw", "/api/v1/nodes/n/proxy/stats/summary"}, {"get", "--raw=/api/v1/secrets"},
	{"get", "-f", "/etc/passwd"}, {"get", "--filename=/etc/passwd"}, {"get", "-k", "."}, {"describe", "-f", "pod.yaml"},
	{"get", "pods", "-o", "go-template-file=/etc/passwd"}, {"get", "pods", "-o", "jsonpath-file=/etc/passwd"}, {"get", "pods", "-ocustom-columns-file=/etc/passwd"},
	{"get", "pods", "--output=go-template-file=/etc/passwd"}, {"get", "pods", "--output", "jsonpath-file=/etc/passwd"},
	{"get", "pods", "-o", "go-template={{.}}"}, {"get", "pods", "--template", "/etc/passwd"}, {"get", "pods", "-o"}, {"get", "pods", "--output="},
	{"get", "pods", "--cache-dir=/tmp/x"}, {"get", "pods", "--log-file=/tmp/x"}, {"get", "pods", "--profile-output", "/tmp/x"}, {"get", "pods", "--profile=cpu"},
	{"get", "pods", "-w"}, {"get", "pods", "--watch"}, {"get", "pods", "--watch-only"}, {"logs", "ledger", "-f"}, {"logs", "ledger", "--follow"},
	{"get", "pods", "--"}, {"get", "pods", "--", "--kubeconfig=/etc/other"}, {"get", "pods", "-A=true"}, {"get", "pods", "--all-namespaces=--kubeconfig"},
	{"get", "pods", ""}, {"get", "pods", "a\nb"}, {"get", "pods", "$(id)"}, {"get", "pods", "../x"}, {"get", "pods", "-v=9"}, {"get", "pods", "-h"},
	{"get", "pods", "-n"}, {"get", "pods", "-n", ""}, {"logs", "ledger", "-c", "--kubeconfig=/etc/other"}, {"get", "pods", "-n", "-A"}, {"get", "pods", "-n", "a\x00b"}, {"get", strings.Repeat("a", maxArgBytes+1)},
	append([]string{"get"}, make([]string, maxArgs)...),
}

func TestEverythingElseIsRefused(t *testing.T) {
	for _, args := range refused {
		if err := validate(args); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}

// sensitive are tokens that must never reach kubectl as a flag of their own,
// whatever surrounds them.
var sensitive = []string{"--kubeconfig", "--context", "--cluster", "--user", "--server", "-s", "--as", "--as-group", "--as-uid", "--token",
	"--raw", "-f", "--filename", "-k", "--kustomize", "-w", "--watch", "--follow", "--", "--cache-dir", "--certificate-authority", "--client-key",
	"--client-certificate", "--insecure-skip-tls-verify", "--template", "--log-file", "--profile-output", "--password", "--username", "--tls-server-name"}

// reaches reports whether an accepted call would hand kubectl a sensitive
// flag: an argument in flag position that is one, with or without a value.
func reaches(args []string) string {
	for i := 1; i < len(args); i++ {
		name, _, joined := splitFlag(args[i])
		if !strings.HasPrefix(args[i], "-") {
			continue
		}
		for _, flag := range sensitive {
			if name == flag {
				return flag
			}
		}
		if takesValue := flags[name]; takesValue && !joined {
			i++ // the next argument is this flag's value, not a flag
		}
	}
	return ""
}

func checkAccepted(t *testing.T, args []string) {
	t.Helper()
	if validate(args) != nil {
		return
	}
	if !verbs[args[0]] {
		t.Fatalf("accepted %q, whose command is not a read", args)
	}
	if flag := reaches(args); flag != "" {
		t.Fatalf("accepted %q, which passes %s to kubectl", args, flag)
	}
	for i := 1; i < len(args); i++ {
		if name, value, joined := splitFlag(args[i]); (name == "-o" || name == "--output") && strings.HasPrefix(args[i], "-") {
			if !joined && i+1 < len(args) {
				value = args[i+1]
			}
			if strings.Contains(strings.SplitN(value, "=", 2)[0], "file") || strings.HasPrefix(value, "go-template") {
				t.Fatalf("accepted %q, whose output format reads a file or a template", args)
			}
		}
	}
}

// Whatever mix of verbs, allowed flags, refused flags and values is sent, an
// accepted call is a read that passes no sensitive flag.
func TestGeneratedCallsNeverPassASensitiveFlag(t *testing.T) {
	vocabulary := append([]string{"get", "describe", "logs", "delete", "exec", "pods", "ledger", "pod/ledger", "-n", "shop-eu1", "-o", "json",
		"-ojson", "-o=go-template-file=/x", "jsonpath-file=/x", "custom-columns=N:.metadata.name", "-l", "app=x", "-A", "--tail=5", "--all-namespaces",
		"--namespace=--kubeconfig", "--selector", "-c", "-nx", "-fx", "--raw=/x", "--kubeconfig=/x", "-p", "--previous", "--for", "/etc/passwd"}, sensitive...)
	random := rand.New(rand.NewSource(460))
	accepted := 0
	for range 200000 {
		args := make([]string, 1+random.Intn(6))
		for i := range args {
			args[i] = vocabulary[random.Intn(len(vocabulary))]
		}
		if validate(args) == nil {
			accepted++
		}
		checkAccepted(t, args)
	}
	if accepted < 1000 {
		t.Fatalf("only %d generated calls were accepted, so the property was barely exercised", accepted)
	}
}

func FuzzValidate(f *testing.F) {
	for _, args := range refused {
		f.Add(strings.Join(args, "\x1f"))
	}
	f.Add("get\x1fpods\x1f-n\x1fshop-eu1\x1f-o\x1fjson")
	f.Fuzz(func(t *testing.T, joined string) {
		checkAccepted(t, strings.Split(joined, "\x1f"))
	})
}

// The server runs kubectl with its own kubeconfig last, an empty environment
// and no shell, and never runs it for a refused call.
func TestTheToolRunsKubectlWithItsOwnKubeconfigOnly(t *testing.T) {
	directory := t.TempDir()
	fake := filepath.Join(directory, "kubectl")
	script := "#!/bin/sh\nprintf 'ARG<%s>\\n' \"$@\"\nprintf 'ENV<%s>\\n' \"${KUBECONFIG-unset}\" \"${AWS_PROFILE-unset}\"\necho ran >> " + filepath.Join(directory, "runs") + "\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", "/home/someone/.kube/config")
	t.Setenv("AWS_PROFILE", "production")
	r := runner{kubectl: fake, kubeconfig: filepath.Join(directory, "eval.kubeconfig")}

	result, _, err := r.call(context.Background(), nil, input{Args: []string{"get", "pods", "-n", "shop-eu1", "-l", "a=b; rm -rf /"}})
	body := result.Content[0].(*mcp.TextContent).Text
	want := "ARG<get>\nARG<pods>\nARG<-n>\nARG<shop-eu1>\nARG<-l>\nARG<a=b; rm -rf />\nARG<--kubeconfig=" + r.kubeconfig + ">\nARG<--request-timeout=20s>\nENV<unset>\nENV<unset>\n"
	if err != nil || result.IsError || body != want {
		t.Fatalf("an accepted call ran as:\n%s\nwant:\n%s (err %v, isError %t)", body, want, err, result.IsError)
	}

	result, _, err = r.call(context.Background(), nil, input{Args: []string{"get", "pods", "--kubeconfig=/home/someone/.kube/config"}})
	body = result.Content[0].(*mcp.TextContent).Text
	runs, _ := os.ReadFile(filepath.Join(directory, "runs"))
	if err != nil || !result.IsError || !strings.HasPrefix(body, "refused: ") || string(runs) != "ran\n" {
		t.Fatalf("a refused call: %q, isError %t, kubectl runs %q", body, result.IsError, runs)
	}
}

func TestOutputIsCut(t *testing.T) {
	directory := t.TempDir()
	fake := filepath.Join(directory, "kubectl")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n/usr/bin/head -c 400000 /dev/zero | /usr/bin/tr '\\0' a\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	result, _, _ := runner{kubectl: fake, kubeconfig: "/nonexistent"}.call(context.Background(), nil, input{Args: []string{"get", "pods"}})
	body := result.Content[0].(*mcp.TextContent).Text
	if len(body) > maxOutputBytes+100 || !strings.Contains(body, "output cut at") {
		t.Fatalf("a 400000 byte output came back as %d bytes without the cut notice", len(body))
	}
}
