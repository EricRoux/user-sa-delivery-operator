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
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	operatorconfig "github.com/EricRoux/user-sa-delivery-operator/internal/config"
)

type ConfigMapReconciler struct {
	client.Client
	Scheme       *runtime.Scheme
	CfgManager   *operatorconfig.ConfigManager
	TargetCMName string
	OperatorNS   string
}

// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch

func (r *ConfigMapReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	if req.Name != r.TargetCMName || req.Namespace != r.OperatorNS {
		return ctrl.Result{}, nil
	}

	cm := &corev1.ConfigMap{}
	if err := r.Get(ctx, req.NamespacedName, cm); err != nil {
		if apierrors.IsNotFound(err) {
			r.CfgManager.Clear()
			logger.Info("Cleared SMTP configuration because ConfigMap was deleted", "configmap", req.NamespacedName)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	cfg, err := smtpConfigFromConfigMap(cm)
	if err != nil {
		logger.Error(err, "Invalid SMTP ConfigMap", "configmap", req.NamespacedName)
		return ctrl.Result{}, err
	}

	r.CfgManager.Update(cfg)
	logger.Info("Updated SMTP configuration", "configmap", req.NamespacedName, "host", cfg.Host, "port", cfg.Port)
	return ctrl.Result{}, nil
}

func (r *ConfigMapReconciler) SetupWithManager(mgr ctrl.Manager) error {
	targetConfigMap := predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool { return r.isTarget(e.Object) },
		UpdateFunc: func(e event.UpdateEvent) bool { return r.isTarget(e.ObjectNew) },
		DeleteFunc: func(e event.DeleteEvent) bool { return r.isTarget(e.Object) },
		GenericFunc: func(e event.GenericEvent) bool {
			return r.isTarget(e.Object)
		},
	}

	return ctrl.NewControllerManagedBy(mgr).
		Named("smtp-configmap").
		For(&corev1.ConfigMap{}).
		WithEventFilter(targetConfigMap).
		Complete(r)
}

func (r *ConfigMapReconciler) isTarget(obj client.Object) bool {
	return obj.GetName() == r.TargetCMName && obj.GetNamespace() == r.OperatorNS
}

func smtpConfigFromConfigMap(cm *corev1.ConfigMap) (operatorconfig.SMTPConfig, error) {
	cfg := operatorconfig.SMTPConfig{
		Host:     strings.TrimSpace(cm.Data["host"]),
		Username: strings.TrimSpace(cm.Data["username"]),
		Password: cm.Data["password"],
		From:     strings.TrimSpace(cm.Data["from"]),
	}
	if cfg.Host == "" {
		return operatorconfig.SMTPConfig{}, fmt.Errorf("required key %q is empty", "host")
	}
	if cfg.From == "" {
		return operatorconfig.SMTPConfig{}, fmt.Errorf("required key %q is empty", "from")
	}

	port, err := strconv.Atoi(strings.TrimSpace(cm.Data["port"]))
	if err != nil || port < 1 || port > 65535 {
		return operatorconfig.SMTPConfig{}, fmt.Errorf("key %q must contain a valid TCP port", "port")
	}
	cfg.Port = port
	return cfg, nil
}
