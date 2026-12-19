package kubeconfig

import (
	"context"
	"fmt"
	"os"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

type Generator struct {
	server   string
	caData   []byte
	insecure bool
	tokens   TokenProvider
}

func NewGenerator(restConfig *rest.Config, tokens TokenProvider, serverOverride string) (*Generator, error) {
	server := restConfig.Host
	if serverOverride != "" {
		server = serverOverride
	}

	caData := restConfig.CAData
	if len(caData) == 0 && restConfig.CAFile != "" {
		var err error
		caData, err = os.ReadFile(restConfig.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read Kubernetes API certificate authority: %w", err)
		}
	}

	return &Generator{
		server:   server,
		caData:   caData,
		insecure: restConfig.Insecure,
		tokens:   tokens,
	}, nil
}

func (g *Generator) Generate(ctx context.Context, serviceAccount *corev1.ServiceAccount) ([]byte, error) {
	token, err := g.tokens.GetToken(ctx, serviceAccount)
	if err != nil {
		return nil, fmt.Errorf("get ServiceAccount token: %w", err)
	}

	contextName := serviceAccount.Namespace + "/" + serviceAccount.Name
	config := clientcmdapi.Config{
		Clusters: map[string]*clientcmdapi.Cluster{
			"kubernetes": {
				Server:                   g.server,
				CertificateAuthorityData: g.caData,
				InsecureSkipTLSVerify:    g.insecure,
			},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			serviceAccount.Name: {Token: token},
		},
		Contexts: map[string]*clientcmdapi.Context{
			contextName: {
				Cluster:   "kubernetes",
				AuthInfo:  serviceAccount.Name,
				Namespace: serviceAccount.Namespace,
			},
		},
		CurrentContext: contextName,
	}

	data, err := clientcmd.Write(config)
	if err != nil {
		return nil, fmt.Errorf("serialize kubeconfig: %w", err)
	}
	return data, nil
}
