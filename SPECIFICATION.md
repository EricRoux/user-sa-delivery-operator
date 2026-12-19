# user-sa-delivery-operator specification

**Language: English | [Русский](SPECIFICATION.ru.md)**

## 1. Overview

`user-sa-delivery-operator` is a Kubebuilder v4.16.0 operator written in Go. It watches core Kubernetes ServiceAccounts in one namespace and sends email notifications when they are created or deleted. Creation emails contain a generated kubeconfig attachment. SMTP settings are loaded from a watched ConfigMap and can change without an operator restart.

The operator also exposes a single-page web interface that lists annotated ServiceAccount owners and resends newly generated kubeconfig files to their stored email addresses.

## 2. Technology stack

| Component | Version or tool |
|---|---|
| Language | Go 1.27.5 |
| Controller framework | controller-runtime v0.25.3 |
| Kubernetes API | k8s.io/api, k8s.io/apimachinery, k8s.io/client-go v0.37.0 |
| Tests | Ginkgo v2.27.4, Gomega v1.39.0, envtest, Go HTTP tests |
| SMTP | Go `net/smtp`, STARTTLS, multipart MIME |
| Manifests | Kustomize v5.8.1 |
| Helm | Chart in `charts/chart` |
| Container image | Go 1.27.5 builder and `gcr.io/distroless/static:nonroot` |

## 3. Project structure

```text
cmd/main.go                              Manager startup and dependency wiring
internal/config/smtp.go                  Thread-safe SMTP configuration
internal/controller/                     ServiceAccount and ConfigMap controllers
internal/kubeconfig/generator.go         Long-lived ServiceAccount token Secret and kubeconfig generation
internal/smtp/mailer.go                  SMTP delivery and MIME attachments
internal/smtp/templates/                 HTML email templates
internal/webui/server.go                 Unauthenticated web interface and resend endpoint
internal/webui/templates/index.html      Web page template
config/default/                          Kustomize overlay
config/manager/                          Deployment and Web UI Service
config/rbac/                             Namespace-scoped RBAC binding
config/samples/                          Example ConfigMap and ServiceAccount
charts/chart/                            Helm chart
test/e2e/                                Kind and MailHog end-to-end tests
```

The operator has no custom CRDs.

## 4. Namespace-scoped architecture

The operator runs in namespace `N`, watches ServiceAccounts only in `N`, and watches one SMTP ConfigMap in the same namespace.

The manager cache uses:

- `DefaultNamespaces` with `TARGET_NAMESPACE` for every watched type;
- a ConfigMap field selector `metadata.name=<SMTP_CONFIGMAP_NAME>`;
- `LeaderElectionNamespace=TARGET_NAMESPACE`.

This limits LIST/WATCH requests and cached objects to the required namespace and ConfigMap, reducing API server and etcd load.

The generated ClusterRole is bound with a namespaced RoleBinding. It grants `get`, `list`, and `watch` on ServiceAccounts and ConfigMaps and `create` and `get` on Secrets. The Helm chart emits a Role instead by default.

## 5. Configuration

| Environment variable | Required | Default | Behavior |
|---|---|---|---|
| `TARGET_NAMESPACE` | Yes | — | Namespace of watched ServiceAccounts |
| `OPERATOR_NAMESPACE` | No | `TARGET_NAMESPACE` | Operator and ConfigMap namespace; must equal `TARGET_NAMESPACE` |
| `SMTP_CONFIGMAP_NAME` | No | `smtp-config` | Name of the watched SMTP ConfigMap |
| `CLUSTER_NAME` | No | `default` | Identifier included in every email subject |
| `KUBE_API_SERVER` | No | In-cluster API endpoint | Server URL written to generated kubeconfig files |
| `KUBE_DASHBOARD_URL` | No | Empty | Dashboard link included in creation emails when set |
| `WEB_UI_ADDR` | No | `:8080` | Web interface listen address |
| `SMTP_CA_CERT_PATH` | No | Empty | Comma-separated paths to PEM CA certificates trusted for SMTP STARTTLS |
| `SMTP_TLS_INSECURE` | No | `false` | Set to `true` to disable SMTP TLS certificate verification (not recommended) |

