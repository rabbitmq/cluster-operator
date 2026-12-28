package v1beta1

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/rabbitmq/cluster-operator/v2/internal/status"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

var _ = Describe("RabbitmqClusterStatus", func() {
	It("sets conditions based on inputs", func() {
		rabbitmqClusterStatus := RabbitmqClusterStatus{}
		sts := &appsv1.StatefulSet{}
		sts.Spec.Template.Spec.Containers = []corev1.Container{
			{
				Resources: corev1.ResourceRequirements{
					Limits: map[corev1.ResourceName]resource.Quantity{
						"memory": resource.MustParse("100Mi"),
					},
					Requests: map[corev1.ResourceName]resource.Quantity{
						"memory": resource.MustParse("100Mi"),
					},
				},
			},
		}

		sts.Status = appsv1.StatefulSetStatus{
			ObservedGeneration: 0,
			Replicas:           0,
			ReadyReplicas:      3,
			CurrentReplicas:    0,
			UpdatedReplicas:    0,
			CurrentRevision:    "",
			UpdateRevision:     "",
			CollisionCount:     nil,
			Conditions:         nil,
		}

		endPointSlice := &discoveryv1.EndpointSlice{
			Endpoints: []discoveryv1.Endpoint{
				{
					Addresses: []string{
						"127.0.0.1",
					},
				},
			},
		}

		rabbitmqClusterStatus.SetConditions([]runtime.Object{sts, endPointSlice})

		Expect(rabbitmqClusterStatus.Conditions).To(HaveLen(4))
		Expect(rabbitmqClusterStatus.Conditions[0].Type).To(Equal(status.AllReplicasReady))
		Expect(rabbitmqClusterStatus.Conditions[1].Type).To(Equal(status.ClusterAvailable))
		Expect(rabbitmqClusterStatus.Conditions[2].Type).To(Equal(status.NoWarnings))
		Expect(rabbitmqClusterStatus.Conditions[3].Type).To(Equal(status.ReconcileSuccess))
	})

	It("updates an arbitrary condition", func() {
		someCondition := status.RabbitmqClusterCondition{}
		someCondition.Type = "a-type"
		someCondition.Reason = "whynot"
		someCondition.Status = "perhaps"
		someCondition.LastTransitionTime = metav1.Unix(10, 0)
		rmqStatus := RabbitmqClusterStatus{
			Conditions: []status.RabbitmqClusterCondition{someCondition},
		}

		rmqStatus.SetCondition("a-type",
			corev1.ConditionTrue, "some-reason", "my-message")

		updatedCondition := rmqStatus.Conditions[0]
		Expect(updatedCondition.Status).To(Equal(corev1.ConditionTrue))
		Expect(updatedCondition.Reason).To(Equal("some-reason"))
		Expect(updatedCondition.Message).To(Equal("my-message"))

		notExpectedTime := metav1.Unix(10, 0)
		Expect(updatedCondition.LastTransitionTime).NotTo(Equal(notExpectedTime))
		Expect(updatedCondition.LastTransitionTime.Before(&notExpectedTime)).To(BeFalse())
	})

	It("adds a condition that is not present yet", func() {
		existing := status.RabbitmqClusterCondition{Type: "a-type", Status: corev1.ConditionTrue, Reason: "whynot"}
		rmqStatus := RabbitmqClusterStatus{
			Conditions: []status.RabbitmqClusterCondition{existing},
		}

		rmqStatus.SetCondition(status.NoWarnings,
			corev1.ConditionFalse, "some-reason", "my-message")

		Expect(rmqStatus.Conditions).To(HaveLen(2))
		Expect(rmqStatus.Conditions[0]).To(Equal(existing))
		added := rmqStatus.Conditions[1]
		Expect(added.Type).To(Equal(status.NoWarnings))
		Expect(added.Status).To(Equal(corev1.ConditionFalse))
		Expect(added.Reason).To(Equal("some-reason"))
		Expect(added.Message).To(Equal("my-message"))
		Expect(added.LastTransitionTime.IsZero()).To(BeFalse())
	})

	Context("SetReplicas", func() {
		It("sets replicas to 0 when the StatefulSet is nil", func() {
			rmqStatus := RabbitmqClusterStatus{Replicas: 5}
			rmqStatus.SetReplicas(nil)
			Expect(rmqStatus.Replicas).To(BeZero())
		})

		It("sets replicas from the StatefulSet status", func() {
			rmqStatus := RabbitmqClusterStatus{}
			sts := &appsv1.StatefulSet{}
			sts.Status.Replicas = 3
			rmqStatus.SetReplicas(sts)
			Expect(rmqStatus.Replicas).To(Equal(int32(3)))
		})
	})
})
