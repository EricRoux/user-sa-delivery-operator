//go:build e2e
// +build e2e

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package e2e

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/EricRoux/user-sa-delivery-operator/test/utils"
)

const (
	namespace             = "user-sa-delivery-operator-system"
	managerDeployment     = "user-sa-delivery-operator-controller-manager"
	outsideNamespace      = "default"
	mailHogClientPod      = "mailhog-client"
	outsideServiceAccount = "outside-delivery-user"
)

type mailHogResponse struct {
	Items []mailHogMessage `json:"items"`
}

type mailHogMessage struct {
	Content struct {
		Headers map[string][]string `json:"Headers"`
		Body    string              `json:"Body"`
	} `json:"Content"`
}

var _ = Describe("Manager", Ordered, func() {
	var controllerPodName string

	BeforeAll(func() {
		By("creating the isolated manager namespace")
		_, err := utils.Run(exec.Command("kubectl", "create", "ns", namespace))
		Expect(err).NotTo(HaveOccurred())
		_, err = utils.Run(exec.Command("kubectl", "label", "--overwrite", "ns", namespace,
			"pod-security.kubernetes.io/enforce=restricted"))
		Expect(err).NotTo(HaveOccurred())

		By("deploying the controller")
		_, err = utils.Run(exec.Command("make", "deploy", fmt.Sprintf("IMG=%s", managerImage)))
		Expect(err).NotTo(HaveOccurred())

		By("deploying MailHog and an HTTP client")
		applyManifest(mailHogManifest)
		_, err = utils.Run(exec.Command("kubectl", "wait", "--for=condition=Available",
			"deployment/mailhog", "-n", namespace, "--timeout=3m"))
		Expect(err).NotTo(HaveOccurred())
		_, err = utils.Run(exec.Command("kubectl", "wait", "--for=condition=Ready",
			"pod/"+mailHogClientPod, "-n", namespace, "--timeout=3m"))
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		_, _ = utils.Run(exec.Command("kubectl", "delete", "serviceaccount", outsideServiceAccount,
			"-n", outsideNamespace, "--ignore-not-found"))
		_, _ = utils.Run(exec.Command("make", "undeploy"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", namespace, "--ignore-not-found"))
	})

	AfterEach(func() {
		if !CurrentSpecReport().Failed() {
			return
		}
		if controllerPodName != "" {
			output, err := utils.Run(exec.Command("kubectl", "logs", controllerPodName, "-n", namespace))
			if err == nil {
				_, _ = fmt.Fprintf(GinkgoWriter, "Controller logs:\n%s", output)
			}
		}
		output, err := utils.Run(exec.Command("kubectl", "get", "pods", "-n", namespace, "-o", "wide"))
		if err == nil {
			_, _ = fmt.Fprintf(GinkgoWriter, "Pods:\n%s", output)
		}
	})

	SetDefaultEventuallyTimeout(90 * time.Second)
	SetDefaultEventuallyPollingInterval(time.Second)

	It("runs the controller successfully", func() {
		Eventually(func(g Gomega) {
			output, err := utils.Run(exec.Command("kubectl", "get", "pods", "-l", "control-plane=controller-manager",
				"-o", "jsonpath={.items[0].metadata.name}", "-n", namespace))
			g.Expect(err).NotTo(HaveOccurred())
			controllerPodName = strings.TrimSpace(output)
			g.Expect(controllerPodName).NotTo(BeEmpty())
			output, err = utils.Run(exec.Command("kubectl", "get", "pod", controllerPodName,
				"-o", "jsonpath={.status.conditions[?(@.type=='Ready')].status}", "-n", namespace))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(output).To(Equal("True"))
		}).Should(Succeed())
	})

	It("sends creation and deletion emails and reloads SMTP settings", func() {
		applyManifest(`apiVersion: v1
kind: ConfigMap
metadata:
  name: smtp-config
  namespace: ` + namespace + `
data:
  host: mailhog
  port: "1025"
  from: sender@example.com
`)
		applyServiceAccount("delivery-user", namespace, true)

		Eventually(func() bool {
			messages, err := getMailHogMessages()
			return err == nil && hasMessage(messages, "ServiceAccount create", "owner@example.com", "delivery-user")
		}).Should(BeTrue())
		messages, err := getMailHogMessages()
		Expect(err).NotTo(HaveOccurred())
		Expect(messages.Items[0].Content.Body).To(ContainSubstring("Ivan Ivanov"))
		Expect(hasAttachment(messages, "kubeconfig-delivery-user.yaml")).To(BeTrue())

		_, err = utils.Run(exec.Command("kubectl", "delete", "serviceaccount", "delivery-user", "-n", namespace))
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() bool {
			messages, err := getMailHogMessages()
			return err == nil && hasMessage(messages, "ServiceAccount delete", "owner@example.com", "delivery-user")
		}).Should(BeTrue())

		_, err = utils.Run(exec.Command("kubectl", "patch", "configmap", "smtp-config", "-n", namespace,
			"--type=merge", "-p", `{"data":{"from":"updated-sender@example.com"}}`))
		Expect(err).NotTo(HaveOccurred())
		applyServiceAccount("updated-delivery-user", namespace, true)
		Eventually(func() bool {
			messages, err := getMailHogMessages()
			return err == nil && hasMessageFrom(messages, "updated-sender@example.com", "updated-delivery-user")
		}).Should(BeTrue())
	})

	It("lists owners and resends a fresh kubeconfig through the Web UI", func() {
		messages, err := getMailHogMessages()
		Expect(err).NotTo(HaveOccurred())
		messageCount := len(messages.Items)

		var page string
		Eventually(func(g Gomega) {
			var err error
			page, err = utils.Run(exec.Command("kubectl", "exec", mailHogClientPod, "-n", namespace,
				"--", "curl", "-sf", "http://user-sa-delivery-operator-web-ui"))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(page).To(ContainSubstring("updated-delivery-user"))
			g.Expect(page).To(ContainSubstring("owner@example.com"))
		}).Should(Succeed())
		Expect(page).NotTo(ContainSubstring("apiVersion: v1"))

		_, err = utils.Run(exec.Command("kubectl", "exec", mailHogClientPod, "-n", namespace,
			"--", "curl", "-sf", "-X", "POST", "-d", "namespace="+namespace,
			"-d", "name=updated-delivery-user", "http://user-sa-delivery-operator-web-ui/resend"))
		Expect(err).NotTo(HaveOccurred())
		Eventually(func(g Gomega) {
			messages, err := getMailHogMessages()
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(messages.Items).To(HaveLen(messageCount + 1))
			g.Expect(hasAttachment(messages, "kubeconfig-updated-delivery-user.yaml")).To(BeTrue())
		}).Should(Succeed())
	})

	It("logs and skips a ServiceAccount without owner-email", func() {
		applyServiceAccount("without-owner", namespace, false)
		Eventually(func(g Gomega) {
			output, err := utils.Run(exec.Command("kubectl", "logs", controllerPodName, "-n", namespace))
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(output).To(ContainSubstring("owner-email annotation is missing"))
			g.Expect(output).To(ContainSubstring("without-owner"))
		}).Should(Succeed())
	})

	It("ignores ServiceAccounts outside the target namespace", func() {
		applyServiceAccount(outsideServiceAccount, outsideNamespace, true)
		Consistently(func() bool {
			messages, err := getMailHogMessages()
			if err != nil {
				return false
			}
			for _, message := range messages.Items {
				if strings.Contains(message.Content.Body, outsideServiceAccount) {
					return false
				}
			}
			return true
		}, 10*time.Second, time.Second).Should(BeTrue())
	})
})

func applyServiceAccount(name, namespace string, withOwner bool) {
	annotations := ""
	if withOwner {
		annotations = `  annotations:
    owner-email: owner@example.com
    owner-name: Ivan Ivanov
`
	}
	applyManifest(fmt.Sprintf(`apiVersion: v1
kind: ServiceAccount
metadata:
  name: %s
  namespace: %s
%s`, name, namespace, annotations))
}

func applyManifest(manifest string) {
	cmd := exec.Command("kubectl", "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(manifest)
	_, err := utils.Run(cmd)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
}

func getMailHogMessages() (mailHogResponse, error) {
	var response mailHogResponse
	output, err := utils.Run(exec.Command("kubectl", "exec", mailHogClientPod, "-n", namespace,
		"--", "curl", "-sf", "http://mailhog:8025/api/v2/messages"))
	if err != nil {
		return response, err
	}
	err = json.Unmarshal([]byte(output), &response)
	return response, err
}

func hasMessage(response mailHogResponse, subject, recipient, serviceAccount string) bool {
	for _, message := range response.Items {
		if strings.Contains(strings.Join(message.Content.Headers["Subject"], " "), subject) &&
			strings.Contains(strings.Join(message.Content.Headers["To"], " "), recipient) &&
			strings.Contains(message.Content.Body, serviceAccount) {
			return true
		}
	}
	return false
}

func hasMessageFrom(response mailHogResponse, sender, serviceAccount string) bool {
	for _, message := range response.Items {
		if strings.Contains(strings.Join(message.Content.Headers["From"], " "), sender) &&
			strings.Contains(message.Content.Body, serviceAccount) {
			return true
		}
	}
	return false
}

func hasAttachment(response mailHogResponse, filename string) bool {
	data, err := json.Marshal(response)
	return err == nil && strings.Contains(string(data), filename)
}

const mailHogManifest = `apiVersion: apps/v1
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
---
apiVersion: v1
kind: Pod
metadata:
  name: mailhog-client
  namespace: user-sa-delivery-operator-system
spec:
  securityContext:
    runAsNonRoot: true
    runAsUser: 1000
    runAsGroup: 1000
    seccompProfile:
      type: RuntimeDefault
  containers:
  - name: curl
    image: curlimages/curl:8.11.1
    command: ["/bin/sh", "-c"]
    args: ["sleep 600"]
    securityContext:
      allowPrivilegeEscalation: false
      readOnlyRootFilesystem: true
      capabilities:
        drop: ["ALL"]
`
