package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	testNamespace      = "team-a"
	testServiceAccount = "application"
)

type sentNotification struct {
	emails     []string
	action     map[string]string
	name       string
	namespace  string
	ownerName  string
	kubeconfig []byte
}

type fakeSender struct {
	notifications []sentNotification
}

func (f *fakeSender) SendNotification(emails []string, action map[string]string, name, namespace, ownerName string, kubeconfig []byte) error {
	f.notifications = append(f.notifications, sentNotification{
		emails: emails, action: action, name: name, namespace: namespace, ownerName: ownerName, kubeconfig: kubeconfig,
	})
	return nil
}

type fakeGenerator struct{}

func (fakeGenerator) Generate(context.Context, *corev1.ServiceAccount) ([]byte, error) {
	return []byte("fresh-kubeconfig"), nil
}

func TestHandlerListsOwnersAndResendsKubeconfig(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	serviceAccount := &corev1.ServiceAccount{
		Name: testServiceAccount, Namespace: testNamespace,
		Annotations: map[string]string{
			"owner-email": "owner@example.com", "owner-name": "<script>alert(1)</script>",
		}}
	withoutOwner := &corev1.ServiceAccount{Name: "without-owner", Namespace: testNamespace}
	kubernetesClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(serviceAccount, withoutOwner).Build()
	sender := &fakeSender{}
	server := &Server{
		Client: kubernetesClient, Mailer: sender, KubeconfigGenerator: fakeGenerator{}, Namespace: testNamespace,
	}

	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, expected := range []string{testServiceAccount, "owner@example.com", "&lt;script&gt;alert(1)&lt;/script&gt;"} {
		if !strings.Contains(body, expected) {
			t.Errorf("page does not contain %q: %s", expected, body)
		}
	}
	if strings.Contains(body, "without-owner") || strings.Contains(body, "<script>alert(1)</script>") {
		t.Fatal("page contains an unannotated ServiceAccount or unescaped HTML")
	}
	if response.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("page has no Content-Security-Policy header")
	}

	form := url.Values{"namespace": {testNamespace}, "name": {testServiceAccount}}
	request := httptest.NewRequest(http.MethodPost, "/resend", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("POST status = %d, body = %s", response.Code, response.Body.String())
	}
	if len(sender.notifications) != 1 {
		t.Fatalf("sent notifications = %d", len(sender.notifications))
	}
	notification := sender.notifications[0]
	if notification.name != testServiceAccount || notification.action["eng"] != "create" ||
		string(notification.kubeconfig) != "fresh-kubeconfig" {
		t.Fatalf("unexpected notification: %#v", notification)
	}
}

func TestHandlerRejectsCrossSiteRequest(t *testing.T) {
	server := &Server{}
	request := httptest.NewRequest(http.MethodPost, "/resend", nil)
	request.Header.Set("Origin", "https://attacker.example.com")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("POST status = %d", response.Code)
	}
}

func TestHandlerRejectsAnotherNamespace(t *testing.T) {
	sender := &fakeSender{}
	server := &Server{Client: fake.NewClientBuilder().Build(), Mailer: sender, Namespace: testNamespace}
	form := url.Values{"namespace": {"team-b"}, "name": {testServiceAccount}}
	request := httptest.NewRequest(http.MethodPost, "/resend", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("POST status = %d", response.Code)
	}
	if len(sender.notifications) != 0 {
		t.Fatal("notification was sent for another namespace")
	}
}
