package extension

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/kube"
	"github.com/danushkastanley/kube-memlens/internal/volumecontext"
	"github.com/danushkastanley/kube-memlens/internal/volumehealth"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apiserver/pkg/authorization/authorizer"
	apirequest "k8s.io/apiserver/pkg/endpoints/request"
)

func VolumeNamespaces(value string) ([]string, error) {
	if value == "" {
		return nil, nil
	}
	values := strings.Split(value, ",")
	if len(values) > 64 {
		return nil, errors.New("volume context supports at most 64 configured namespaces")
	}
	seen := map[string]bool{}
	for _, name := range values {
		if len(validation.IsDNS1123Label(name)) != 0 || seen[name] {
			return nil, errors.New("volume context requires distinct Kubernetes namespace names")
		}
		seen[name] = true
	}
	return values, nil
}

func (h *ReadHandler) authoriseVolumeObject(ctx context.Context, a kube.VolumeAccess) error {
	principal, ok := apirequest.UserFrom(ctx)
	if !ok || principal == nil || h.podAuthorizer == nil {
		return &kube.HealthReadError{Reason: volumehealth.AccessDenied}
	}
	verb, version := a.Verb, "v1"
	if verb == "" {
		verb = "get"
	}
	if a.Group == api.MemoryAPIGroup {
		version = api.MemoryAPIVersion
	}
	decision, _, err := h.podAuthorizer.Authorize(ctx, authorizer.AttributesRecord{User: principal, Verb: verb, APIGroup: a.Group, APIVersion: version, Resource: a.Resource, Subresource: a.Subresource, Namespace: a.Namespace, Name: a.Name, ResourceRequest: true})
	if err != nil {
		return &kube.HealthReadError{Reason: volumehealth.ReadFailed}
	}
	if decision != authorizer.DecisionAllow {
		return &kube.HealthReadError{Reason: volumehealth.AccessDenied}
	}
	return nil
}

// takeVolumeRead claims the single volume read slot, or answers that one is in
// progress. Volume metadata reads can wait on Kubernetes, so they run one at a
// time and excess ones are rejected. Take the slot only after the request is
// known to be supported and permitted: a refusal must not depend on, or
// reveal, another caller's read.
func (h *ReadHandler) takeVolumeRead(w http.ResponseWriter) (release func(), ok bool) {
	select {
	case h.volumeGate <- struct{}{}:
		return func() { <-h.volumeGate }, true
	default:
		writeReadError(w, http.StatusTooManyRequests, metav1.StatusReasonTooManyRequests, "a volume read is already in progress")
		return nil, false
	}
}

func (h *ReadHandler) servePodVolumes(w http.ResponseWriter, r *http.Request, info *apirequest.RequestInfo, schema int) {
	if schema < api.VolumeSnapshotSchemaVersion || h.volumeResolver == nil || !h.volumeNamespaces[info.Namespace] || info.Name == "" || info.Verb != "get" || len(info.Parts) != 3 {
		writeReadError(w, http.StatusNotFound, metav1.StatusReasonNotFound, "requested resource was not found")
		return
	}
	// The resolver makes this check again before it reads the Pod.
	if err := h.authoriseVolumeObject(r.Context(), kube.VolumeAccess{Resource: "pods", Namespace: info.Namespace, Name: info.Name}); err != nil {
		writeVolumeReadError(w, err)
		return
	}
	release, ok := h.takeVolumeRead(w)
	if !ok {
		return
	}
	defer release()
	resolved, err := h.volumeResolver.Resolve(r.Context(), info.Namespace, info.Name)
	if err != nil {
		writeVolumeReadError(w, err)
		return
	}
	if resolved.Scope.Namespace != info.Namespace || resolved.Scope.PodName != info.Name {
		writeVolumeReadError(w, volumecontext.ErrScope)
		return
	}
	samples := volumecontext.Samples{State: volumecontext.SourceState(volumehealth.Disabled, volumecontext.Disabled)}
	if h.volumeStatsEnabled {
		samples, err = h.store.VolumeSamples(resolved.Scope, h.now())
		if err != nil {
			writeVolumeReadError(w, err)
			return
		}
	}
	result, err := volumecontext.JoinSamples(resolved.Scope, resolved.Bindings, samples, resolved.Health, h.now())
	if err != nil {
		writeVolumeReadError(w, err)
		return
	}
	response := api.PodVolumeContext{TypeMeta: metav1.TypeMeta{APIVersion: readAPIVersion, Kind: "PodVolumeContext"},
		ObjectMeta: metav1.ObjectMeta{Namespace: info.Namespace, Name: info.Name, UID: types.UID(resolved.Scope.PodUID)}, Context: result.Authorised()}
	writeBoundedReadJSON(w, api.PodVolumeContextForSchema(response, schema), min(h.opts.MaxResponseBytes, volumecontext.MaxPageBytes))
}

func writeVolumeReadError(w http.ResponseWriter, err error) {
	if errors.Is(err, kube.ErrVolumeWorkloadBounds) {
		writeReadError(w, http.StatusRequestEntityTooLarge, metav1.StatusReasonRequestEntityTooLarge, "workload volume query exceeds bounded coverage; inspect individual Pods")
		return
	}
	if errors.Is(err, kube.ErrVolumePodNotFound) || errors.Is(err, kube.ErrVolumeWorkloadNotFound) {
		writeReadError(w, http.StatusNotFound, metav1.StatusReasonNotFound, "requested resource was not found")
		return
	}
	var failure *kube.HealthReadError
	if errors.As(err, &failure) && failure.Reason == volumehealth.AccessDenied {
		writeReadError(w, http.StatusForbidden, metav1.StatusReasonForbidden, "volume context access is denied")
		return
	}
	writeReadError(w, http.StatusServiceUnavailable, metav1.StatusReasonServiceUnavailable, "current volume context is unavailable")
}

func (h *Handler) configureVolumeResolver(ctx context.Context, kubeconfig string) error {
	if len(h.opts.VolumeNamespaces) == 0 {
		return nil
	}
	config, err := kube.BuildConfig(kubeconfig, "")
	if err != nil {
		return errors.New("cannot configure volume context acquisition")
	}
	var resolver kube.VolumeResolver
	if h.opts.VolumeHealthEnabled {
		resolver, err = kube.NewHealthVolumeResolver(ctx, config, h.reads.authoriseVolumeObject, h.coordinator.store.VolumeNodeUID)
	} else {
		resolver, err = kube.NewVolumeResolver(config, h.reads.authoriseVolumeObject, h.coordinator.store.VolumeNodeUID)
	}
	if err != nil {
		return errors.New("cannot configure verified volume context resolver")
	}
	h.reads.volumeResolver = resolver
	return nil
}
