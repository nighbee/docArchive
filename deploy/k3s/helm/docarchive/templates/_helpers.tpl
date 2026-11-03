{{/* Общие хелперы: имена, метки, образы, storageClass, GPU-толерации. */}}
{{- define "docarchive.name" -}}docarchive{{- end -}}
{{- define "docarchive.fullname" -}}{{ .Release.Name }}{{- end -}}
{{- define "docarchive.namespace" -}}{{ .Values.namespace | default .Release.Namespace }}{{- end -}}

{{- define "docarchive.labels" -}}
app.kubernetes.io/name: {{ include "docarchive.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Values.global.imageTag | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "docarchive.image" -}}
{{- $tag := .Values.global.imageTag -}}
{{- $img := printf "%s:%s" .image $tag -}}
{{- if .Values.global.registry }}{{ printf "%s/%s" .Values.global.registry $img }}{{ else }}{{ $img }}{{ end }}
{{- end -}}

{{- define "docarchive.storageClass" -}}
{{- if .Values.global.storageClass }}storageClassName: {{ .Values.global.storageClass | quote }}{{- end -}}
{{- end -}}

{{- define "docarchive.env" -}}
- name: APP_ENV
  value: {{ .Values.global.env | quote }}
- name: DATABASE_URL
  valueFrom: { secretKeyRef: { name: {{ .Values.secrets.db | quote }}, key: url } }
- name: S3_ENDPOINT
  value: "minio:9000"
- name: S3_ACCESS_KEY
  valueFrom: { secretKeyRef: { name: {{ .Values.secrets.s3 | quote }}, key: access-key } }
- name: S3_SECRET_KEY
  valueFrom: { secretKeyRef: { name: {{ .Values.secrets.s3 | quote }}, key: secret-key } }
- name: S3_BUCKET
  value: "docarchive"
- name: OCR_BASE_URL
  value: "http://ocr:8866"
- name: LLM_BASE_URL
  value: {{ if .Values.vllm.enabled }}"http://vllm:8000/v1"{{ else }}"http://ollama:11434/v1"{{ end }}
- name: JWT_KID
  valueFrom: { secretKeyRef: { name: {{ .Values.secrets.jwt | quote }}, key: kid } }
{{- if .Values.redis.enabled }}
- name: REDIS_URL
  value: "redis://redis:6379/0"
{{- end -}}
{{- if .Values.ldap.enabled }}
- name: LDAP_ADDR
  value: {{ .Values.ldap.addr | quote }}
- name: LDAP_BASE_DN
  value: {{ .Values.ldap.baseDN | quote }}
{{- end -}}
{{- end -}}
