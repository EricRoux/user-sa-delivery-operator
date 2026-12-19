# Testing user-sa-delivery-operator

## Automated tests

### Unit and envtest

```sh
make test
```

`envtest` starts temporary local `kube-apiserver` and `etcd` processes from `bin/k8s/`. It does not create resources in the cluster selected in kubeconfig. SMTP unit tests start a local TCP server and exercise a real SMTP session.

### End-to-end

```sh
make test-e2e
```

The E2E suite creates a dedicated Kind cluster named `user-sa-delivery-operator-test-e2e`. It builds and loads the operator image, deploys the operator and MailHog, creates ConfigMaps and ServiceAccounts, and verifies email delivery through the MailHog API. It then removes the namespace and Kind cluster and leaves the original kubectl context selected.

The scenarios are implemented in `test/e2e/e2e_test.go`; image build and Kind setup are in `test/e2e/e2e_suite_test.go`.

If an interrupted run leaves the test cluster behind:

```sh
make cleanup-test-e2e
```

## Manual test in a Kind cluster

The following guide uses:

- a local Kind cluster named `<your-kind-cluster>`;
- kubectl context: `kind-<your-kind-cluster>`;
- test namespace: `user-sa-delivery-operator-system`;
- MailHog for SMTP and email inspection.

Replace `<your-kind-cluster>` with your actual cluster name before running the commands. The namespace must be dedicated to this test because the cleanup step deletes it.

### 1. Build and deploy

```sh
export KIND_CLUSTER=<your-kind-cluster>
export IMG=ericroux/user-sa-delivery-operator:v0.1.2
export NS=user-sa-delivery-operator-system

kubectl config use-context "kind-$KIND_CLUSTER"
kubectl get nodes

make docker-build IMG="$IMG"
kind load docker-image "$IMG" --name "$KIND_CLUSTER"
make deploy IMG="$IMG"

kubectl wait --for=condition=Available \
  deployment/user-sa-delivery-operator-controller-manager \
  -n "$NS" --timeout=3m
kubectl get pods -n "$NS"
```

Set a meaningful cluster name and, if recipients need access from outside the cluster, a reachable API endpoint:

```sh
kubectl patch deployment user-sa-delivery-operator-controller-manager -n "$NS" --type=json -p='[
  {"op":"replace","path":"/spec/template/spec/containers/0/env/4/value","value":"<cluster-name>"},
  {"op":"replace","path":"/spec/template/spec/containers/0/env/3/value","value":"https://<api-endpoint>"}
]'
```

The numeric env indexes correspond to `CLUSTER_NAME` and `KUBE_API_SERVER` in `config/manager/manager.yaml`. Confirm them with `kubectl get deployment ... -o yaml` before applying the patch, or set the values through Helm instead.

### 2. Deploy MailHog

```sh
kubectl apply -f - <<'EOF'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: mailhog
  namespace: user-sa-delivery-operator-system
spec:
  replicas: 1
  selector:
    matchLabels:
      app: mailhog
  template:
    metadata:
      labels:
        app: mailhog
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 1000
        runAsGroup: 1000
        seccompProfile:
          type: RuntimeDefault
      containers:
      - name: mailhog
        image: mailhog/mailhog:v1.0.1
        ports:
        - containerPort: 1025
        - containerPort: 8025
        securityContext:
          allowPrivilegeEscalation: false
          readOnlyRootFilesystem: true
          capabilities:
            drop: ["ALL"]
        volumeMounts:
        - name: tmp
          mountPath: /tmp
      volumes:
      - name: tmp
        emptyDir: {}
---
apiVersion: v1
kind: Service
metadata:
  name: mailhog
  namespace: user-sa-delivery-operator-system
spec:
  selector:
    app: mailhog
  ports:
  - name: smtp
    port: 1025
    targetPort: 1025
  - name: http
    port: 8025
    targetPort: 8025
EOF

kubectl wait --for=condition=Available deployment/mailhog -n "$NS" --timeout=3m
```

Create the SMTP ConfigMap:

```sh
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: ConfigMap
metadata:
  name: smtp-config
  namespace: user-sa-delivery-operator-system
data:
  host: mailhog
  port: "1025"
  from: sender@example.com
EOF
```

MailHog does not require `username` or `password`. Check that the operator loaded the settings:

```sh
kubectl logs deployment/user-sa-delivery-operator-controller-manager -n "$NS" --tail=100
```

### 3. Test the SMTP protocol directly

In a separate terminal, forward the SMTP and HTTP ports:

```sh
kubectl config use-context "kind-$KIND_CLUSTER"
kubectl port-forward service/mailhog 8025:8025 1025:1025 \
  -n user-sa-delivery-operator-system
```

Connect to SMTP:

```sh
nc localhost 1025
```

After the `220` greeting, enter:

