package smtp

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/EricRoux/user-sa-delivery-operator/internal/config"
)

const (
	testActionCreate = "create"
	testActionKey    = "eng"
	testRecipient    = "owner@example.com"
	testNamespace    = "team-a"
)

func TestSendNotification(t *testing.T) {
	server := newTestSMTPServer(t)
	defer server.Close()

	manager := config.NewConfigManager()
	manager.Update(config.SMTPConfig{
		Host: "127.0.0.1", Port: server.Port(), From: "sender@example.com",
	})
	mailer := NewMailer(manager, "test-cluster", "https://dashboard.example.com", "", false)
	action := map[string]string{testActionKey: testActionCreate}

	if err := mailer.SendNotification(
		[]string{testRecipient}, action, "application", testNamespace, "Ivan Ivanov", []byte("test-kubeconfig"),
	); err != nil {
		t.Fatalf("SendNotification() error = %v", err)
	}

	select {
	case message := <-server.messages:
		for _, expected := range []string{
			"From: sender@example.com",
			"To: owner@example.com",
			"Subject: [K8s Message] [test-cluster] ServiceAccount create",
			"Ivan Ivanov!",
			"ServiceAccount <strong>application</strong>",
			"кластере <strong>test-cluster</strong>",
			"Content-Type: multipart/mixed",
			"filename=\"kubeconfig-application.yaml\"",
			"dGVzdC1rdWJlY29uZmln",
			"https://dashboard.example.com",
		} {
			if !strings.Contains(message, expected) {
				t.Errorf("message does not contain %q:\n%s", expected, message)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SMTP server did not receive a message")
	}
}

func TestSendNotificationValidatesConfigurationAndRecipient(t *testing.T) {
	mailer := NewMailer(config.NewConfigManager(), "test-cluster", "", "", false)
	action := map[string]string{testActionKey: testActionCreate}
	if err := mailer.SendNotification([]string{testRecipient}, action, "application", testNamespace, "", nil); err == nil {
		t.Fatal("SendNotification() with empty configuration returned nil error")
	}

	manager := config.NewConfigManager()
	manager.Update(config.SMTPConfig{Host: "127.0.0.1", Port: 1025, From: "sender@example.com"})
	mailer = NewMailer(manager, "test-cluster", "https://dashboard.example.com", "", false)
	if err := mailer.SendNotification([]string{"invalid"}, action, "application", testNamespace, "", nil); err == nil {
		t.Fatal("SendNotification() with invalid recipient returned nil error")
	}
	if err := mailer.SendNotification([]string{testRecipient}, action, "application", testNamespace, "", nil); err == nil {
		t.Fatal("SendNotification() without kubeconfig returned nil error")
	}
}

func TestBuildMessageOmitsEmptyDashboardURL(t *testing.T) {
	action := map[string]string{testActionKey: testActionCreate}
	message, err := buildMessage(
		"sender@example.com", []string{testRecipient}, action,
		"application", "Owner", nil, "test-cluster", "",
	)
	if err != nil {
		t.Fatalf("buildMessage() error = %v", err)
	}
	if strings.Contains(message, "Kubernetes Dashboard") {
		t.Fatal("message contains dashboard information for an empty URL")
	}
}

type testSMTPServer struct {
	listener net.Listener
	messages chan string
	closed   chan struct{}
}

func newTestSMTPServer(t *testing.T) *testSMTPServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &testSMTPServer{
		listener: listener,
		messages: make(chan string, 1),
		closed:   make(chan struct{}),
	}
	go func() {
		defer close(server.closed)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			server.handle(connection)
		}
	}()
	return server
}

func (s *testSMTPServer) Port() int {
	return s.listener.Addr().(*net.TCPAddr).Port
}

func (s *testSMTPServer) Close() {
	_ = s.listener.Close()
	<-s.closed
}

func (s *testSMTPServer) handle(connection net.Conn) {
	defer func() { _ = connection.Close() }()
	scanner := bufio.NewScanner(connection)
	_, _ = fmt.Fprint(connection, "220 localhost ESMTP\r\n")
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "EHLO"):
			_, _ = fmt.Fprint(connection, "250-localhost\r\n250-8BITMIME\r\n250 OK\r\n")
		case strings.HasPrefix(line, "HELO"), strings.HasPrefix(line, "MAIL FROM"), strings.HasPrefix(line, "RCPT TO"):
			_, _ = fmt.Fprint(connection, "250 OK\r\n")
		case line == "DATA":
			_, _ = fmt.Fprint(connection, "354 End data with <CR><LF>.<CR><LF>\r\n")
			var lines []string
			for scanner.Scan() {
				line = scanner.Text()
				if line == "." {
					break
				}
				lines = append(lines, line)
			}
			s.messages <- strings.Join(lines, "\r\n")
			_, _ = fmt.Fprint(connection, "250 OK\r\n")
		case line == "QUIT":
			_, _ = fmt.Fprint(connection, "221 Bye\r\n")
			return
		default:
			_, _ = fmt.Fprint(connection, "250 OK\r\n")
		}
	}
}
