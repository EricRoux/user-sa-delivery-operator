# user-sa-delivery-operator

**Language: English | [Русский](README.ru.md)**

A Kubernetes operator that sends email notifications when ServiceAccounts are created or deleted. Creation emails include a newly generated kubeconfig. The operator watches one namespace, reloads SMTP settings from a ConfigMap without restarting, and provides a small web interface for resending credentials.

## Configuration

| Environment variable | Required | Default | Purpose |
|---|---|---|---|
| `TARGET_NAMESPACE` | Yes | — | Namespace containing the watched ServiceAccounts |
| `OPERATOR_NAMESPACE` | No | `TARGET_NAMESPACE` | Operator and SMTP ConfigMap namespace; must match `TARGET_NAMESPACE` |
| `SMTP_CONFIGMAP_NAME` | No | `smtp-config` | Name of the SMTP ConfigMap |
| `CLUSTER_NAME` | No | `default` | Cluster identifier included in the email subject |
| `KUBE_API_SERVER` | No | In-cluster API endpoint | Public Kubernetes API endpoint written to generated kubeconfig files |
| `KUBE_DASHBOARD_URL` | No | Empty | Kubernetes Dashboard link included in creation emails when set |
| `WEB_UI_ADDR` | No | `:8080` | Web interface listen address |

The controller-runtime cache is limited to `TARGET_NAMESPACE`. ConfigMaps are also filtered with `metadata.name=<SMTP_CONFIGMAP_NAME>`, so unrelated ServiceAccounts and ConfigMaps are not loaded.

The standard Deployment obtains `TARGET_NAMESPACE` and `OPERATOR_NAMESPACE` from the Pod's `metadata.namespace` through the Downward API.

## ServiceAccount annotations

| Annotation | Required | Purpose |
|---|---|---|
| `owner-email` | Yes | Recipient's email address |
| `owner-name` | No | Owner's display name; defaults to `User` |

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: app-sa
  namespace: user-sa-delivery-operator-system
  annotations:
    owner-email: ivan.ivanov@example.com
    owner-name: Ivan Ivanov
```

A missing or empty `owner-email` is logged at ERROR level and no email is sent. Objects found during the initial LIST at operator startup do not produce creation notifications.

## SMTP ConfigMap

Create the ConfigMap in the operator namespace:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: smtp-config
  namespace: user-sa-delivery-operator-system
data:
  host: smtp.example.com
  port: "587"
  username: sender@example.com
  password: "<password>"
  from: sender@example.com
```

The `host`, `port`, and `from` keys are required. `username` and `password` can be omitted for an SMTP server without authentication. STARTTLS with TLS 1.2 or newer is used when supported by the server.

Creation, updates, and deletion are processed dynamically. Invalid updates preserve the previous valid configuration. Deleting the ConfigMap clears the SMTP configuration.

## Kubeconfig delivery

For each creation notification, the operator creates a long-lived `kubernetes.io/service-account-token` Secret for the ServiceAccount and attaches a YAML kubeconfig to the email. Set `KUBE_API_SERVER` to an API endpoint reachable by the recipient. The generated file uses the ServiceAccount namespace as its default namespace.

The token and kubeconfig are never written to operator logs. SMTP delivery uses a multipart MIME message with an HTML body and a base64-encoded YAML attachment.

## Web interface

The `user-sa-delivery-operator-web-ui` ClusterIP Service exposes a single-page interface on port 80. It lists ServiceAccounts with `owner-email` annotations in the target namespace and allows anyone who can reach the Service to resend a fresh kubeconfig to the stored owner address.

Access it from a workstation with:

```sh
kubectl port-forward service/user-sa-delivery-operator-web-ui 8080:80 \
  -n user-sa-delivery-operator-system
```

Then open <http://localhost:8080>. The interface does not display tokens or kubeconfig contents and has no authentication by design. Keep it on a trusted network.

## Build and deploy

Requirements: Go 1.27.5+, Docker, kubectl, and Kind for E2E tests.

### Kustomize

```sh
make build
make docker-build docker-push IMG=<registry>/user-sa-delivery-operator:<tag>
make deploy IMG=<registry>/user-sa-delivery-operator:<tag>
```

The default namespace is `user-sa-delivery-operator-system`. After configuring the SMTP endpoint and recipient, apply the examples:

```sh
kubectl apply -k config/samples/
```

Remove the operator with:

```sh
make undeploy
```

### Helm

```sh
helm install user-sa-delivery-operator ./charts/chart \
  --namespace user-sa-delivery-operator-system --create-namespace \
  --set manager.image.repository=<registry>/user-sa-delivery-operator \
  --set manager.image.tag=<tag> \
  --set manager.envOverrides.CLUSTER_NAME=<cluster-name> \
  --set manager.envOverrides.KUBE_API_SERVER=<public-api-endpoint> \
  --set manager.envOverrides.KUBE_DASHBOARD_URL=<dashboard-url>
```

The chart uses namespace-scoped RBAC by default.

## Verification

```sh
make test       # Unit and envtest tests
make lint       # golangci-lint
make test-e2e   # Isolated Kind cluster, MailHog, SMTP, and end-to-end scenarios
helm lint charts/chart
```

See [TESTING.md](TESTING.md) for the test architecture and a manual test guide. The architecture and requirements are described in [SPECIFICATION.md](SPECIFICATION.md).
