package cli

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/danushkastanley/kube-memlens/internal/buildinfo"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/cost"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/kube"
	"github.com/danushkastanley/kube-memlens/internal/mcpserver"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

const (
	// At most this many tool calls read the cluster at once; another waits
	// within its own deadline (ADR 0036, section 6).
	mcpConcurrentCalls = 4
	mcpCallTimeout     = 30 * time.Second
)

func newMCPCommand(flags *collectorFlags) *cobra.Command {
	var allowContexts []string
	var pricesPath string
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Serve read-only memory tools to an AI agent over MCP on stdio",
		Long: "Serve KubeMemLens to an AI agent as Model Context Protocol tools on standard input and output. " +
			"The server reads with your kubeconfig and RBAC, changes nothing in the cluster and listens on no port. " +
			"It stays on the kubeconfig context it was started with; a tool call may name another context only if it was given with --allow-context.",
		Example: "  kubectl memlens mcp --context prod-readonly\n" +
			"  kubectl memlens mcp --context dev --allow-context staging\n" +
			"  claude mcp add memlens -- kubectl memlens mcp --context prod-readonly",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The price file is the operator's, read once before the server
			// starts. No tool takes a price or a path (ADR 0043).
			prices, err := loadPrices(pricesPath)
			if err != nil {
				return err
			}
			session, err := newMCPSession(flags, allowContexts)
			if err != nil {
				return err
			}
			session.prices = prices
			fmt.Fprintf(cmd.ErrOrStderr(), "KubeMemLens MCP server on stdio, read-only, %s. Waiting for a client; close its input to stop.\n", session.identity())
			version := buildinfo.Current(runtime.Version(), runtime.GOOS, runtime.GOARCH).Version
			return mcpserver.ServeStdio(cmd.Context(), mcpserver.Config{Version: version, Triage: session.triage, Explain: session.explain,
				History: session.history, Recommend: session.recommend, Compare: session.compare, Status: session.status})
		},
	}
	cmd.Flags().StringArrayVar(&allowContexts, "allow-context", nil, "another kubeconfig context a tool call may name; repeat for more")
	cmd.Flags().StringVar(&pricesPath, "prices", "", "price file memlens_recommend adds a cost section from; read once at start, and no tool call can supply or change a price")
	return cmd
}

// mcpSession holds what stays fixed for the life of one server: whose
// credentials it reads with and which contexts a call may name.
type mcpSession struct {
	base client.Options
	// pinned is the context every call uses unless it names an allowed one.
	// It is empty inside a cluster, where the ServiceAccount is the only
	// identity.
	pinned  string
	allowed map[string]bool
	slots   chan struct{}
	// prices is the operator's price file, or nil when none was given.
	prices *cost.Prices
}

func newMCPSession(flags *collectorFlags, allowContexts []string) (*mcpSession, error) {
	base := flags.options()
	// The server reads through the Kubernetes API only. The CLI's hidden HTTP
	// and kube-proxy modes are not available to it (ADR 0036, section 3).
	base.Mode, base.CollectorURL = client.ConnectionModeKubernetesAPI, ""
	session := &mcpSession{base: base, allowed: map[string]bool{}, slots: make(chan struct{}, mcpConcurrentCalls)}
	if flags.kubeconfig == "" && flags.context == "" && kube.InCluster() {
		if len(allowContexts) > 0 {
			return nil, fmt.Errorf("--allow-context needs a kubeconfig; inside a cluster the ServiceAccount is the only identity")
		}
		return session, nil
	}
	current, names, err := kube.Contexts(flags.kubeconfig)
	if err != nil {
		return nil, err
	}
	// The name is resolved once. The kubeconfig is read again for every
	// call, so without this, switching the current context in another
	// terminal would move the server too.
	session.pinned = flags.context
	if session.pinned == "" {
		session.pinned = current
	}
	if session.pinned == "" {
		return nil, fmt.Errorf("the kubeconfig has no current context; start the server with --context")
	}
	for _, name := range append([]string{session.pinned}, allowContexts...) {
		if !names[name] {
			return nil, fmt.Errorf("context %q is not in the kubeconfig", name)
		}
		session.allowed[name] = true
	}
	return session, nil
}

