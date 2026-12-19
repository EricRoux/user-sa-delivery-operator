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
	"fmt"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

const (
	AnnotationEmail = "owner-email"
	AnnotationName  = "owner-name"
)

var (
	actionCreate = map[string]string{"eng": "create"}
	actionDelete = map[string]string{"eng": "delete"}
)

type NotificationSender interface {
	SendNotification(emails []string, action map[string]string, saName, namespace, ownerName string, kubeconfig []byte) error
}

type KubeconfigGenerator interface {
	Generate(ctx context.Context, serviceAccount *corev1.ServiceAccount) ([]byte, error)
}

type serviceAccountSnapshot struct {
	serviceAccount *corev1.ServiceAccount
	deleted        bool
}

type ServiceAccountReconciler struct {
	client.Client
	Scheme              *runtime.Scheme
	Mailer              NotificationSender
	KubeconfigGenerator KubeconfigGenerator
	TargetNamespace     string

	mu        sync.Mutex
	snapshots map[types.NamespacedName]serviceAccountSnapshot
}

// +kubebuilder:rbac:groups="",resources=serviceaccounts,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;create

func (r *ServiceAccountReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	if req.Namespace != r.TargetNamespace {
		return ctrl.Result{}, nil
	}

	action := actionCreate
	sa := &corev1.ServiceAccount{}
	if err := r.Get(ctx, req.NamespacedName, sa); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}

		snapshot, ok := r.snapshot(req.NamespacedName)
		if !ok || !snapshot.deleted {
			logger.Info("Skipping deleted ServiceAccount without saved owner annotations", "serviceaccount", req.NamespacedName)
			return ctrl.Result{}, nil
		}
		sa = snapshot.serviceAccount.DeepCopy()
		action = actionDelete
	}

	email := strings.TrimSpace(sa.Annotations[AnnotationEmail])
	if email == "" {
		logger.Error(fmt.Errorf("required annotation %q is missing", AnnotationEmail),
			"Skipping ServiceAccount notification because owner-email annotation is missing",
			"serviceaccount", req.NamespacedName, "action", action["eng"], "annotation", AnnotationEmail)
		r.forgetIfDeleted(req.NamespacedName, action)
		return ctrl.Result{}, nil
	}

	ownerName := strings.TrimSpace(sa.Annotations[AnnotationName])
	if ownerName == "" {
		ownerName = "User"
	}

	var kubeconfigData []byte
	if action["eng"] == actionCreate["eng"] {
		var err error
		kubeconfigData, err = r.KubeconfigGenerator.Generate(ctx, sa)
		if err != nil {
			logger.Error(err, "Failed to generate ServiceAccount kubeconfig", "serviceaccount", req.NamespacedName)
			return ctrl.Result{}, err
		}
	}

	if err := r.Mailer.SendNotification([]string{email}, action, sa.Name, sa.Namespace, ownerName, kubeconfigData); err != nil {
		logger.Error(err, "Failed to send ServiceAccount notification",
			"serviceaccount", req.NamespacedName, "action", action["eng"])
		return ctrl.Result{}, err
	}

	logger.Info("Sent ServiceAccount notification",
		"serviceaccount", req.NamespacedName, "action", action["eng"], "to", email)
	r.forgetIfDeleted(req.NamespacedName, action)
	return ctrl.Result{}, nil
}

func (r *ServiceAccountReconciler) SetupWithManager(mgr ctrl.Manager) error {
	events := predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			if e.IsInInitialList || e.Object.GetNamespace() != r.TargetNamespace {
				return false
			}
			r.remember(e.Object, false)
			return true
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			if e.Object.GetNamespace() != r.TargetNamespace {
				return false
			}
			r.remember(e.Object, true)
			return true
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectNew.GetNamespace() == r.TargetNamespace {
				r.remember(e.ObjectNew, false)
			}
			return false
		},
		GenericFunc: func(event.GenericEvent) bool { return false },
	}

	return ctrl.NewControllerManagedBy(mgr).
		Named("serviceaccount-notifier").
		For(&corev1.ServiceAccount{}).
		WithEventFilter(events).
		Complete(r)
}

func (r *ServiceAccountReconciler) remember(obj client.Object, deleted bool) {
	sa, ok := obj.(*corev1.ServiceAccount)
	if !ok {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snapshots == nil {
		r.snapshots = make(map[types.NamespacedName]serviceAccountSnapshot)
	}
	r.snapshots[types.NamespacedName{Namespace: sa.Namespace, Name: sa.Name}] = serviceAccountSnapshot{
		serviceAccount: sa.DeepCopy(),
		deleted:        deleted,
	}
}

func (r *ServiceAccountReconciler) snapshot(key types.NamespacedName) (serviceAccountSnapshot, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	snapshot, ok := r.snapshots[key]
	return snapshot, ok
}

func (r *ServiceAccountReconciler) forgetIfDeleted(key types.NamespacedName, action map[string]string) {
	if action["eng"] != actionDelete["eng"] {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.snapshots, key)
}
