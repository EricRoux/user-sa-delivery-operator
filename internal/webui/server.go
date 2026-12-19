package webui

import (
	"context"
	"embed"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

//go:embed templates/index.html
var templateFiles embed.FS

var indexTemplate = template.Must(template.ParseFS(templateFiles, "templates/index.html"))

type NotificationSender interface {
	SendNotification(emails []string, action map[string]string, saName, namespace, ownerName string, kubeconfig []byte) error
}

type KubeconfigGenerator interface {
	Generate(ctx context.Context, serviceAccount *corev1.ServiceAccount) ([]byte, error)
}

type Server struct {
	Client              client.Client
	Mailer              NotificationSender
	KubeconfigGenerator KubeconfigGenerator
	Namespace           string
	Address             string
}

type userView struct {
	Name      string
	Namespace string
	OwnerName string
	Email     string
}

type pageData struct {
	Users []userView
	Sent  bool
}

func (s *Server) NeedLeaderElection() bool {
	return false
}

func (s *Server) Start(ctx context.Context) error {
	address := s.Address
	if address == "" {
		address = ":8080"
	}
	server := &http.Server{
		Addr:              address,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdownCtx)
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("POST /resend", s.handleResend)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	serviceAccounts := &corev1.ServiceAccountList{}
	if err := s.Client.List(r.Context(), serviceAccounts, client.InNamespace(s.Namespace)); err != nil {
		s.handleError(w, r, err, "Failed to list ServiceAccounts", http.StatusInternalServerError)
		return
	}

	users := make([]userView, 0, len(serviceAccounts.Items))
	for _, serviceAccount := range serviceAccounts.Items {
		email := strings.TrimSpace(serviceAccount.Annotations["owner-email"])
		if email == "" {
			continue
		}
		ownerName := strings.TrimSpace(serviceAccount.Annotations["owner-name"])
		if ownerName == "" {
			ownerName = "User"
		}
		users = append(users, userView{
			Name: serviceAccount.Name, Namespace: serviceAccount.Namespace, OwnerName: ownerName, Email: email,
		})
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := indexTemplate.ExecuteTemplate(w, "index.html", pageData{Users: users, Sent: r.URL.Query().Get("sent") == "1"}); err != nil {
		log.FromContext(r.Context()).Error(err, "Failed to render Web UI")
	}
}

func (s *Server) handleResend(w http.ResponseWriter, r *http.Request) {
	if !isSameOrigin(r) {
		http.Error(w, "Cross-site request rejected", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	namespace := r.FormValue("namespace")
	name := r.FormValue("name")
	if namespace != s.Namespace || name == "" {
		http.Error(w, "Invalid ServiceAccount", http.StatusBadRequest)
		return
	}

	serviceAccount := &corev1.ServiceAccount{}
	if err := s.Client.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, serviceAccount); err != nil {
		status := http.StatusInternalServerError
		if apierrors.IsNotFound(err) {
			status = http.StatusNotFound
		}
		s.handleError(w, r, err, "Failed to get ServiceAccount", status)
		return
	}

	email := strings.TrimSpace(serviceAccount.Annotations["owner-email"])
	if email == "" {
		http.Error(w, "ServiceAccount has no owner-email annotation", http.StatusUnprocessableEntity)
		return
	}
	ownerName := strings.TrimSpace(serviceAccount.Annotations["owner-name"])
	if ownerName == "" {
		ownerName = "User"
	}

	kubeconfigData, err := s.KubeconfigGenerator.Generate(r.Context(), serviceAccount)
	if err != nil {
		s.handleError(w, r, err, "Failed to generate ServiceAccount kubeconfig", http.StatusInternalServerError)
		return
	}
	action := map[string]string{"eng": "create"}
	if err := s.Mailer.SendNotification([]string{email}, action, name, namespace, ownerName, kubeconfigData); err != nil {
		s.handleError(w, r, err, "Failed to resend ServiceAccount notification", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/?sent=1", http.StatusSeeOther)
}

func (s *Server) handleError(w http.ResponseWriter, r *http.Request, err error, message string, status int) {
	log.FromContext(r.Context()).Error(err, message)
	http.Error(w, message, status)
}

func isSameOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	return err == nil && parsed.Host == r.Host && (parsed.Scheme == "http" || parsed.Scheme == "https")
}
