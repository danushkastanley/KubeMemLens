package output

import (
	"context"
	"errors"
	"fmt"

	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
)

// KindError is the kind of the document a failed command writes in JSON or
// YAML mode (ADR 0034, section 4).
const KindError = "Error"

// Error codes and their exit statuses (ADR 0034, sections 4 and 5).
const (
	CodeInvalidArgument      = "invalid-argument"
	CodeKubeconfig           = "kubeconfig"
	CodeUnauthenticated      = "unauthenticated"
	CodeForbidden            = "forbidden"
	CodeNotFound             = "not-found"
	CodeAPINotInstalled      = "api-not-installed"
	CodeCollectorUnavailable = "collector-unavailable"
	CodeTimeout              = "timeout"
	CodeResponseTooLarge     = "response-too-large"
	CodeEvidenceUnavailable  = "evidence-unavailable"
	CodeInternal             = "internal"
)

const (
	ExitInternal    = 1
	ExitUsage       = 2
	ExitAccess      = 3
	ExitNotFound    = 4
	ExitUnavailable = 5
)

// ErrorData is the data of an Error document. Message and remedy are fixed
// text for the code: they never echo a server body, a URL or a kubeconfig
// detail. The detailed message stays on stderr for people.
type ErrorData struct {
	SchemaVersion int      `json:"schemaVersion"`
	Code          string   `json:"code"`
	Message       string   `json:"message"`
	Retryable     bool     `json:"retryable"`
	Remedy        string   `json:"remedy,omitempty"`
	NextCommands  []string `json:"nextCommands"`
	HTTPStatus    int      `json:"httpStatus,omitempty"`
}

type classification struct {
	code, message, remedy string
	exit                  int
	retryable             bool
	nextCommands          []string
}

var classes = map[string]classification{
	CodeInvalidArgument: {code: CodeInvalidArgument, exit: ExitUsage,
		message: "The command line is not valid.", remedy: "Correct the flags or arguments and run the command again."},
	CodeKubeconfig: {code: CodeKubeconfig, exit: ExitAccess,
		message: "The Kubernetes client configuration could not be loaded.", remedy: "Check --kubeconfig, --context and the KUBECONFIG environment variable."},
	CodeUnauthenticated: {code: CodeUnauthenticated, exit: ExitAccess,
		message: "The Kubernetes API did not accept the credentials.", remedy: "Refresh the credentials for this kube context."},
	CodeForbidden: {code: CodeForbidden, exit: ExitAccess,
		message: "You do not have permission to read KubeMemLens data in the requested scope.", remedy: "Ask for read access to KubeMemLens memory data in this scope, or narrow the scope."},
	CodeNotFound: {code: CodeNotFound, exit: ExitNotFound,
		message: "The requested object was not found in the authorised scope.", remedy: "Check the name and namespace."},
	CodeAPINotInstalled: {code: CodeAPINotInstalled, exit: ExitUnavailable,
		message: "KubeMemLens is not installed in this cluster.", remedy: "Install the chart, then run the command again.",
		nextCommands: []string{"kubectl memlens status"}},
	CodeCollectorUnavailable: {code: CodeCollectorUnavailable, exit: ExitUnavailable, retryable: true,
		message: "The KubeMemLens collector could not be read.", remedy: "Wait and retry; check the collector with kubectl memlens status.",
		nextCommands: []string{"kubectl memlens status"}},
	CodeTimeout: {code: CodeTimeout, exit: ExitUnavailable, retryable: true,
		message: "A read did not finish in time.", remedy: "Retry, narrow the scope, or raise --request-timeout."},
	CodeResponseTooLarge: {code: CodeResponseTooLarge, exit: ExitUnavailable,
		message: "The response is larger than the KubeMemLens collector allows.", remedy: "If you read all namespaces, read one with -n. Otherwise raise collector.maxResponseBytes in the chart values."},
	CodeEvidenceUnavailable: {code: CodeEvidenceUnavailable, exit: ExitUnavailable,
		message: "The evidence this command needs is not available in this scope.", remedy: "Check which sources the cluster offers with kubectl memlens status.",
		nextCommands: []string{"kubectl memlens status"}},
	CodeInternal: {code: CodeInternal, exit: ExitInternal,
		message: "KubeMemLens could not complete the command.", remedy: "Run the command again; if it keeps failing, report it with the stderr output."},
}

