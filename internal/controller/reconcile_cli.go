package controllers

import (
	"context"
	"fmt"
	"time"

	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"github.com/rabbitmq/cluster-operator/v2/internal/resource"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const queueRebalanceAnnotation = "rabbitmq.com/queueRebalanceNeededAt"

func (r *RabbitmqClusterReconciler) runRabbitmqCLICommandsIfAnnotated(ctx context.Context, rmq *rabbitmqv1beta1.RabbitmqCluster) (requeueAfter time.Duration, err error) {
	logger := ctrl.LoggerFrom(ctx)
	sts, err := r.statefulSet(ctx, rmq)
	if err != nil {
		return 0, err
	}
	if sts.Spec.Replicas != nil && *sts.Spec.Replicas == 0 {
		return 0, nil
	}
	if !allReplicasReadyAndUpdated(sts) {
		logger.V(1).Info("not all replicas ready yet; requeuing request to run RabbitMQ CLI commands")
		return 15 * time.Second, nil
	}
	// Retrieve the plugins config map, if it exists.
	pluginsConfig, err := r.configMap(ctx, rmq, rmq.ChildResourceName(resource.PluginsConfigName))
	if client.IgnoreNotFound(err) != nil {
		return 0, err
	}
	updatedRecently, err := pluginsConfigUpdatedRecently(pluginsConfig)
	if err != nil {
		return 0, err
	}
	if updatedRecently {
		// plugins configMap was updated very recently
		// give StatefulSet controller some time to trigger restart of StatefulSet if necessary
		// otherwise, there would be race conditions where we exec into containers losing the connection due to pods being terminated
		logger.V(1).Info("requeuing request to set plugins")
		return 2 * time.Second, nil
	}

	if pluginsConfig.Annotations != nil && pluginsConfig.Annotations[pluginsUpdateAnnotation] != "" {
		if err = r.runSetPluginsCommand(ctx, rmq, pluginsConfig); err != nil {
			return 0, err
		}
	}

	// If RabbitMQ cluster is newly created, enable all feature flags since some are disabled by default
	if sts.Annotations != nil && sts.Annotations[stsCreateAnnotation] != "" || rmq.Spec.AutoEnableAllFeatureFlags {
		if err := r.runEnableFeatureFlagsCommand(ctx, rmq, sts); err != nil {
			return 0, err
		}
	}

	// If the cluster has been marked as needing it, run rabbitmq-queues rebalance all
	if rmq.Annotations != nil && rmq.Annotations[queueRebalanceAnnotation] != "" {
		if err := r.runQueueRebalanceCommand(ctx, rmq); err != nil {
			return 0, err
		}
	}

	return 0, nil
}

func (r *RabbitmqClusterReconciler) runEnableFeatureFlagsCommand(ctx context.Context, rmq *rabbitmqv1beta1.RabbitmqCluster, sts *appsv1.StatefulSet) error {
	logger := ctrl.LoggerFrom(ctx)
	podName := fmt.Sprintf("%s-0", rmq.ChildResourceName("server"))
	cmd := "rabbitmqctl enable_feature_flag all"
	stdout, stderr, err := r.exec(rmq.Namespace, podName, "rabbitmq", "bash", "-c", cmd)
	if err != nil {
		msg := "failed to enable all feature flags on pod"
		logger.Error(err, msg, "pod", podName, "command", cmd, "stdout", stdout, "stderr", stderr)
		r.Recorder.Event(rmq, corev1.EventTypeWarning, "FailedReconcile", fmt.Sprintf("%s %s", msg, podName))
		return fmt.Errorf("%s %s: %w", msg, podName, err)
	}
	logger.Info("successfully enabled all feature flags")
	return r.deleteAnnotation(ctx, sts, stsCreateAnnotation)
}

// There are 2 paths how plugins are set:
// 1. When StatefulSet is (re)started, the up-to-date plugins list (ConfigMap copied by the init container) is read by RabbitMQ nodes during node start up.
// 2. When the plugins ConfigMap is changed, 'rabbitmq-plugins set' updates the plugins on every node (without the need to re-start the nodes).
// This method implements the 2nd path.
func (r *RabbitmqClusterReconciler) runSetPluginsCommand(ctx context.Context, rmq *rabbitmqv1beta1.RabbitmqCluster, configMap *corev1.ConfigMap) error {
	logger := ctrl.LoggerFrom(ctx)
	plugins := resource.NewRabbitmqPlugins(rmq.Spec.Rabbitmq.AdditionalPlugins)
	for i := int32(0); i < *rmq.Spec.Replicas; i++ {
		podName := fmt.Sprintf("%s-%d", rmq.ChildResourceName("server"), i)
		cmd := fmt.Sprintf("rabbitmq-plugins set --online %s", plugins.AsString(" "))
		stdout, stderr, err := r.exec(rmq.Namespace, podName, "rabbitmq", "sh", "-c", cmd)
		if err != nil {
			msg := "failed to set plugins on pod"
			logger.Error(err, msg, "pod", podName, "command", cmd, "stdout", stdout, "stderr", stderr)
			r.Recorder.Event(rmq, corev1.EventTypeWarning, "FailedReconcile", fmt.Sprintf("%s %s", msg, podName))
			return fmt.Errorf("%s %s: %w", msg, podName, err)
		}
	}
	logger.Info("successfully set plugins")
	return r.deleteAnnotation(ctx, configMap, pluginsUpdateAnnotation)
}

func (r *RabbitmqClusterReconciler) runQueueRebalanceCommand(ctx context.Context, rmq *rabbitmqv1beta1.RabbitmqCluster) error {
	logger := ctrl.LoggerFrom(ctx)
	podName := fmt.Sprintf("%s-0", rmq.ChildResourceName("server"))
	cmd := "rabbitmq-queues rebalance all"
	stdout, stderr, err := r.exec(rmq.Namespace, podName, "rabbitmq", "sh", "-c", cmd)
	if err != nil {
		msg := "failed to run queue rebalance on pod"
		logger.Error(err, msg, "pod", podName, "command", cmd, "stdout", stdout, "stderr", stderr)
		r.Recorder.Event(rmq, corev1.EventTypeWarning, "FailedReconcile", fmt.Sprintf("%s %s", msg, podName))
		return fmt.Errorf("%s %s: %w", msg, podName, err)
	}
	logger.Info("successfully rebalanced queues")
	return r.deleteAnnotation(ctx, rmq, queueRebalanceAnnotation)
}

func statefulSetNeedsQueueRebalance(sts *appsv1.StatefulSet, rmq *rabbitmqv1beta1.RabbitmqCluster) bool {
	return statefulSetBeingUpdated(sts) &&
		!rmq.Spec.SkipPostDeploySteps &&
		*rmq.Spec.Replicas > 1
}

func allReplicasReadyAndUpdated(sts *appsv1.StatefulSet) bool {
	if sts.Spec.Replicas == nil {
		return false
	}
	return sts.Status.ReadyReplicas == *sts.Spec.Replicas && !statefulSetBeingUpdated(sts)
}

func statefulSetBeingUpdated(sts *appsv1.StatefulSet) bool {
	return sts.Status.CurrentRevision != sts.Status.UpdateRevision
}

func (r *RabbitmqClusterReconciler) reconcileRabbitmqVersionAnnotation(ctx context.Context, rmq *rabbitmqv1beta1.RabbitmqCluster) (requeueAfter time.Duration, err error) {
	logger := ctrl.LoggerFrom(ctx)
	sts, err := r.statefulSet(ctx, rmq)
	if err != nil {
		return 0, err
	}
	if !allReplicasReadyAndUpdated(sts) {
		logger.V(1).Info("not all replicas ready yet; requeuing request to update version annotations")
		return 15 * time.Second, nil
	}

	podName := fmt.Sprintf("%s-0", rmq.ChildResourceName("server"))
	rabbitClient, err := r.RabbitmqClientFactory.GetClientForPod(ctx, r.APIReader, rmq, podName)
	if err != nil {
		logger.V(1).Info("Failed to get client for pod", "pod", podName, "error", err)
		return 0, nil
	}

	overview, err := rabbitClient.Overview()
	if err != nil {
		logger.V(1).Info("Failed to get overview from pod", "pod", podName, "error", err)
		return 0, nil
	}

	if rmq.Annotations != nil &&
		rmq.Annotations[rabbitmqv1beta1.RabbitmqVersionAnnotation] == overview.RabbitMQVersion &&
		rmq.Annotations[rabbitmqv1beta1.ErlangVersionAnnotation] == overview.ErlangVersion {
		return 0, nil
	}

	base := rmq.DeepCopy()
	if rmq.Annotations == nil {
		rmq.Annotations = make(map[string]string)
	}

	rmq.Annotations[rabbitmqv1beta1.RabbitmqVersionAnnotation] = overview.RabbitMQVersion
	rmq.Annotations[rabbitmqv1beta1.ErlangVersionAnnotation] = overview.ErlangVersion

	if err := r.Patch(ctx, rmq, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return 0, fmt.Errorf("failed to update RabbitmqCluster with version annotations: %w", err)
	}

	logger.Info("successfully annotated RabbitMQ and Erlang versions", "rabbitmq_version", overview.RabbitMQVersion, "erlang_version", overview.ErlangVersion)
	return 0, nil
}