func (s *mcpSession) identity() string {
	if s.pinned == "" {
		return "using the Pod's ServiceAccount"
	}
	return fmt.Sprintf("kubeconfig context %q with %d other context(s) allowed", s.pinned, len(s.allowed)-1)
}

// contextFor returns the context a call reads with. A name the user did not
// list is refused, so text injected into an agent cannot move it to another
// cluster (threat model, rule R6).
func (s *mcpSession) contextFor(requested string) (string, error) {
	if requested == "" {
		return s.pinned, nil
	}
	if !s.allowed[requested] {
		return "", &toolRefusal{message: "The context is not one this server was started for.",
			remedy: "Leave context out to use the server's own context, or ask the user to restart the server with --allow-context for this one."}
	}
	return requested, nil
}

// acquire waits for one of the slots within the call's deadline.
func (s *mcpSession) acquire(ctx context.Context) (release func(), err error) {
	select {
	case s.slots <- struct{}{}:
		return func() { <-s.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// optionsFor is the client configuration of one call: the server's own, on
// the call's context.
func (s *mcpSession) optionsFor(contextName string) client.Options {
	options := s.base
	options.Context = contextName
	return options
}

// namespaceFor resolves the scope of a call as the CLI does: the namespace
// given, or the namespace of the context, or "default" when the kubeconfig
// cannot say. The read reports a broken kubeconfig.
func (s *mcpSession) namespaceFor(contextName, namespace string, allNamespaces bool) (string, error) {
	if allNamespaces && namespace != "" {
		return "", &toolRefusal{message: "namespace and allNamespaces were both given.", remedy: "Give one of them."}
	}
	if allNamespaces || namespace != "" {
		return namespace, nil
	}
	if fromContext, err := kube.ContextNamespace(s.base.Kubeconfig, contextName); err == nil {
		return fromContext, nil
	}
	return "default", nil
}

// triage answers one memlens_triage call with the document the CLI would
// write for the same request, or an Error document.
func (s *mcpSession) triage(ctx context.Context, input mcpserver.TriageInput) (any, bool) {
	ctx, cancel := context.WithTimeout(ctx, mcpCallTimeout)
	defer cancel()
	flags, contextName, err := s.triageFlags(input)
	if err != nil {
		return errorDocument(flags.scope(), err), true
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return errorDocument(flags.scope(), err), true
	}
	defer release()
	outcome, failure := buildTriage(ctx, func() client.Options { return s.optionsFor(contextName) }, flags)
	if failure != nil {
		return errorDocument(failure.scope, failure.cause), true
	}
	return outcome.document, false
}

// triageFlags turns a tool input into the flags the command would have, with
// the same defaults.
func (s *mcpSession) triageFlags(input mcpserver.TriageInput) (triageFlags, string, error) {
	flags := triageFlags{namespace: input.Namespace, allNamespaces: input.AllNamespaces, node: input.Node, workload: input.Workload,
		selector: input.LabelSelector, minSeverity: input.MinSeverity, groupBy: string(triage.GroupByWorkload), detail: input.Detail,
		limit: input.Limit, limitSet: input.Limit != 0, namespaceSet: input.Namespace != "", output: "json",
		since: time.Duration(input.SinceMinutes) * time.Minute}
	if flags.minSeverity == "" {
		flags.minSeverity = string(explain.SeverityMedium)
	}
	if flags.detail == "" {
		flags.detail = "summary"
	}
	if !flags.limitSet {
		flags.limit = triage.DefaultLimit
	}
	contextName, err := s.contextFor(input.Context)
	if err != nil {
		return flags, "", err
	}
	if flags.detail == "full" && flags.limit > mcpserver.MaxFullDetailLimit {
		return flags, "", &toolRefusal{message: fmt.Sprintf("With detail full the limit is at most %d.", mcpserver.MaxFullDetailLimit),
			remedy: "Lower the limit, narrow the scope, or use detail summary."}
	}
	if flags.namespace, err = s.namespaceFor(contextName, flags.namespace, flags.allNamespaces); err != nil {
		return flags, "", err
	}
	return flags, contextName, nil
}

// explain answers one memlens_explain call with the document `explain -o json`
// writes for the same target, in the ADR 0034 envelope.
func (s *mcpSession) explain(ctx context.Context, input mcpserver.ExplainInput) (any, bool) {
	ctx, cancel := context.WithTimeout(ctx, mcpCallTimeout)
	defer cancel()
	target, contextName, err := s.explainTarget(input)
	scope := output.Scope{Namespace: target.Namespace}
	if err != nil {
		return errorDocument(scope, err), true
	}
	scope.Target = &output.Target{Kind: target.Kind, Name: target.Name}
	opts, err := withReadScope(s.optionsFor(contextName), target.Namespace, false)
	if err != nil {
		return errorDocument(scope, output.InvalidArgument("%v", err)), true
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return errorDocument(scope, err), true
	}
	defer release()
	document, err := explanationFor(ctx, opts, target)
	if err != nil {
		return errorDocument(scope, err), true
	}
	return document, false
}

func (s *mcpSession) explainTarget(input mcpserver.ExplainInput) (explanationTarget, string, error) {
	target := explanationTarget{Kind: "Pod", Namespace: input.Namespace, Name: input.Name}
	contextName, err := s.contextFor(input.Context)
	if err != nil {
		return target, "", err
	}
	if target.Namespace, err = s.namespaceFor(contextName, input.Namespace, false); err != nil {
		return target, "", err
	}
	if input.Kind != "workload" && !nextcommand.SafeNames(input.Name) {
		return target, "", &toolRefusal{message: "The name is not a Pod name.", remedy: "Give the Pod's name as Kubernetes shows it, with no kind or namespace in front."}
	}
	if input.Kind == "workload" {
		kind, name, found := strings.Cut(input.Name, "/")
		if !found || kind == "" || name == "" || strings.Contains(name, "/") {
			return target, "", &toolRefusal{message: "For a workload, name is its kind and name with a slash between them.", remedy: "Write it as kind/name, for example deployment/api."}
		}
		target.Kind, target.Name = kind, name
	}
	return target, contextName, nil
}

// status answers one memlens_status call with what `status -o json` reports
// for the same scope, in the ADR 0034 envelope.
func (s *mcpSession) status(ctx context.Context, input mcpserver.StatusInput) (any, bool) {
	ctx, cancel := context.WithTimeout(ctx, mcpCallTimeout)
	defer cancel()
	scope := output.Scope{Namespace: input.Namespace, AllNamespaces: input.AllNamespaces}
	contextName, err := s.contextFor(input.Context)
	if err != nil {
		return errorDocument(scope, err), true
	}
	if scope.Namespace, err = s.namespaceFor(contextName, input.Namespace, input.AllNamespaces); err != nil {
		return errorDocument(scope, err), true
	}
	opts, err := withReadScope(s.optionsFor(contextName), scope.Namespace, scope.AllNamespaces)
	if err != nil {
		return errorDocument(scope, output.InvalidArgument("%v", err)), true
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return errorDocument(scope, err), true
	}
	defer release()
	document, err := statusFor(ctx, opts, scope)
	if err != nil {
		return errorDocument(scope, err), true
	}
	return document, false
}

// toolRefusal is a call this server answers with wording of its own: an input
// the schema allows and the server refuses, or a failure whose remedy differs
// for a tool. The wording is fixed text that never repeats what the agent
// sent, so the Error document can say exactly what to change. code is
// invalid-argument unless set.
type toolRefusal struct{ code, message, remedy string }

func (r *toolRefusal) Error() string { return r.message }

func errorDocument(scope output.Scope, cause error) output.Document {
	data := output.Classify(cause)
	var refusal *toolRefusal
	if errors.As(cause, &refusal) {
		code := refusal.code
		if code == "" {
			code = output.CodeInvalidArgument
		}
		data = output.ErrorFor(code)
		data.Message, data.Remedy = refusal.message, refusal.remedy
	}
	return output.New(output.KindError, time.Now(), output.SourceDeep, scope, data)
}