// ArgumentError marks an error in the command line itself.
type ArgumentError struct{ Err error }

func (e *ArgumentError) Error() string { return e.Err.Error() }
func (e *ArgumentError) Unwrap() error { return e.Err }

// InvalidArgument wraps a command-line error so that it is classified as
// invalid-argument with exit status 2.
func InvalidArgument(format string, args ...any) error {
	return &ArgumentError{Err: fmt.Errorf(format, args...)}
}

// ExitError carries the exit status a command chose. main prints Err to
// stderr, as it prints any error, and exits with Code.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

// Classify maps an error from the client or the command line to its ADR 0034
// code. It must see the error before client.ConnectionError turns it into
// text, because that mapping keeps the type of only some errors.
func Classify(err error) ErrorData {
	class := classes[codeFor(err)]
	data := ErrorData{SchemaVersion: 1, Code: class.code, Message: class.message, Retryable: class.retryable,
		Remedy: class.remedy, NextCommands: append([]string{}, class.nextCommands...)}
	var readErr *client.ReadError
	if errors.As(err, &readErr) && readErr.StatusCode != 0 {
		data.HTTPStatus = readErr.StatusCode
	}
	return data
}

// ErrorFor is the Error data of a code, for a caller that knows which class a
// failure belongs to without an error value that says so.
func ErrorFor(code string) ErrorData {
	class := classes[code]
	return ErrorData{SchemaVersion: 1, Code: class.code, Message: class.message, Retryable: class.retryable,
		Remedy: class.remedy, NextCommands: append([]string{}, class.nextCommands...)}
}

// ExitCode is the exit status for a classified error.
func ExitCode(data ErrorData) int {
	return classes[data.Code].exit
}

// selectionCode maps the reasons discovery and the restricted reader give.
func selectionCode(reason capability.Reason) string {
	switch reason {
	case capability.DiscoveryTimedOut, "request-timed-out":
		return CodeTimeout
	case capability.SourceAbsent, capability.NotObserved, capability.RequiresDeep, capability.QueryNotImplemented,
		capability.UnsupportedAPI, "limit-reached":
		return CodeEvidenceUnavailable
	default:
		return CodeInternal
	}
}

func codeFor(err error) string {
	var argErr *ArgumentError
	var kubeErr *client.KubeConfigError
	var readErr *client.ReadError
	var selectionErr *capability.SelectionError
	switch {
	case errors.As(err, &argErr):
		return CodeInvalidArgument
	case errors.Is(err, context.DeadlineExceeded):
		// A call that ran out of its own time, for example an MCP tool call
		// waiting for a free slot, as distinct from a read the server timed out.
		return CodeTimeout
	case errors.As(err, &kubeErr):
		return CodeKubeconfig
	case errors.As(err, &readErr) && readErr.StatusCode == 401,
		errors.As(err, &selectionErr) && selectionErr.Reason == capability.AuthenticationFailed:
		return CodeUnauthenticated
	case client.IsForbidden(err):
		return CodeForbidden
	case client.IsAPINotInstalled(err):
		return CodeAPINotInstalled
	case client.IsNotFound(err):
		return CodeNotFound
	case client.IsResponseTooLarge(err):
		return CodeResponseTooLarge
	case client.IsUnavailable(err):
		return CodeCollectorUnavailable
	case errors.As(err, &selectionErr):
		return selectionCode(selectionErr.Reason)
	default:
		return CodeInternal
	}
}
