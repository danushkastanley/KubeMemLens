{{- define "kube-memlens.image" -}}
{{- if .Values.image.digest -}}
{{- if not (regexMatch "^sha256:[a-f0-9]{64}$" .Values.image.digest) -}}
{{- fail "image.digest must be an exact sha256 digest" -}}
{{- end -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) -}}
{{- end -}}
{{- end -}}

{{/*
The workloads go into namespace.name, which need not be the release namespace.
Helm creates only the release namespace, so a missing target would otherwise
surface as a bare "namespace not found" halfway through the install.
lookup returns nothing without a cluster, so the check runs only when
kube-system is visible; helm template and client dry runs are unaffected.
*/}}
{{- define "kube-memlens.requireNamespace" -}}
{{- $target := .Values.namespace.name -}}
{{- if and (not .Values.namespace.create) (ne $target .Release.Namespace) -}}
{{- if and (lookup "v1" "Namespace" "" "kube-system") (not (lookup "v1" "Namespace" "" $target)) -}}
{{- fail (printf "namespace.name is %q, but that namespace does not exist and the release namespace is %q. Install with --namespace %s --create-namespace, or set namespace.name=%s, or set namespace.create=true." $target .Release.Namespace $target .Release.Namespace) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Who creates the serving CA, certificate and key: the chart while it renders, or
the certificate bootstrap Job in the cluster. Values stored by an older release
have no source and keep the chart.
*/}}
{{- define "kube-memlens.tlsSource" -}}
{{- .Values.extensionTLS.source | default "chart" -}}
{{- end -}}

{{/*
The bootstrap keeps its Secret under its own name. Helm deletes the
chart-rendered Secret when a release switches source, and the collector must
already have the other one to mount.
*/}}
{{- define "kube-memlens.tlsSecretName" -}}
{{- if eq (include "kube-memlens.tlsSource" .) "bootstrap" -}}
{{- printf "%s-bootstrap" .Values.extensionTLS.secretName -}}
{{- else -}}
{{- .Values.extensionTLS.secretName -}}
{{- end -}}
{{- end -}}

{{/*
Scheduled rotation of the serving certificate. Values stored by an older
release have no rotation block; they get the defaults.
*/}}
{{- define "kube-memlens.certRotationEnabled" -}}
{{- $rotation := .Values.extensionTLS.rotation | default dict -}}
{{- ne (toString (get $rotation "enabled")) "false" -}}
{{- end -}}

{{- define "kube-memlens.certRotationSchedule" -}}
{{- $rotation := .Values.extensionTLS.rotation | default dict -}}
{{- get $rotation "schedule" | default "23 3 * * 0" -}}
{{- end -}}

{{/*
Pull secrets for every Pod that runs the project image. Values stored by an
older release have none.
*/}}
{{- define "kube-memlens.imagePullSecrets" -}}
{{- with .Values.image.pullSecrets -}}
imagePullSecrets:
{{- toYaml . | nindent 2 }}
{{- end -}}
{{- end -}}

{{/*
The agent's Go soft heap limit: 65% of its memory limit, in MiB. Empty when
the limit is absent or not a whole number of Mi or Gi. Deriving it keeps the
two from disagreeing when an operator raises the limit. The Go runtime lets
the process grow to this figure before it collects harder, so it sets the
working set: at 90% both components ran at about 82% of their limits in the
5,000-container profile, over its 70% budget, and at 65% at about 62%.
*/}}
{{- define "kube-memlens.agentGoMemLimit" -}}
{{- include "kube-memlens.goMemLimit" .Values.agent.resources -}}
{{- end -}}

{{/*
The collector's Go soft heap limit, derived the same way. Accepting a post or
answering a read allocates several times what the collector keeps, so without
it the runtime can let the heap pass the container limit between collections.
*/}}
{{- define "kube-memlens.collectorGoMemLimit" -}}
{{- include "kube-memlens.goMemLimit" .Values.collector.resources -}}
{{- end -}}

{{- define "kube-memlens.goMemLimit" -}}
{{- $limit := dig "limits" "memory" "" . | toString -}}
{{- if regexMatch "^[0-9]+Mi$" $limit -}}
{{- printf "%dMiB" (div (mul (trimSuffix "Mi" $limit | int64) 65) 100) -}}
{{- else if regexMatch "^[0-9]+Gi$" $limit -}}
{{- printf "%dMiB" (div (mul (trimSuffix "Gi" $limit | int64) 1024 65) 100) -}}
{{- end -}}
{{- end -}}
