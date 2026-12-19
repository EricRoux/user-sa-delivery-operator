# user-sa-delivery-operator

**Язык: [English](README.md) | Русский**

Kubernetes-оператор отправляет email-уведомления при создании и удалении ServiceAccount. В письмо о создании вкладывается новый kubeconfig. Оператор работает в одном namespace, обновляет SMTP-настройки из ConfigMap без перезапуска и предоставляет небольшой web-интерфейс для повторной отправки учётных данных.

## Конфигурация

| Переменная окружения | Обязательная | По умолчанию | Назначение |
|---|---|---|---|
| `TARGET_NAMESPACE` | Да | — | Namespace отслеживаемых ServiceAccount |
| `OPERATOR_NAMESPACE` | Нет | `TARGET_NAMESPACE` | Namespace оператора и SMTP ConfigMap; должен совпадать с `TARGET_NAMESPACE` |
| `SMTP_CONFIGMAP_NAME` | Нет | `smtp-config` | Имя SMTP ConfigMap |
| `CLUSTER_NAME` | Нет | `default` | Идентификатор кластера в теме письма |
| `KUBE_API_SERVER` | Нет | In-cluster endpoint | Публичный Kubernetes API endpoint в генерируемых kubeconfig |
| `KUBE_DASHBOARD_URL` | Нет | Пусто | Ссылка на Kubernetes Dashboard в письмах о создании |
| `WEB_UI_ADDR` | Нет | `:8080` | Адрес прослушивания web-интерфейса |

Cache controller-runtime ограничен `TARGET_NAMESPACE`. ConfigMap дополнительно фильтруются через `metadata.name=<SMTP_CONFIGMAP_NAME>`, поэтому остальные ServiceAccount и ConfigMap не загружаются.

Стандартный Deployment получает `TARGET_NAMESPACE` и `OPERATOR_NAMESPACE` из `metadata.namespace` пода через Downward API.

## Аннотации ServiceAccount

| Аннотация | Обязательная | Назначение |
|---|---|---|
| `owner-email` | Да | Email получателя |
| `owner-name` | Нет | Имя владельца; по умолчанию `User` |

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

При отсутствии или пустом `owner-email` оператор пишет ERROR в лог и не отправляет письмо. Объекты из первоначального LIST при запуске не вызывают уведомления о создании.

## SMTP ConfigMap

ConfigMap создаётся в namespace оператора:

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

Ключи `host`, `port` и `from` обязательны. `username` и `password` можно не задавать для сервера без аутентификации. При поддержке сервером используется STARTTLS с TLS 1.2 или новее.

Создание, изменение и удаление обрабатываются динамически. Некорректное обновление сохраняет предыдущую валидную конфигурацию. Удаление ConfigMap очищает настройки.

## Доставка kubeconfig

Для уведомления о создании оператор создаёт долгоживущий Secret типа `kubernetes.io/service-account-token` для ServiceAccount и прикладывает YAML kubeconfig. Укажите в `KUBE_API_SERVER` API endpoint, доступный получателю. В сгенерированном файле namespace ServiceAccount используется по умолчанию.

Токен и kubeconfig не записываются в логи. Письмо использует multipart MIME с HTML-телом и base64-encoded YAML-вложением.

## Web-интерфейс

ClusterIP Service `user-sa-delivery-operator-web-ui` предоставляет одностраничный интерфейс на порту 80. Он отображает ServiceAccount с `owner-email` в целевом namespace и позволяет любому, кто имеет доступ к Service, повторно отправить новый kubeconfig сохранённому владельцу.

Для доступа с рабочей станции:

```sh
kubectl port-forward service/user-sa-delivery-operator-web-ui 8080:80 \
  -n user-sa-delivery-operator-system
```

Откройте <http://localhost:8080>. Интерфейс не показывает токены и kubeconfig и не имеет авторизации. Используйте его только в доверенной сети.

## Сборка и установка

Требуются Go 1.27.5+, Docker и kubectl; для E2E — Kind.

### Kustomize

```sh
make build
make docker-build docker-push IMG=<registry>/user-sa-delivery-operator:<tag>
make deploy IMG=<registry>/user-sa-delivery-operator:<tag>
```

По умолчанию используется `user-sa-delivery-operator-system`. После настройки SMTP и получателя примените примеры:

```sh
kubectl apply -k config/samples/
```

Удаление оператора:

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

Namespace-scoped RBAC включён по умолчанию.

## Проверка

```sh
make test
make lint
make test-e2e
helm lint charts/chart
```

Архитектура автоматических тестов и ручная проверка описаны в [TESTING.md](TESTING.md). Требования и архитектура — в [SPECIFICATION.ru.md](SPECIFICATION.ru.md).