The Kustomize Deployment obtains namespace values through the Downward API. Helm values can override all environment variables.

## 6. ServiceAccount controller

Source: `internal/controller/serviceaccount_controller.go`.

### 6.1. Owner annotations

| Annotation | Required | Purpose |
|---|---|---|
| `owner-email` | Yes | Notification recipient |
| `owner-name` | No | Owner display name; defaults to `User` |

Example:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: app-sa
  namespace: team-a
  annotations:
    owner-email: ivan.ivanov@example.com
    owner-name: Ivan Ivanov
```

A missing or empty `owner-email` produces an ERROR log and skips delivery without a reconciliation error.

### 6.2. Event processing

1. Events outside `TARGET_NAMESPACE` are rejected by the cache and predicates.
2. Objects from the initial LIST are ignored to avoid creation emails for pre-existing ServiceAccounts.
3. Creation reconciliation reads the ServiceAccount and requests a kubeconfig.
4. Update events refresh the in-memory annotation snapshot but do not send emails.
5. Delete events save the deleted object's annotations before the object disappears from the API.
6. Deletion reconciliation uses this snapshot to construct the email.
7. Missing recipient data is logged and skipped.
8. SMTP, token generation, and kubeconfig generation errors are returned to controller-runtime for retry with backoff.
9. Successfully processed or explicitly skipped deletion snapshots are removed from memory.

Snapshots are process-local. A process failure can lose an event that has been read from the watch but has not yet completed delivery.

## 7. Kubeconfig generation

Source: `internal/kubeconfig/generator.go`.

For creation and web-based resend operations, the operator:

1. Creates a Secret of type `kubernetes.io/service-account-token` annotated with `kubernetes.io/service-account.name=<ServiceAccount>` if it does not already exist. Kubernetes 1.24+ no longer creates these Secrets automatically; creating one manually requests a long-lived token from the control plane.
2. Polls the Secret until the `token` field is populated.
3. Reuses the existing token Secret on later resend operations.
4. Uses `KUBE_API_SERVER` as the server URL when configured; otherwise it uses the operator's `rest.Config.Host`.
5. Embeds CA data from the Kubernetes REST configuration, reading the service account CA file when necessary.
6. Sets the current context and its default namespace to the ServiceAccount namespace.
7. Serializes the result as YAML using `clientcmd`.

Tokens and kubeconfig contents are never logged. Creation emails require a non-empty kubeconfig attachment; deletion emails do not include credentials.

## 8. SMTP ConfigMap controller

Source: `internal/controller/configmap_controller.go`.

The controller watches only `SMTP_CONFIGMAP_NAME` in `OPERATOR_NAMESPACE`.

| Key | Required | Purpose |
|---|---|---|
| `host` | Yes | SMTP server hostname |
| `port` | Yes | SMTP TCP port, 1–65535 |
| `username` | No | SMTP username |
| `password` | No | SMTP password |
| `from` | Yes | Sender email address |

Valid changes update a thread-safe `ConfigManager` immediately. Invalid updates return an error and preserve the previous valid configuration. ConfigMap deletion clears the configuration, causing later sends to fail and retry until valid configuration returns.

## 9. Email rendering and delivery

Sources: `internal/smtp/mailer.go`, `internal/smtp/templates/`.

### 9.1. HTML templates

`serviceaccount_created.html` and `serviceaccount_deleted.html` are embedded with `go:embed` and rendered with `html/template`, which escapes annotations and other values.

The creation template always mentions the kubeconfig attachment. When `KUBE_DASHBOARD_URL` is non-empty, it also contains a Dashboard link and authorization instructions. An empty URL omits the Dashboard section.

### 9.2. Subject

```text
[K8s Message] [<CLUSTER_NAME>] ServiceAccount create
[K8s Message] [<CLUSTER_NAME>] ServiceAccount delete
```

### 9.3. MIME and SMTP behavior

- Messages use `multipart/mixed` MIME.
- The first part is UTF-8 HTML.
- Creation messages include `kubeconfig-<serviceaccount>.yaml` as base64-encoded `application/x-yaml`.
- SMTP sessions have a 15-second connection and session deadline.
- A semaphore allows five concurrent deliveries, with a 30-second slot acquisition timeout.
- STARTTLS with TLS 1.2 or newer is used when advertised by the server.
- `smtp.PlainAuth` is used when `username` is non-empty.
- Sender and recipient addresses are validated before connecting.

## 10. Web interface

Sources: `internal/webui/server.go`, `internal/webui/templates/index.html`, `config/manager/web-ui-service.yaml`.

The Web UI listens on `WEB_UI_ADDR` and is exposed through the `user-sa-delivery-operator-web-ui` ClusterIP Service on port 80.

### 10.1. Index page

`GET /` lists ServiceAccounts from the target namespace that have a non-empty `owner-email`. It shows the ServiceAccount name, owner name, and email. Owner names and other values are escaped by `html/template`.

### 10.2. Resend operation

`POST /resend` accepts `namespace` and `name` form fields. The namespace must match the configured target namespace. The server:

1. Limits the request body to 4096 bytes.
2. Reads the ServiceAccount through the namespaced cache.
3. Validates that `owner-email` is present.
4. Reuses the existing long-lived token Secret or creates one if necessary, then generates a kubeconfig.
5. Sends a creation-style email to the stored owner address.
6. Redirects to `/?sent=1` after successful delivery.

The interface intentionally has no authentication. It does not return tokens or kubeconfig contents in HTTP responses. The Service is ClusterIP by default and should remain limited to a trusted network. Anyone who can reach it can view owner metadata and trigger email delivery.

The HTTP server has read, write, header, and idle timeouts, security headers, and graceful shutdown. It runs independently of leader election so every replica can serve the interface.

## 11. Deployment options

### 11.1. Kustomize

```sh
make docker-build docker-push IMG=ericroux/user-sa-delivery-operator:<tag>
make deploy IMG=ericroux/user-sa-delivery-operator:<tag>
```

The default namespace is `user-sa-delivery-operator-system`.

### 11.2. Helm

The chart is located at `charts/chart`. It includes the Deployment, ServiceAccount, RBAC, metrics resources, and Web UI Service.

```sh
helm install user-sa-delivery-operator ./charts/chart \
  --namespace user-sa-delivery-operator-system --create-namespace \
  --set manager.image.repository=ericroux/user-sa-delivery-operator \
  --set manager.image.tag=<tag>
