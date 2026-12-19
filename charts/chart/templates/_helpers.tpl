{{/*
Expand the name of the chart.
*/}}
{{- define "user-sa-delivery-operator.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "user-sa-delivery-operator.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Namespace for generated references.
Always uses the Helm release namespace.
*/}}
{{- define "user-sa-delivery-operator.namespaceName" -}}
{{- .Release.Namespace }}
{{- end }}

{{/*
Resource name with proper truncation for Kubernetes 63-character limit.
Takes a dict with:
  - .suffix: Resource name suffix (e.g., "metrics", "webhook")
  - .context: Template context (root context with .Values, .Release, etc.)
Dynamically calculates safe truncation to ensure total name length <= 63 chars.
*/}}
{{- define "user-sa-delivery-operator.resourceName" -}}
{{- $fullname := include "user-sa-delivery-operator.fullname" .context }}
{{- $suffix := .suffix }}
{{- $maxLen := sub 62 (len $suffix) | int }}
{{- if gt (len $fullname) $maxLen }}
{{- printf "%s-%s" (trunc $maxLen $fullname | trimSuffix "-") $suffix | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" $fullname $suffix | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}

{{/*
ServiceAccount name to use.
When enabled, use the chart's ServiceAccount name.
When disabled, serviceAccount.name must be set; use "default" to pick the namespace default ServiceAccount.
*/}}
{{- define "user-sa-delivery-operator.serviceAccountName" -}}
{{- if .Values.serviceAccount.enabled }}
{{- include "user-sa-delivery-operator.resourceName" (dict "suffix" "controller-manager" "context" .) }}
{{- else }}
{{- required "serviceAccount.name is required when serviceAccount.enabled=false (set name: default explicitly to use the namespace default ServiceAccount)" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Return the configured WEB_UI_ADDR value.
It is read from manager.envOverrides, then manager.env, and defaults to :<manager.webUI.port>.
*/}}
{{- define "user-sa-delivery-operator.webUIAddr" -}}
{{- $addr := printf ":%v" .Values.manager.webUI.port -}}
{{- range .Values.manager.env -}}
{{- if eq .name "WEB_UI_ADDR" -}}{{ $addr = .value }}{{- end -}}
{{- end -}}
{{- if and (kindIs "map" .Values.manager.envOverrides) (hasKey .Values.manager.envOverrides "WEB_UI_ADDR") -}}
{{- $addr = index .Values.manager.envOverrides "WEB_UI_ADDR" -}}
{{- end -}}
{{- $addr -}}
{{- end -}}

{{/*
Return the numeric port extracted from WEB_UI_ADDR.
*/}}
{{- define "user-sa-delivery-operator.webUIPort" -}}
{{- $addr := include "user-sa-delivery-operator.webUIAddr" . -}}
{{- regexFind "[0-9]+$" $addr | default "8080" -}}
{{- end -}}

{{/*
Return the name of the SMTP ConfigMap the operator watches.
It is read from manager.envOverrides, then manager.env, and defaults to smtp-config.
*/}}
{{- define "user-sa-delivery-operator.smtpConfigMapName" -}}
{{- $name := "smtp-config" -}}
{{- range .Values.manager.env -}}
{{- if eq .name "SMTP_CONFIGMAP_NAME" -}}{{ $name = .value }}{{- end -}}
{{- end -}}
{{- if and (kindIs "map" .Values.manager.envOverrides) (hasKey .Values.manager.envOverrides "SMTP_CONFIGMAP_NAME") -}}
{{- $name = index .Values.manager.envOverrides "SMTP_CONFIGMAP_NAME" -}}
{{- end -}}
{{- $name -}}
{{- end -}}

{{/*
Return the container path to the SMTP CA certificate.
When smtp.tls.caCertSecret is set, the certificate is mounted under /etc/smtp/certs.
*/}}
{{- define "user-sa-delivery-operator.smtpCACertPath" -}}
{{- if .Values.smtp.tls.caCertSecret -}}
{{- printf "/etc/smtp/certs/%s" .Values.smtp.tls.caCertKey -}}
{{- else -}}
{{- .Values.smtp.tls.caCertPath -}}
{{- end -}}
{{- end -}}
