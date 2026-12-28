// kubectl-tool is the baseline tool of the agent evaluation (issue 460): a
// stdio MCP server with one tool that runs read-only kubectl commands against
// one kubeconfig. It is a development tool; no KubeMemLens binary imports it.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	callTimeout    = 30 * time.Second
	maxOutputBytes = 256 << 10
	description    = "Run one read-only kubectl command against the cluster under evaluation. " +
		"Give the arguments after \"kubectl\" as a list, for example [\"get\", \"pods\", \"-n\", \"shop-eu1\", \"-o\", \"wide\"]. " +
		"Allowed commands: get, describe, top, logs, events, api-resources, explain. " +
		"There is no shell, so no pipes; use -o json, -o jsonpath=... or -l to narrow the output. " +
		"The cluster and the identity are fixed."
)

type input struct {
	Args []string `json:"args" jsonschema:"the arguments after kubectl, one list item each"`
}

// runner holds what stays fixed for the life of the server.
type runner struct {
	kubectl    string
	kubeconfig string
}

// call validates one request and runs it. A refusal and a failed command are
// both tool errors the agent can read; neither stops the server.
func (r runner) call(ctx context.Context, _ *mcp.CallToolRequest, in input) (*mcp.CallToolResult, any, error) {
	if err := validate(in.Args); err != nil {
		return text("refused: "+err.Error(), true), nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	// The kubeconfig comes last, so no argument can follow it, and the
	// environment is empty but for what kubectl needs to start.
	command := exec.CommandContext(ctx, r.kubectl, append(append([]string{}, in.Args...), "--kubeconfig="+r.kubeconfig, "--request-timeout=20s")...)
	command.Env = []string{"HOME=" + os.TempDir(), "PATH=" + filepath.Dir(r.kubectl)}
	var out bytes.Buffer
	command.Stdout, command.Stderr = &capped{buffer: &out}, &capped{buffer: &out}
	err := command.Run()
	result := out.String()
	if out.Len() >= maxOutputBytes {
		result += fmt.Sprintf("\n[output cut at %d bytes; narrow the request]", maxOutputBytes)
	}
	if ctx.Err() != nil {
		return text(result+"\n[kubectl did not finish in 30 seconds]", true), nil, nil
	}
	return text(result, err != nil), nil, nil
}

func text(body string, failed bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: failed, Content: []mcp.Content{&mcp.TextContent{Text: body}}}
}

// capped keeps the first maxOutputBytes written and drops the rest.
type capped struct{ buffer *bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if room := maxOutputBytes - c.buffer.Len(); room > 0 {
		c.buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func newServer(r runner) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "kubectl-readonly", Version: "1"}, nil)
	readOnly, closed := false, false
	mcp.AddTool(server, &mcp.Tool{Name: "kubectl", Description: description,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &readOnly, OpenWorldHint: &closed}}, r.call)
	return server
}

func run() error {
	kubeconfig := flag.String("kubeconfig", "", "the one kubeconfig every call uses (required)")
	kubectl := flag.String("kubectl", "", "path to kubectl; found on PATH when empty")
	flag.Parse()
	if flag.NArg() != 0 || *kubeconfig == "" {
		return errors.New("usage: kubectl-tool --kubeconfig FILE [--kubectl PATH]")
	}
	config, err := filepath.Abs(*kubeconfig)
	if err != nil {
		return err
	}
	if info, err := os.Stat(config); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("the kubeconfig %s is not a readable file", config)
	}
	binary := *kubectl
	if binary == "" {
		if binary, err = exec.LookPath("kubectl"); err != nil {
			return errors.New("kubectl was not found on PATH; give --kubectl")
		}
	}
	if binary, err = filepath.Abs(binary); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return newServer(runner{kubectl: binary, kubeconfig: config}).Run(ctx, &mcp.StdioTransport{})
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
