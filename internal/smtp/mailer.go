package smtp

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"embed"
	"encoding/base64"
	"fmt"
	"html/template"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/EricRoux/user-sa-delivery-operator/internal/config"
)

const (
	smtpTimeout        = 15 * time.Second
	maxConcurrentMails = 5
	semAcquireTimeout  = 30 * time.Second
)

//go:embed templates/*.html
var templateFiles embed.FS

var emailTemplates = template.Must(template.ParseFS(templateFiles, "templates/*.html"))

type messageData struct {
	OwnerName      string
	ServiceAccount string
	ClusterName    string
	DashboardURL   string
}

type Mailer struct {
	cfgManager         *config.ConfigManager
	clusterName        string
	dashboardURL       string
	caCertPath         string
	insecureSkipVerify bool
	sem                chan struct{}
}

func NewMailer(cm *config.ConfigManager, clusterName, dashboardURL, caCertPath string, insecureSkipVerify bool) *Mailer {
	return &Mailer{
		cfgManager:         cm,
		clusterName:        clusterName,
		dashboardURL:       dashboardURL,
		caCertPath:         caCertPath,
		insecureSkipVerify: insecureSkipVerify,
		sem:                make(chan struct{}, maxConcurrentMails),
	}
}

func validateNotification(cfg config.SMTPConfig, emails []string, action map[string]string, kubeconfig []byte) error {
	if cfg.Host == "" || cfg.Port == 0 || cfg.From == "" {
		return fmt.Errorf("SMTP configuration is not initialized")
	}
	if _, err := mail.ParseAddress(cfg.From); err != nil {
		return fmt.Errorf("invalid SMTP sender address: %w", err)
	}
	if len(emails) == 0 {
		return fmt.Errorf("email recipient list is empty")
	}
	for _, email := range emails {
		if _, err := mail.ParseAddress(email); err != nil {
			return fmt.Errorf("invalid email recipient %q: %w", email, err)
		}
	}
	if action["eng"] != "create" && action["eng"] != "delete" {
		return fmt.Errorf("unsupported ServiceAccount action %q", action["eng"])
	}
	if action["eng"] == "create" && len(kubeconfig) == 0 {
		return fmt.Errorf("kubeconfig attachment is required for ServiceAccount creation")
	}
	return nil
}

func (m *Mailer) SendNotification(emails []string, action map[string]string, saName, namespace, ownerName string, kubeconfig []byte) error {
	cfg := m.cfgManager.Get()
	if err := validateNotification(cfg, emails, action, kubeconfig); err != nil {
		return err
	}
	if ownerName == "" {
		ownerName = "User"
	}

	timer := time.NewTimer(semAcquireTimeout)
	defer timer.Stop()
	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-timer.C:
		return fmt.Errorf("timed out waiting for an SMTP sending slot")
	}

	address := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	connection, err := (&net.Dialer{Timeout: smtpTimeout}).Dial("tcp", address)
	if err != nil {
		return fmt.Errorf("connect to SMTP server %s: %w", address, err)
	}
	defer func() { _ = connection.Close() }()
	if err := connection.SetDeadline(time.Now().Add(smtpTimeout)); err != nil {
		return fmt.Errorf("set SMTP session deadline: %w", err)
	}

	client, err := smtp.NewClient(connection, cfg.Host)
	if err != nil {
		return fmt.Errorf("start SMTP session: %w", err)
	}
	defer func() { _ = client.Close() }()

	if ok, _ := client.Extension("STARTTLS"); ok {
		tlsConfig, err := m.tlsConfig(cfg.Host)
		if err != nil {
			return fmt.Errorf("build SMTP TLS config: %w", err)
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("start SMTP TLS session: %w", err)
		}
	}
	if cfg.Username != "" {
		auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("authenticate to SMTP server: %w", err)
		}
	}
	if err := client.Mail(cfg.From); err != nil {
		return fmt.Errorf("set SMTP sender: %w", err)
	}
	for _, email := range emails {
		if err := client.Rcpt(email); err != nil {
			return fmt.Errorf("set SMTP recipient %q: %w", email, err)
		}
	}

	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("start SMTP message: %w", err)
	}
	message, err := buildMessage(cfg.From, emails, action, saName, ownerName, kubeconfig, m.clusterName, m.dashboardURL)
	if err != nil {
		_ = writer.Close()
		return fmt.Errorf("render email message: %w", err)
	}
	if _, err := writer.Write([]byte(message)); err != nil {
		_ = writer.Close()
		return fmt.Errorf("write SMTP message: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("finish SMTP message: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("finish SMTP session: %w", err)
	}
	return nil
}

func (m *Mailer) tlsConfig(serverName string) (*tls.Config, error) {
	tlsCfg := &tls.Config{
		ServerName:         serverName,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: m.insecureSkipVerify,
	}
	if m.caCertPath == "" {
		return tlsCfg, nil
	}

	pool := x509.NewCertPool()
	for path := range strings.SplitSeq(m.caCertPath, ",") {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read SMTP CA certificate %q: %w", path, err)
		}
		if !pool.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("no valid PEM certificates found in %q", path)
		}
	}
	tlsCfg.RootCAs = pool
	return tlsCfg, nil
}

func buildMessage(from string, emails []string, action map[string]string, saName, ownerName string, kubeconfig []byte, clusterName, dashboardURL string) (string, error) {
	templateName := "serviceaccount_created.html"
	if action["eng"] == "delete" {
		templateName = "serviceaccount_deleted.html"
	}

	var htmlBody bytes.Buffer
	data := messageData{OwnerName: ownerName, ServiceAccount: saName, ClusterName: clusterName, DashboardURL: dashboardURL}
	if err := emailTemplates.ExecuteTemplate(&htmlBody, templateName, data); err != nil {
		return "", err
	}

	var content bytes.Buffer
	multipartWriter := multipart.NewWriter(&content)
	boundary := multipartWriter.Boundary()
	htmlHeader := textproto.MIMEHeader{}
	htmlHeader.Set("Content-Type", "text/html; charset=UTF-8")
	htmlHeader.Set("Content-Transfer-Encoding", "8bit")
	htmlPart, err := multipartWriter.CreatePart(htmlHeader)
	if err != nil {
		return "", err
	}
	if _, err := htmlPart.Write(htmlBody.Bytes()); err != nil {
		return "", err
	}

	if len(kubeconfig) > 0 {
		if err := writeKubeconfigPart(multipartWriter, saName, kubeconfig); err != nil {
			return "", err
		}
	}
	if err := multipartWriter.Close(); err != nil {
		return "", err
	}

	subject := fmt.Sprintf("[K8s Message] [%s] ServiceAccount %s", clusterName, action["eng"])
	headers := []string{
		"From: " + from,
		"To: " + strings.Join(emails, ", "),
		"Subject: " + subject,
		"MIME-Version: 1.0",
		"Content-Type: multipart/mixed; boundary=" + boundary,
	}
	return strings.Join(headers, "\r\n") + "\r\n\r\n" + content.String() + "\r\n", nil
}

func writeKubeconfigPart(writer *multipart.Writer, serviceAccountName string, data []byte) error {
	filename := "kubeconfig-" + serviceAccountName + ".yaml"
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", "application/x-yaml")
	header.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	header.Set("Content-Transfer-Encoding", "base64")
	part, err := writer.CreatePart(header)
	if err != nil {
		return err
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	for len(encoded) > 76 {
		if _, err := part.Write([]byte(encoded[:76] + "\r\n")); err != nil {
			return err
		}
		encoded = encoded[76:]
	}
	_, err = part.Write([]byte(encoded + "\r\n"))
	return err
}
