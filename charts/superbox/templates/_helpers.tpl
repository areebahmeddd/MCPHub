{{- define "superbox.labels" -}}
app.kubernetes.io/part-of: superbox
app.kubernetes.io/instance: {{ .Release.Name | quote }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end }}

{{- define "superbox.selector" -}}
app.kubernetes.io/name: superboxd
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end }}

{{- define "superbox.beaconSelector" -}}
app.kubernetes.io/name: superbox-beacon
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end }}

{{- define "superbox.issuer" -}}
{{- .Values.issuer | default (printf "https://superboxd.%s.svc" .Release.Namespace) -}}
{{- end }}

{{- define "superbox.image" -}}
{{- $root := index . 0 -}}
{{- $name := index . 1 -}}
{{- contains "@" $name | ternary $name (printf "%s:%s" $name ($root.Values.image.tag | default $root.Chart.AppVersion)) -}}
{{- end }}

{{- define "superbox.scheduling" -}}
nodeSelector: {{- merge (dict) .Values.nodeSelector (dict "kubernetes.io/os" "linux") | toYaml | nindent 2 }}
{{- with .Values.imagePullSecrets }}
imagePullSecrets: {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.priorityClassName }}
priorityClassName: {{ . }}
{{- end }}
{{- with .Values.tolerations }}
tolerations: {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{- define "superbox.containerSecurity" -}}
runAsNonRoot: true
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: [ALL]
seccompProfile:
  type: RuntimeDefault
{{- end }}
