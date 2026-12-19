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

package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	operatorconfig "github.com/EricRoux/user-sa-delivery-operator/internal/config"
)

const testSMTPPassword = "password"

var _ = Describe("ConfigMap Controller", func() {
	const (
		targetNamespace = "team-a"
		configMapName   = "smtp-config"
	)

	var manager *operatorconfig.ConfigManager
	var reconciler *ConfigMapReconciler

	BeforeEach(func() {
		ensureNamespace(targetNamespace)
		Expect(k8sClient.DeleteAllOf(ctx, &corev1.ConfigMap{}, client.InNamespace(targetNamespace))).To(Succeed())
		manager = operatorconfig.NewConfigManager()
		reconciler = &ConfigMapReconciler{
			Client: k8sClient, CfgManager: manager, TargetCMName: configMapName, OperatorNS: targetNamespace,
		}
	})

	It("loads valid SMTP settings", func() {
		cm := smtpConfigMap(configMapName, targetNamespace, "1025")
		Expect(k8sClient.Create(ctx, cm)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, requestFor(configMapName, targetNamespace))
		Expect(err).NotTo(HaveOccurred())
		Expect(manager.Get()).To(Equal(operatorconfig.SMTPConfig{
			Host: "mailhog", Port: 1025, Username: "user", Password: testSMTPPassword, From: "sender@example.com",
		}))
	})

	It("rejects invalid settings and preserves the previous valid configuration", func() {
		previous := operatorconfig.SMTPConfig{Host: "previous", Port: 2525, From: "previous@example.com"}
		manager.Update(previous)
		cm := smtpConfigMap(configMapName, targetNamespace, "invalid")
		Expect(k8sClient.Create(ctx, cm)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, requestFor(configMapName, targetNamespace))
		Expect(err).To(MatchError(ContainSubstring("valid TCP port")))
		Expect(manager.Get()).To(Equal(previous))
	})

	It("clears settings when the target ConfigMap is deleted", func() {
		cm := smtpConfigMap(configMapName, targetNamespace, "1025")
		Expect(k8sClient.Create(ctx, cm)).To(Succeed())
		_, err := reconciler.Reconcile(ctx, requestFor(configMapName, targetNamespace))
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Delete(ctx, cm)).To(Succeed())

		_, err = reconciler.Reconcile(ctx, requestFor(configMapName, targetNamespace))
		Expect(err).NotTo(HaveOccurred())
		Expect(manager.Get()).To(Equal(operatorconfig.SMTPConfig{}))
	})

	It("ignores a ConfigMap with another name", func() {
		cm := smtpConfigMap("another-config", targetNamespace, "1025")
		Expect(k8sClient.Create(ctx, cm)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, requestFor(cm.Name, targetNamespace))
		Expect(err).NotTo(HaveOccurred())
		Expect(manager.Get()).To(Equal(operatorconfig.SMTPConfig{}))
	})

	It("ignores the target ConfigMap name in another namespace", func() {
		ensureNamespace("team-b")
		cm := smtpConfigMap(configMapName, "team-b", "1025")
		Expect(k8sClient.Create(ctx, cm)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, requestFor(cm.Name, "team-b"))
		Expect(err).NotTo(HaveOccurred())
		Expect(manager.Get()).To(Equal(operatorconfig.SMTPConfig{}))
	})
})

func smtpConfigMap(name, namespace, port string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		Name: name, Namespace: namespace,
		Data: map[string]string{
			"host": "mailhog", "port": port, "username": "user", "password": testSMTPPassword, "from": "sender@example.com",
		},
	}
}

func requestFor(name, namespace string) ctrl.Request {
	return ctrl.Request{Name: name, Namespace: namespace}
}
