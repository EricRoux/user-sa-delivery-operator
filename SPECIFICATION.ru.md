# Спецификация user-sa-delivery-operator

**Язык: [English](SPECIFICATION.md) | Русский**

## 1. Общее описание

`user-sa-delivery-operator` — оператор Kubernetes на Go, созданный с помощью Kubebuilder v4.16.0. Он отслеживает ServiceAccount в одном namespace и отправляет email-уведомления при их создании и удалении. В письмо о создании вкладывается сгенерированный kubeconfig. SMTP-настройки загружаются из отслеживаемого ConfigMap и обновляются без перезапуска оператора.

Одностраничный web-интерфейс отображает владельцев аннотированных ServiceAccount и позволяет повторно отправить новый kubeconfig на сохранённый email.

## 2. Технологический стек

| Компонент | Версия или инструмент |
|---|---|
| Язык | Go 1.27.5 |
| Контроллеры | controller-runtime v0.25.3 |
| Kubernetes API | k8s.io/api, k8s.io/apimachinery, k8s.io/client-go v0.37.0 |
| Тесты | Ginkgo v2.27.4, Gomega v1.39.0, envtest, Go HTTP tests |
| SMTP | Go `net/smtp`, STARTTLS, multipart MIME |
| Манифесты | Kustomize v5.8.1 |
| Helm | Chart в `charts/chart` |
| Образ | Go 1.27.5 builder и `gcr.io/distroless/static:nonroot` |

## 3. Структура проекта

```text
cmd/main.go                              Запуск менеджера и инициализация зависимостей
internal/config/smtp.go                  Потокобезопасная SMTP-конфигурация
internal/controller/                     Контроллеры ServiceAccount и ConfigMap
internal/kubeconfig/generator.go         Долгоживущий токен Secret ServiceAccount и генерация kubeconfig
internal/smtp/mailer.go                  SMTP-доставка и MIME-вложения
internal/smtp/templates/                 HTML-шаблоны писем
internal/webui/server.go                 Web-интерфейс и повторная отправка
internal/webui/templates/index.html      Шаблон web-страницы
config/default/                          Kustomize-оверлей
config/manager/                          Deployment и Service Web UI
config/rbac/                             Namespace-scoped RBAC
config/samples/                          Примеры ConfigMap и ServiceAccount
charts/chart/                            Helm chart
test/e2e/                                E2E-тесты в Kind с MailHog
```

Собственные CRD не используются.

## 4. Работа в одном namespace

Оператор запускается в namespace `N`, отслеживает ServiceAccount только в `N` и читает один SMTP ConfigMap из того же namespace.

Cache менеджера использует:

- `DefaultNamespaces` со значением `TARGET_NAMESPACE`;
- field selector ConfigMap `metadata.name=<SMTP_CONFIGMAP_NAME>`;
- `LeaderElectionNamespace=TARGET_NAMESPACE`.

Это ограничивает LIST/WATCH-запросы и содержимое cache только необходимыми объектами, снижая нагрузку на API-сервер и etcd.

ClusterRole привязывается через namespaced RoleBinding. Разрешения: `get`, `list`, `watch` для ServiceAccount и ConfigMap, `create` и `get` для Secret. Helm chart по умолчанию создаёт Role.

## 5. Конфигурация

| Переменная | Обязательная | По умолчанию | Назначение |
|---|---|---|---|
| `TARGET_NAMESPACE` | Да | — | Namespace отслеживаемых ServiceAccount |
| `OPERATOR_NAMESPACE` | Нет | `TARGET_NAMESPACE` | Namespace оператора и ConfigMap; должен совпадать с `TARGET_NAMESPACE` |
| `SMTP_CONFIGMAP_NAME` | Нет | `smtp-config` | Имя SMTP ConfigMap |
| `CLUSTER_NAME` | Нет | `default` | Идентификатор кластера в теме письма |
| `KUBE_API_SERVER` | Нет | In-cluster endpoint | Публичный API endpoint в kubeconfig |
| `KUBE_DASHBOARD_URL` | Нет | Пусто | Ссылка на Dashboard в письме о создании |
| `WEB_UI_ADDR` | Нет | `:8080` | Адрес прослушивания Web UI |
| `SMTP_CA_CERT_PATH` | Нет | Пусто | Пути к PEM-сертификатам CA, доверенным для SMTP STARTTLS, через запятую |
| `SMTP_TLS_INSECURE` | Нет | `false` | При `true` отключает проверку сертификата SMTP (не рекомендуется) |