```text
EHLO localhost
MAIL FROM:<sender@example.com>
RCPT TO:<smtp-check@example.com>
DATA
From: sender@example.com
To: smtp-check@example.com
Subject: SMTP protocol check
Content-Type: text/plain; charset=UTF-8

SMTP connection works
.
QUIT
```

The server should return `250` for accepted commands, `354` after `DATA`, and `221` after `QUIT`. A single dot on its own line completes the message.

Verify the message through MailHog:

```sh
curl -s http://localhost:8025/api/v2/messages
```

The MailHog UI is available at <http://localhost:8025>.

### 4. Test creation, attachment, and deletion

```sh
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: ServiceAccount
metadata:
  name: delivery-user
  namespace: user-sa-delivery-operator-system
  annotations:
    owner-email: owner@example.com
    owner-name: Ivan Ivanov
EOF
```

Check MailHog and operator logs:

```sh
curl -s http://localhost:8025/api/v2/messages
kubectl logs deployment/user-sa-delivery-operator-controller-manager -n "$NS" --tail=100
```

The creation email must contain:

- subject `[K8s Message] [<cluster-name>] ServiceAccount create` when `CLUSTER_NAME` is configured;
- recipient `owner@example.com`;
- an HTML body with the ServiceAccount and owner details;
- attachment `kubeconfig-delivery-user.yaml` containing a long-lived ServiceAccount token from the token Secret.

Delete the ServiceAccount:

```sh
kubectl delete serviceaccount delivery-user -n "$NS"
curl -s http://localhost:8025/api/v2/messages
```

A second email must have subject `ServiceAccount delete`. Deletion emails do not contain a kubeconfig attachment.

### 5. Test annotations and dynamic SMTP updates

A ServiceAccount without `owner-email`:

```sh
kubectl create serviceaccount without-owner -n "$NS"
kubectl logs deployment/user-sa-delivery-operator-controller-manager -n "$NS" --tail=100
```

The log must contain an ERROR entry `owner-email annotation is missing`; no email is sent.

Change the sender and create another ServiceAccount:

```sh
kubectl patch configmap smtp-config -n "$NS" \
  --type=merge -p '{"data":{"from":"updated-sender@example.com"}}'

kubectl apply -f - <<'EOF'
apiVersion: v1
kind: ServiceAccount
metadata:
  name: updated-delivery-user
  namespace: user-sa-delivery-operator-system
  annotations:
    owner-email: owner@example.com
    owner-name: Ivan Ivanov
EOF
```

The next creation email must use `updated-sender@example.com` without an operator Pod restart.

### 6. Test Dashboard URL behavior

Set `KUBE_DASHBOARD_URL` on the operator Deployment. A new creation email then contains the Dashboard link and instructions to use the attached kubeconfig. With an empty value, the template omits this Dashboard section.

### 7. Test the web interface and resend

In another terminal, forward the Web UI Service:

```sh
kubectl config use-context "kind-$KIND_CLUSTER"
kubectl port-forward service/user-sa-delivery-operator-web-ui 8080:80 \
  -n user-sa-delivery-operator-system
```

Open <http://localhost:8080>. The page lists ServiceAccounts with owner annotations in the target namespace. Click **Resend kubeconfig** for `updated-delivery-user` and verify a new email and attachment in MailHog. Each resend reuses the existing long-lived token Secret or creates one if it is missing.

The page has no authentication and never displays token or kubeconfig contents.

### 8. Test namespace isolation

```sh
kubectl apply -f - <<'EOF'
apiVersion: v1
kind: ServiceAccount
metadata:
  name: outside-delivery-user
  namespace: default
  annotations:
    owner-email: owner@example.com
    owner-name: Outside User
EOF
```

No email for `outside-delivery-user` should appear in MailHog. Verify RBAC:

```sh
kubectl auth can-i list serviceaccounts \
  --as=system:serviceaccount:user-sa-delivery-operator-system:user-sa-delivery-operator-controller-manager \
  -n default
```

The expected answer is `no`.

### 9. Test SMTP retry behavior

Point the operator to an unavailable server:

```sh
kubectl patch configmap smtp-config -n "$NS" \
  --type=merge -p '{"data":{"host":"smtp-unavailable"}}'
kubectl create serviceaccount smtp-retry-user -n "$NS" \
  --dry-run=client -o yaml | \
  kubectl annotate --local -f - owner-email=owner@example.com -o yaml | \
  kubectl apply -f -
```

The operator log must contain `Failed to send ServiceAccount notification` and reconciliation retries. Restore MailHog:

```sh
kubectl patch configmap smtp-config -n "$NS" \
  --type=merge -p '{"data":{"host":"mailhog"}}'
```

A later retry must deliver the email for `smtp-retry-user`.

### 10. Cleanup

Stop all `kubectl port-forward` commands with `Ctrl+C`, then run:

```sh
kubectl delete serviceaccount outside-delivery-user -n default --ignore-not-found
make undeploy
```

This removes the operator and the test namespace, including MailHog, ConfigMaps, and test ServiceAccounts. The Kind cluster itself remains available.
