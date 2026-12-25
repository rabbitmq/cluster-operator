package v1beta1

import (
	"github.com/rabbitmq/cluster-operator/v2/internal/status"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Status presents the observed state of RabbitmqCluster
type RabbitmqClusterStatus struct {
	// Set of Conditions describing the current state of the RabbitmqCluster
	Conditions []status.RabbitmqClusterCondition `json:"conditions"`

	// Identifying information on internal resources
	DefaultUser *RabbitmqClusterDefaultUser `json:"defaultUser,omitempty"`

	// Binding exposes a secret containing the binding information for this
	// RabbitmqCluster. It implements the service binding Provisioned Service
	// duck type. See: https://github.com/servicebinding/spec#provisioned-service
	Binding *corev1.LocalObjectReference `json:"binding,omitempty"`

	// observedGeneration is the most recent successful generation observed for this RabbitmqCluster. It corresponds to the
	// RabbitmqCluster's generation, which is updated on mutation by the API Server.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// QuorumStatus indicates whether any node in the cluster is quorum critical.
	// Format: "<status> [(<details>)]"
	// Examples:
	//   - "ok" - no nodes are quorum critical
	//   - "ok (1 unavailable)" - no critical nodes, but 1 node unreachable
	//   - "quorum-critical: pod-0" - pod-0 is quorum critical
	//   - "quorum-critical: pod-0, pod-2 (1 unavailable)" - multiple critical pods
	//   - "unavailable" - all nodes unreachable or StatefulSet not ready
	QuorumStatus string `json:"quorumStatus,omitempty"`

	// DeprecatedFeaturesUsed exposes whether there are deprecated features in-use in a RabbitMQ server.
	DeprecatedFeaturesUsed []string `json:"deprecatedFeaturesUsed,omitempty"`

	// Replicas is the number of RabbitMQ pods currently running, as reported by
	// the StatefulSet. It backs the status of the /scale subresource.
	// +optional
	Replicas int32 `json:"replicas,omitempty"`
}

// Contains references to resources created with the RabbitmqCluster resource.
type RabbitmqClusterDefaultUser struct {
	// Reference to the Kubernetes Secret containing the credentials of the default
	// user.
	SecretReference *RabbitmqClusterSecretReference `json:"secretReference,omitempty"`
	// Reference to the Kubernetes Service serving the cluster.
	ServiceReference *RabbitmqClusterServiceReference `json:"serviceReference,omitempty"`
}

// Reference to the Kubernetes Secret containing the credentials of the default user.
type RabbitmqClusterSecretReference struct {
	// Name of the Secret containing the default user credentials
	Name string `json:"name"`
	// Namespace of the Secret containing the default user credentials
	Namespace string `json:"namespace"`
	// Key-value pairs in the Secret corresponding to `username`, `password`, `host`, and `port`
	Keys map[string]string `json:"keys"`
}

// Reference to the Kubernetes Service serving the cluster.
type RabbitmqClusterServiceReference struct {
	// Name of the Service serving the cluster
	Name string `json:"name"`
	// Namespace of the Service serving the cluster
	Namespace string `json:"namespace"`
}

func (clusterStatus *RabbitmqClusterStatus) SetConditions(resources []runtime.Object) {
	var oldAllPodsReadyCondition *status.RabbitmqClusterCondition
	var oldClusterAvailableCondition *status.RabbitmqClusterCondition
	var oldNoWarningsCondition *status.RabbitmqClusterCondition
	var oldReconcileCondition *status.RabbitmqClusterCondition

	for _, condition := range clusterStatus.Conditions {
		switch condition.Type {
		case status.AllReplicasReady:
			oldAllPodsReadyCondition = condition.DeepCopy()
		case status.ClusterAvailable:
			oldClusterAvailableCondition = condition.DeepCopy()
		case status.NoWarnings:
			oldNoWarningsCondition = condition.DeepCopy()
		case status.ReconcileSuccess:
			oldReconcileCondition = condition.DeepCopy()
		}
	}

	allReplicasReadyCond := status.AllReplicasReadyCondition(resources, oldAllPodsReadyCondition)
	clusterAvailableCond := status.ClusterAvailableCondition(resources, oldClusterAvailableCondition)
	noWarningsCond := status.NoWarningsCondition(resources, oldNoWarningsCondition)

	var reconciledCondition status.RabbitmqClusterCondition
	if oldReconcileCondition != nil {
		reconciledCondition = *oldReconcileCondition
	} else {
		reconciledCondition = status.ReconcileSuccessCondition(corev1.ConditionUnknown, "Initialising", "")
	}

	clusterStatus.Conditions = []status.RabbitmqClusterCondition{
		allReplicasReadyCond,
		clusterAvailableCond,
		noWarningsCond,
		reconciledCondition,
	}
}

// SetCondition updates the condition of the given type, or adds it when it is
// not present yet, for example because the cluster was never reconciled.
func (clusterStatus *RabbitmqClusterStatus) SetCondition(condType status.RabbitmqClusterConditionType,
	condStatus corev1.ConditionStatus, reason string, messages ...string) {
	for i := range clusterStatus.Conditions {
		if clusterStatus.Conditions[i].Type == condType {
			clusterStatus.Conditions[i].UpdateState(condStatus)
			clusterStatus.Conditions[i].UpdateReason(reason, messages...)
			return
		}
	}

	condition := status.RabbitmqClusterCondition{Type: condType}
	condition.UpdateState(condStatus)
	condition.UpdateReason(reason, messages...)
	clusterStatus.Conditions = append(clusterStatus.Conditions, condition)
}

// SetReplicas sets the observed replicas from the StatefulSet status. It is
// set to 0 when the StatefulSet does not exist.
func (clusterStatus *RabbitmqClusterStatus) SetReplicas(sts *appsv1.StatefulSet) {
	if sts == nil {
		clusterStatus.Replicas = 0
		return
	}
	clusterStatus.Replicas = sts.Status.Replicas
}
