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
	"context"
	"errors"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
)

const (
	testOwnerEmail = "owner@example.com"
	testOwnerName  = "Ivan Ivanov"
)

type sentNotification struct {
	emails     []string
	action     map[string]string
	saName     string
	namespace  string
	ownerName  string
	kubeconfig []byte
}

type fakeNotificationSender struct {
	mu            sync.Mutex
	notifications []sentNotification
	err           error
}

func (f *fakeNotificationSender) SendNotification(emails []string, action map[string]string, saName, namespace, ownerName string, kubeconfig []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifications = append(f.notifications, sentNotification{
		emails: emails, action: action, saName: saName, namespace: namespace, ownerName: ownerName, kubeconfig: kubeconfig,
	})
	return f.err
}

func (f *fakeNotificationSender) sent() []sentNotification {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentNotification(nil), f.notifications...)
}

type fakeKubeconfigGenerator struct {
	data []byte
	err  error
}

func (f *fakeKubeconfigGenerator) Generate(context.Context, *corev1.ServiceAccount) ([]byte, error) {
	return f.data, f.err
}

var _ = Describe("ServiceAccount Controller", func() {
	const targetNamespace = "team-a"

	var sender *fakeNotificationSender
	var reconciler *ServiceAccountReconciler

	BeforeEach(func() {
		ensureNamespace(targetNamespace)
		sender = &fakeNotificationSender{}
		reconciler = &ServiceAccountReconciler{
			Client: k8sClient, Mailer: sender, TargetNamespace: targetNamespace,
			KubeconfigGenerator: &fakeKubeconfigGenerator{data: []byte("test-kubeconfig")},
		}
	})

	It("sends a creation notification using ServiceAccount annotations", func() {
		sa := &corev1.ServiceAccount{
			Name: "application", Namespace: targetNamespace,
			Annotations: map[string]string{AnnotationEmail: testOwnerEmail, AnnotationName: testOwnerName},
		}
		Expect(k8sClient.Create(ctx, sa)).To(Succeed())

		result, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: targetNamespace, Name: sa.Name})
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(ctrl.Result{}))
		Expect(sender.sent()).To(ConsistOf(sentNotification{
			emails: []string{testOwnerEmail}, action: actionCreate,
			saName: "application", namespace: targetNamespace, ownerName: testOwnerName,
			kubeconfig: []byte("test-kubeconfig"),
		}))
	})

	It("skips a ServiceAccount without owner-email", func() {
		sa := &corev1.ServiceAccount{Name: "without-owner", Namespace: targetNamespace}
		Expect(k8sClient.Create(ctx, sa)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: targetNamespace, Name: sa.Name})
		Expect(err).NotTo(HaveOccurred())
		Expect(sender.sent()).To(BeEmpty())
	})

	It("uses the default owner name", func() {
		sa := &corev1.ServiceAccount{
			Name: "default-owner", Namespace: targetNamespace,
			Annotations: map[string]string{AnnotationEmail: testOwnerEmail}}
		Expect(k8sClient.Create(ctx, sa)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: targetNamespace, Name: sa.Name})
		Expect(err).NotTo(HaveOccurred())
		Expect(sender.sent()).To(HaveLen(1))
		Expect(sender.sent()[0].ownerName).To(Equal("User"))
	})

	It("sends a deletion notification after the object disappeared", func() {
		sa := &corev1.ServiceAccount{
			Name: "deleted-application", Namespace: targetNamespace,
			Annotations: map[string]string{AnnotationEmail: testOwnerEmail, AnnotationName: testOwnerName}}
		Expect(k8sClient.Create(ctx, sa)).To(Succeed())
		reconciler.remember(sa, true)
		Expect(k8sClient.Delete(ctx, sa)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: targetNamespace, Name: sa.Name})
		Expect(err).NotTo(HaveOccurred())
		Expect(sender.sent()).To(ConsistOf(sentNotification{
			emails: []string{testOwnerEmail}, action: actionDelete,
			saName: sa.Name, namespace: targetNamespace, ownerName: testOwnerName,
		}))
	})

	It("returns an SMTP error so the event can be retried", func() {
		sender.err = errors.New("SMTP unavailable")
		sa := &corev1.ServiceAccount{
			Name: "retry", Namespace: targetNamespace,
			Annotations: map[string]string{AnnotationEmail: testOwnerEmail}}
		Expect(k8sClient.Create(ctx, sa)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, ctrl.Request{
			Namespace: targetNamespace, Name: sa.Name})
		Expect(err).To(MatchError("SMTP unavailable"))
		Expect(sender.sent()).To(HaveLen(1))
	})
})

func ensureNamespace(name string) {
	ns := &corev1.Namespace{Name: name}
	err := k8sClient.Create(ctx, ns)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		Expect(err).NotTo(HaveOccurred())
	}
}