Kustomize Deployment получает namespace через Downward API. Helm позволяет переопределить все переменные.

## 6. Контроллер ServiceAccount

Файл: `internal/controller/serviceaccount_controller.go`.

### 6.1. Аннотации владельца

| Аннотация | Обязательная | Назначение |
|---|---|---|
| `owner-email` | Да | Email получателя |
| `owner-name` | Нет | Имя владельца; по умолчанию `User` |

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

При отсутствии или пустом `owner-email` оператор записывает ERROR в лог и пропускает отправку без ошибки реконсиляции.

### 6.2. Обработка событий

1. Cache и предикаты отбрасывают события вне `TARGET_NAMESPACE`.
2. Объекты первоначального LIST пропускаются, чтобы не отправлять создание для уже существовавших ServiceAccount.
3. При создании контроллер читает ServiceAccount и генерирует kubeconfig.
4. Обновления обновляют in-memory snapshot аннотаций, но не вызывают письмо.
5. Событие удаления сохраняет аннотации до исчезновения объекта из API.
6. При реконсиляции удаления письмо формируется из snapshot.
7. Отсутствующий email логируется, событие пропускается.
8. Ошибки SMTP, создания токен Secret и генерации kubeconfig возвращаются controller-runtime для повтора с backoff.
9. После успешной обработки или явного пропуска snapshot удаления удаляется из памяти.

Snapshots хранятся только в памяти процесса. Сбой процесса может привести к потере события, прочитанного из watch, но ещё не отправленного.

## 7. Генерация kubeconfig

Файл: `internal/kubeconfig/generator.go`.

При создании и повторной отправке через Web UI оператор:

1. Создаёт Secret типа `kubernetes.io/service-account-token` с аннотацией `kubernetes.io/service-account.name=<ServiceAccount>`, если он ещё не существует. Начиная с Kubernetes 1.24, такие Secrets не создаются автоматически; ручное создание запрашивает у control plane долгоживущий токен.
2. Ожидает появления поля `token` в Secret.
3. При повторной отправке использует существующий токен Secret.
4. Использует `KUBE_API_SERVER`, если задан, иначе `rest.Config.Host`.
5. Встраивает CA из REST-конфигурации, при необходимости читая CA-файл ServiceAccount оператора.
6. Устанавливает текущий контекст и namespace ServiceAccount.
7. Сериализует kubeconfig в YAML через `clientcmd`.

Токены и содержимое kubeconfig не логируются. Для письма о создании вложение обязательно; письмо об удалении не содержит учётных данных.

## 8. Контроллер SMTP ConfigMap

Файл: `internal/controller/configmap_controller.go`.

Отслеживается только `SMTP_CONFIGMAP_NAME` в `OPERATOR_NAMESPACE`.

| Ключ | Обязательный | Назначение |
|---|---|---|
| `host` | Да | SMTP-сервер |
| `port` | Да | TCP-порт от 1 до 65535 |
| `username` | Нет | Имя пользователя SMTP |
| `password` | Нет | Пароль SMTP |
| `from` | Да | Email отправителя |

Валидные изменения немедленно обновляют потокобезопасный `ConfigManager`. Некорректные возвращают ошибку и сохраняют предыдущую конфигурацию. Удаление ConfigMap очищает настройки; отправки будут повторяться после восстановления валидной конфигурации.

## 9. Формирование и отправка писем

Файлы: `internal/smtp/mailer.go`, `internal/smtp/templates/`.

### 9.1. HTML-шаблоны

`serviceaccount_created.html` и `serviceaccount_deleted.html` встраиваются через `go:embed` и рендерятся с `html/template`, который экранирует аннотации и другие значения.

Шаблон создания упоминает вложенный kubeconfig. При заполненной `KUBE_DASHBOARD_URL` он также содержит ссылку на Dashboard и инструкцию по авторизации. При пустом значении раздел Dashboard отсутствует.

### 9.2. Тема

```text
[K8s Message] [<CLUSTER_NAME>] ServiceAccount create
[K8s Message] [<CLUSTER_NAME>] ServiceAccount delete
```

### 9.3. MIME и SMTP

