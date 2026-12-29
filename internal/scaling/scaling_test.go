package scaling_test

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"github.com/rabbitmq/cluster-operator/v2/internal/scaling"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

var _ = Describe("Scaling", func() {
	BeforeEach(func() {
		rmq = rabbitmqv1beta1.RabbitmqCluster{
			Name:      "rabbit",
			Namespace: namespace,
		}
		existingPVC = generatePVC(rmq, 0, tenG)
		existingSts = appsv1.StatefulSet{
			Name:      "rabbit-server",
			Namespace: namespace,
			Spec: appsv1.StatefulSetSpec{
				VolumeClaimTemplates: []corev1.PersistentVolumeClaim{generatePVCTemplate(tenG)},
			},
		}
	})
	JustBeforeEach(func() {
		fakeClientset = fake.NewSimpleClientset(initialAPIObjects...)
		persistenceScaler = scaling.NewPersistenceScaler(fakeClientset)
	})

	When("the PVC and StatefulSet already exist", func() {
		BeforeEach(func() {
			initialAPIObjects = []runtime.Object{&existingSts, &existingPVC}
		})
		It("scales the PVC", func() {
			Expect(persistenceScaler.Scale(context.Background(), rmq, fifteenG)).To(Succeed())
			Expect(fakeClientset.Actions()).To(MatchAllElementsWithIndex(IndexIdentity, Elements{
				"0": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
				"1": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
				"2": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
				"3": beUpdateActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace, MatchFields(IgnoreExtras, Fields{
					"Spec": MatchFields(IgnoreExtras, Fields{
						"Resources": MatchFields(IgnoreExtras, Fields{
							"Requests": MatchAllKeys(Keys{
								corev1.ResourceStorage: Equal(fifteenG),
							}),
						}),
					}),
				})),
				"4": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
				"5": beDeleteActionOnResource("statefulsets", "rabbit-server", namespace),
				"6": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
			}))
		})
	})

	When("the PVC does not yet exist", func() {
		BeforeEach(func() {
			initialAPIObjects = []runtime.Object{&existingSts}
		})
		It("deletes the StatefulSet so that it is recreated with the new capacity", func() {
			Expect(persistenceScaler.Scale(context.Background(), rmq, fifteenG)).To(Succeed())
			Expect(fakeClientset.Actions()).To(MatchAllElementsWithIndex(IndexIdentity, Elements{
				"0": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
				"1": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
				"2": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
				"3": beDeleteActionOnResource("statefulsets", "rabbit-server", namespace),
				"4": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
			}))
		})
	})

	When("the PVC resize is rejected", func() {
		BeforeEach(func() {
			initialAPIObjects = []runtime.Object{&existingSts, &existingPVC}
		})
		It("returns an error and does not delete the StatefulSet", func() {
			fakeClientset.PrependReactor("update", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, errors.New("storageclass does not support resize")
			})
			Expect(persistenceScaler.Scale(context.Background(), rmq, fifteenG)).To(MatchError(ContainSubstring("storageclass does not support resize")))
			Expect(fakeClientset.Actions()).NotTo(ContainElement(beDeleteActionOnResource("statefulsets", "rabbit-server", namespace)))
			_, err := fakeClientset.AppsV1().StatefulSets(namespace).Get(context.Background(), "rabbit-server", metav1.GetOptions{})
			Expect(err).NotTo(HaveOccurred())
		})
	})

	When("the PVC exists, but the StatefulSet does not exist", func() {
		BeforeEach(func() {
			initialAPIObjects = []runtime.Object{&existingPVC}
		})
		It("still updates the PVC", func() {
			Expect(persistenceScaler.Scale(context.Background(), rmq, fifteenG)).To(Succeed())
			Expect(fakeClientset.Actions()).To(MatchAllElementsWithIndex(IndexIdentity, Elements{
				"0": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
				"1": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
				"2": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
				"3": beUpdateActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace, MatchFields(IgnoreExtras, Fields{
					"Spec": MatchFields(IgnoreExtras, Fields{
						"Resources": MatchFields(IgnoreExtras, Fields{
							"Requests": MatchAllKeys(Keys{
								corev1.ResourceStorage: Equal(fifteenG),
							}),
						}),
					}),
				})),
			}))
		})
	})

	When("the desired PVC capacity is lower than the existing PVC", func() {
		BeforeEach(func() {
			initialAPIObjects = []runtime.Object{&existingSts, &existingPVC}
		})
		It("raises an error", func() {
			Expect(persistenceScaler.Scale(context.Background(), rmq, oneG)).To(MatchError("shrinking persistent volumes is not supported"))
			Expect(fakeClientset.Actions()).To(MatchAllElementsWithIndex(IndexIdentity, Elements{
				"0": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
			}))
		})
	})

	When("the existing cluster is using ephemeral storage", func() {
		BeforeEach(func() {
			existingSts.Spec.VolumeClaimTemplates = nil
			initialAPIObjects = []runtime.Object{&existingSts}
		})
		It("raises an error if trying to move to persistent storage", func() {
			Expect(persistenceScaler.Scale(context.Background(), rmq, tenG)).To(MatchError("changing from ephemeral to persistent storage is not supported"))
			Expect(fakeClientset.Actions()).To(MatchAllElementsWithIndex(IndexIdentity, Elements{
				"0": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
			}))
		})
		It("does nothing if remaining as ephemeral storage", func() {
			Expect(persistenceScaler.Scale(context.Background(), rmq, ephemeralStorage)).To(Succeed())
			Expect(fakeClientset.Actions()).To(MatchAllElementsWithIndex(IndexIdentity, Elements{
				"0": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
				"1": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
			}))
		})
	})

	When("the cluster has more than one replica", func() {
		When("all the PVCs exist and are the same size", func() {
			BeforeEach(func() {
				rmq.Spec.Replicas = &three
				existingPVC0 := generatePVC(rmq, 0, tenG)
				existingPVC1 := generatePVC(rmq, 1, tenG)
				existingPVC2 := generatePVC(rmq, 2, tenG)
				initialAPIObjects = []runtime.Object{&existingSts, &existingPVC0, &existingPVC1, &existingPVC2}
			})
			It("updates each individual PVC and deletes the statefulset", func() {
				Expect(persistenceScaler.Scale(context.Background(), rmq, fifteenG)).To(Succeed())
				Expect(fakeClientset.Actions()).To(MatchAllElementsWithIndex(IndexIdentity, Elements{
					"0": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
					"1": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
					"2": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-1", namespace),
					"3": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-2", namespace),
					"4": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
					"5": beUpdateActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace, MatchFields(IgnoreExtras, Fields{
						"Spec": MatchFields(IgnoreExtras, Fields{
							"Resources": MatchFields(IgnoreExtras, Fields{
								"Requests": MatchAllKeys(Keys{
									corev1.ResourceStorage: Equal(fifteenG),
								}),
							}),
						}),
					})),
					"6": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-1", namespace),
					"7": beUpdateActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-1", namespace, MatchFields(IgnoreExtras, Fields{
						"Spec": MatchFields(IgnoreExtras, Fields{
							"Resources": MatchFields(IgnoreExtras, Fields{
								"Requests": MatchAllKeys(Keys{
									corev1.ResourceStorage: Equal(fifteenG),
								}),
							}),
						}),
					})),
					"8": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-2", namespace),
					"9": beUpdateActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-2", namespace, MatchFields(IgnoreExtras, Fields{
						"Spec": MatchFields(IgnoreExtras, Fields{
							"Resources": MatchFields(IgnoreExtras, Fields{
								"Requests": MatchAllKeys(Keys{
									corev1.ResourceStorage: Equal(fifteenG),
								}),
							}),
						}),
					})),
					"10": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
					"11": beDeleteActionOnResource("statefulsets", "rabbit-server", namespace),
					"12": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
				}))
			})
		})

		When("some of the PVCs don't exist yet", func() {
			BeforeEach(func() {
				rmq.Spec.Replicas = &three
				existingPVC0 := generatePVC(rmq, 0, tenG)
				existingPVC2 := generatePVC(rmq, 2, tenG)
				initialAPIObjects = []runtime.Object{&existingSts, &existingPVC0, &existingPVC2}
			})
			It("updates the PVCs that exist and deletes the statefulset", func() {
				Expect(persistenceScaler.Scale(context.Background(), rmq, fifteenG)).To(Succeed())
				Expect(fakeClientset.Actions()).To(MatchAllElementsWithIndex(IndexIdentity, Elements{
					"0": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
					"1": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
					"2": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-1", namespace),
					"3": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-2", namespace),
					"4": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
					"5": beUpdateActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace, MatchFields(IgnoreExtras, Fields{
						"Spec": MatchFields(IgnoreExtras, Fields{
							"Resources": MatchFields(IgnoreExtras, Fields{
								"Requests": MatchAllKeys(Keys{
									corev1.ResourceStorage: Equal(fifteenG),
								}),
							}),
						}),
					})),
					"6": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-2", namespace),
					"7": beUpdateActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-2", namespace, MatchFields(IgnoreExtras, Fields{
						"Spec": MatchFields(IgnoreExtras, Fields{
							"Resources": MatchFields(IgnoreExtras, Fields{
								"Requests": MatchAllKeys(Keys{
									corev1.ResourceStorage: Equal(fifteenG),
								}),
							}),
						}),
					})),
					"8":  beGetActionOnResource("statefulsets", "rabbit-server", namespace),
					"9":  beDeleteActionOnResource("statefulsets", "rabbit-server", namespace),
					"10": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
				}))
			})
		})

		When("some of the PVCs have already been resized", func() {
			BeforeEach(func() {
				rmq.Spec.Replicas = &three
				existingPVC0 := generatePVC(rmq, 0, fifteenG)
				existingPVC1 := generatePVC(rmq, 1, fifteenG)
				existingPVC2 := generatePVC(rmq, 2, tenG)
				initialAPIObjects = []runtime.Object{&existingSts, &existingPVC0, &existingPVC1, &existingPVC2}
			})
			It("updates the PVCs that exist and deletes the statefulset", func() {
				Expect(persistenceScaler.Scale(context.Background(), rmq, fifteenG)).To(Succeed())
				Expect(fakeClientset.Actions()).To(MatchAllElementsWithIndex(IndexIdentity, Elements{
					"0": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
					"1": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-0", namespace),
					"2": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-1", namespace),
					"3": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-2", namespace),
					"4": beGetActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-2", namespace),
					"5": beUpdateActionOnResource("persistentvolumeclaims", "persistence-rabbit-server-2", namespace, MatchFields(IgnoreExtras, Fields{
						"Spec": MatchFields(IgnoreExtras, Fields{
							"Resources": MatchFields(IgnoreExtras, Fields{
								"Requests": MatchAllKeys(Keys{
									corev1.ResourceStorage: Equal(fifteenG),
								}),
							}),
						}),
					})),
					"6": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
					"7": beDeleteActionOnResource("statefulsets", "rabbit-server", namespace),
					"8": beGetActionOnResource("statefulsets", "rabbit-server", namespace),
				}))
			})
		})
	})
})
