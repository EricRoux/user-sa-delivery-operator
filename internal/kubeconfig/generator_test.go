package kubeconfig

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	testNamespace      = "team-a"
	testServiceAccount = "application"
)

type fakeTokenProvider struct {
	token string
	err   error
}

func (f *fakeTokenProvider) GetToken(_ context.Context, serviceAccount *corev1.ServiceAccount) (string, error) {
	if serviceAccount.Namespace != testNamespace || serviceAccount.Name != testServiceAccount {
		return "", nil
	}
	return f.token, f.err
}

func TestGenerate(t *testing.T) {
	caData := []byte("test-ca")
	generator, err := NewGenerator(&rest.Config{
		Host: "https://internal.example.com", CAData: caData,
	}, &fakeTokenProvider{token: "test-token"}, "https://public.example.com")
	if err != nil {
		t.Fatalf("NewGenerator() error = %v", err)
	}

	data, err := generator.Generate(context.Background(), &corev1.ServiceAccount{
		Name: testServiceAccount, Namespace: testNamespace,
	})
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	config, err := clientcmd.Load(data)
	if err != nil {
		t.Fatalf("load generated kubeconfig: %v", err)
	}
	if config.CurrentContext != "team-a/application" {
		t.Fatalf("unexpected current context: %q", config.CurrentContext)
	}
	cluster := config.Clusters["kubernetes"]
	if cluster.Server != "https://public.example.com" || string(cluster.CertificateAuthorityData) != "test-ca" {
		t.Fatalf("unexpected cluster configuration: %#v", cluster)
	}
	if config.AuthInfos[testServiceAccount].Token != "test-token" {
		t.Fatal("generated kubeconfig does not contain the requested token")
	}
	if config.Contexts[config.CurrentContext].Namespace != testNamespace {
		t.Fatalf("unexpected namespace: %q", config.Contexts[config.CurrentContext].Namespace)
	}
}