- Используется `multipart/mixed`.
- Первая часть — HTML в UTF-8.
- Письмо о создании содержит `kubeconfig-<serviceaccount>.yaml` в base64 как `application/x-yaml`.
- Таймаут подключения и SMTP-сессии — 15 секунд.
- Семафор разрешает пять одновременных отправок, ожидание слота — до 30 секунд.
- При поддержке сервером используется STARTTLS с TLS 1.2 или новее.
- При заполненном `username` применяется `smtp.PlainAuth`.
- Адреса отправителя и получателей проверяются до подключения.

## 10. Web-интерфейс

Файлы: `internal/webui/server.go`, `internal/webui/templates/index.html`, `config/manager/web-ui-service.yaml`.

Web UI слушает `WEB_UI_ADDR` и доступен через ClusterIP Service `user-sa-delivery-operator-web-ui` на порту 80.

### 10.1. Главная страница

`GET /` отображает ServiceAccount целевого namespace с непустым `owner-email`: имя ServiceAccount, владельца и email. Все значения экранируются через `html/template`.

### 10.2. Повторная отправка

`POST /resend` принимает поля формы `namespace` и `name`. Namespace должен совпадать с целевым. Сервер:

1. Ограничивает тело запроса 4096 байтами.
2. Читает ServiceAccount через namespaced cache.
3. Проверяет наличие `owner-email`.
4. Использует существующий долгоживущий токен Secret или создаёт новый, затем генерирует kubeconfig.
5. Отправляет письмо сохранённому владельцу.
6. Перенаправляет на `/?sent=1` после успеха.

Авторизация намеренно отсутствует. HTTP-ответы не содержат токены или kubeconfig. Service имеет тип ClusterIP и должен оставаться в доверенной сети. Любой, кто имеет к нему доступ, может видеть данные владельцев и инициировать отправку писем.

HTTP-сервер имеет таймауты, security headers и graceful shutdown. Он работает независимо от leader election на всех репликах.

## 11. Установка

### 11.1. Kustomize

```sh
make docker-build docker-push IMG=ericroux/user-sa-delivery-operator:<tag>
make deploy IMG=ericroux/user-sa-delivery-operator:<tag>
```

Namespace по умолчанию: `user-sa-delivery-operator-system`.

### 11.2. Helm

Chart находится в `charts/chart` и содержит Deployment, ServiceAccount, RBAC, metrics-ресурсы и Service Web UI.

```sh
helm install user-sa-delivery-operator ./charts/chart \
  --namespace user-sa-delivery-operator-system --create-namespace \
  --set manager.image.repository=ericroux/user-sa-delivery-operator \
  --set manager.image.tag=<tag>
```

Namespace-scoped RBAC включён по умолчанию. Переменные задаются через `manager.env` или `manager.envOverrides`.

## 12. Тестирование

### 12.1. Unit и envtest

```sh
make test
```

Проверяются аннотации, имя по умолчанию, создание и удаление, отсутствие email, повторы после ошибок, ConfigMap, SMTP и MIME-вложения, kubeconfig, Web UI, экранирование HTML, повторная отправка и ограничение namespace.

### 12.2. End-to-end

```sh
make test-e2e
```

Тест создаёт изолированный Kind-кластер и MailHog, проверяет готовность оператора, письма о создании и удалении, динамический ConfigMap, отсутствие аннотации и изоляцию namespace. После теста кластер удаляется.

`TESTING.md` содержит ручную инструкцию для тестирования в произвольном Kind-кластере, включая прямую SMTP-сессию через `nc` и проверку через MailHog.

### 12.3. Helm

```sh
helm lint charts/chart
helm template test-release charts/chart --namespace team-a
```

## 13. Процесс разработки

Ветка `main` защищена в GitHub: прямые пуши запрещены, любые изменения вносятся через feature-ветки и pull request.

Типичный flow:

1. Создать feature-ветку от `main`:
   ```sh
   git checkout -b feature/<short-description>
   ```
2. Внести изменения, локально запустить `make lint` и `make test`.
3. Запушить ветку и открыть pull request в `main`.
4. Дождаться прохождения обязательных проверок GitHub Actions (lint, unit tests, e2e, Helm).
5. Слить только после ревью и зелёного CI.

Это правило распространяется на все изменения в репозитории: код, манифесты, Helm chart, документацию и CI workflows.
