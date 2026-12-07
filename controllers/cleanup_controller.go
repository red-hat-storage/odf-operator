/*
Copyright 2026 Red Hat OpenShift Data Foundation.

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

package controllers

import (
	"context"
	"fmt"
	"strings"

	"github.com/go-logr/logr"
	opv1a1 "github.com/operator-framework/api/pkg/operators/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

const (
	recipePackage               = "recipe"
	subscriptionPackageField    = "spec.name"
	ownershipReleasedAnnotation = "odf.openshift.io/ownership-released"
)

type CleanupReconciler struct {
	client.Client

	OperatorNamespace string
}

//+kubebuilder:rbac:groups=ramendr.openshift.io,resources=drclusterconfigs,verbs=get;list;watch

func (r *CleanupReconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	logger.Info("starting reconcile")

	if r.OperatorNamespace == "" {
		return ctrl.Result{}, fmt.Errorf("operator namespace is required for Recipe cleanup")
	}

	drCluster, err := r.isDRCluster(ctx)
	if err != nil {
		logger.Error(err, "failed to check for DRClusterConfig")
		return ctrl.Result{}, err
	}

	sub, err := r.getRecipeSubscription(ctx)
	if err != nil {
		logger.Error(err, "failed to get Recipe subscription")
		return ctrl.Result{}, err
	}

	if drCluster {
		if sub != nil && sub.Annotations[ownershipReleasedAnnotation] != "true" {
			metav1.SetMetaDataAnnotation(&sub.ObjectMeta, ownershipReleasedAnnotation, "true")
			if err := r.Client.Update(ctx, sub); client.IgnoreNotFound(err) != nil {
				logger.Error(err, "failed to annotate Recipe subscription", "name", sub.Name)
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	if sub != nil && sub.DeletionTimestamp.IsZero() {
		logger.Info("deleting Recipe subscription", "name", sub.Name)
		if err := r.Client.Delete(ctx, sub); client.IgnoreNotFound(err) != nil {
			logger.Error(err, "failed to delete Recipe subscription", "name", sub.Name)
			return ctrl.Result{}, err
		}
	}

	if err := r.deleteRecipeCSVs(ctx, logger); err != nil {
		return ctrl.Result{}, err
	}

	logger.Info("reconcile completed successfully")
	return ctrl.Result{}, nil
}

func (r *CleanupReconciler) isDRCluster(ctx context.Context) (bool, error) {
	configs := &metav1.PartialObjectMetadataList{}
	configs.APIVersion = "ramendr.openshift.io/v1alpha1"
	configs.Kind = "DRClusterConfig"
	err := r.Client.List(ctx, configs, client.Limit(1))
	if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(configs.Items) > 0, nil
}

func (r *CleanupReconciler) getRecipeSubscription(ctx context.Context) (*opv1a1.Subscription, error) {
	subs := &opv1a1.SubscriptionList{}
	if err := r.Client.List(ctx, subs, client.InNamespace(r.OperatorNamespace),
		client.MatchingFields{subscriptionPackageField: recipePackage}, client.Limit(1)); err != nil {
		return nil, err
	}

	if len(subs.Items) == 0 {
		return nil, nil
	}
	return &subs.Items[0], nil
}

func (r *CleanupReconciler) deleteRecipeCSVs(ctx context.Context, logger logr.Logger) error {
	csvs := &opv1a1.ClusterServiceVersionList{}
	if err := r.Client.List(ctx, csvs, client.InNamespace(r.OperatorNamespace)); err != nil {
		logger.Error(err, "failed to list CSVs")
		return err
	}

	for i := range csvs.Items {
		csv := &csvs.Items[i]
		if !strings.HasPrefix(csv.Name, recipePackage) || csv.IsCopied() || !csv.DeletionTimestamp.IsZero() {
			continue
		}

		logger.Info("deleting Recipe CSV", "name", csv.Name)
		if err := r.Client.Delete(ctx, csv); client.IgnoreNotFound(err) != nil {
			logger.Error(err, "failed to delete Recipe CSV", "name", csv.Name)
			return err
		}
	}
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *CleanupReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &opv1a1.Subscription{}, subscriptionPackageField, func(obj client.Object) []string {
		sub := obj.(*opv1a1.Subscription)
		if sub.Spec == nil {
			return nil
		}
		return []string{sub.Spec.Package}
	}); err != nil {
		return fmt.Errorf("index subscriptions by package: %w", err)
	}

	// Queue cleanup once when the operator starts.
	runOnStartup := source.Func(func(_ context.Context, queue workqueue.TypedRateLimitingInterface[ctrl.Request]) error {
		queue.Add(ctrl.Request{NamespacedName: client.ObjectKey{Namespace: r.OperatorNamespace, Name: recipePackage}})
		return nil
	})

	return ctrl.NewControllerManagedBy(mgr).
		Named("cleanup").
		WatchesRawSource(runOnStartup).
		Complete(r)
}