```

Namespace-scoped RBAC is enabled by default. Environment values are configured under `manager.env` or `manager.envOverrides`.

## 12. Tests

### 12.1. Unit and envtest

```sh
make test
```

Tests cover:

- owner annotations and default names;
- creation and deletion notifications;
- missing recipient logging behavior;
- retryable delivery errors;
- ConfigMap validation, updates, deletion, and filtering;
- real SMTP sessions and MIME attachments;
- kubeconfig serialization, API endpoint overrides, CA data, and token lifetime;
- Web UI rendering, HTML escaping, resend behavior, and namespace rejection.

### 12.2. End-to-end

```sh
make test-e2e
```

The suite creates an isolated Kind cluster and MailHog, then verifies manager readiness, SMTP creation/deletion emails, dynamic ConfigMap updates, missing annotations, and namespace isolation. The cluster is deleted after the run.

`TESTING.md` contains a manual Kind cluster testing guide, including a direct SMTP session with `nc` and MailHog verification.

### 12.3. Helm

```sh
helm lint charts/chart
helm template test-release charts/chart --namespace team-a
```

## 13. Development workflow

The `main` branch is protected in GitHub: direct pushes are blocked and every change must go through a feature branch and a pull request.

Typical flow:

1. Create a feature branch from `main`:
   ```sh
   git checkout -b feature/<short-description>
   ```
2. Make changes, run `make lint` and `make test` locally.
3. Push the branch and open a pull request against `main`.
4. Wait for the required GitHub Actions checks (lint, unit tests, e2e, Helm) to pass.
5. Merge only after review and green CI.

This rule applies to all repository changes: code, manifests, Helm chart, documentation, and CI workflows.
