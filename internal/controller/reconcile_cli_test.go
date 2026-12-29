package controllers_test

import (
	"fmt"
	"time"

	rabbithole "github.com/michaelklishin/rabbit-hole/v3"
	"sigs.k8s.io/controller-runtime/pkg/envtest/komega"

	"k8s.io/apimachinery/pkg/types"

	appsv1 "k8s.io/api/apps/v1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
)

var _ = Describe("Reconcile CLI", func() {
	var (
		cluster          *rabbitmqv1beta1.RabbitmqCluster
		defaultNamespace = "default"
	)

	When("cluster is created", func() {
		var sts *appsv1.StatefulSet
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-feature-flags",
				Namespace: defaultNamespace,
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("enables all feature flags", func() {
			By("annotating that StatefulSet got created", func() {
				sts = statefulSet(ctx, cluster)
				value := sts.Annotations["rabbitmq.com/createdAt"]
				_, err := time.Parse(time.RFC3339, value)
				Expect(err).NotTo(HaveOccurred(), "annotation rabbitmq.com/createdAt was not a valid RFC3339 timestamp")
			})

			By("enabling all feature flags once all Pods are up, and removing the annotation", func() {
				sts.Status.Replicas = 1
				sts.Status.ReadyReplicas = 1
				Expect(client.Status().Update(ctx, sts)).To(Succeed())
				Eventually(func() map[string]string {
					Expect(client.Get(ctx, types.NamespacedName{Namespace: cluster.Namespace, Name: cluster.ChildResourceName("server")}, sts)).To(Succeed())
					return sts.ObjectMeta.Annotations
				}, 5).ShouldNot(HaveKey("rabbitmq.com/createdAt"))
				Expect(fakeExecutor.ExecutedCommands()).To(ContainElement(command{"bash", "-c",
					"rabbitmqctl enable_feature_flag all"}))
			})

			By("not enabling feature flags again when the StatefulSet is recreated", func() {
				Eventually(func() int64 {
					Expect(client.Get(ctx, types.NamespacedName{Namespace: cluster.Namespace, Name: cluster.Name}, cluster)).To(Succeed())
					return cluster.Status.ObservedGeneration
				}, 10).ShouldNot(BeZero())
				fakeExecutor.ResetExecutedCommands()

				oldUID := sts.UID
				Expect(client.Delete(ctx, sts)).To(Succeed())
				Eventually(func() types.UID {
					recreated := &appsv1.StatefulSet{}
					if err := client.Get(ctx, types.NamespacedName{Namespace: cluster.Namespace, Name: cluster.ChildResourceName("server")}, recreated); err != nil {
						return oldUID
					}
					sts = recreated
					return recreated.UID
				}, 10).ShouldNot(Equal(oldUID))

				sts.Status.Replicas = 1
				sts.Status.ReadyReplicas = 1
				Expect(client.Status().Update(ctx, sts)).To(Succeed())
				Consistently(func() map[string]string {
					Expect(client.Get(ctx, types.NamespacedName{Namespace: cluster.Namespace, Name: cluster.ChildResourceName("server")}, sts)).To(Succeed())
					return sts.ObjectMeta.Annotations
				}, 3).ShouldNot(HaveKey("rabbitmq.com/createdAt"))
				Expect(fakeExecutor.ExecutedCommands()).NotTo(ContainElement(command{"bash", "-c",
					"rabbitmqctl enable_feature_flag all"}))
			})
		})
	})

	When("the cluster is configured to run post-deploy steps", func() {
		const (
			rmqNamePrefix = "rabbitmq-three"
		)

		var (
			rmqName string
		)

		BeforeEach(func() {
			rmqName = fmt.Sprintf("%s-%d", rmqNamePrefix, time.Now().Unix())
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      rmqName,
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Replicas: new(int32(3)),
				},
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		When("the cluster is updated", func() {
			var sts *appsv1.StatefulSet

			BeforeEach(func() {
				sts = statefulSet(ctx, cluster)
				sts.Status.Replicas = 3
				sts.Status.AvailableReplicas = 2
				sts.Status.ReadyReplicas = 2
				sts.Status.CurrentReplicas = 2
				sts.Status.CurrentRevision = "some-old-revision"
				sts.Status.UpdatedReplicas = 1
				sts.Status.UpdateRevision = "some-new-revision"

				Expect(client.Status().Update(ctx, sts)).To(Succeed())
			})

			It("triggers the controller to run rabbitmq-queues rebalance all", func() {
				k := komega.New(client)

				By("setting an annotation on the CR", func() {
					rmq := &rabbitmqv1beta1.RabbitmqCluster{}
					rmq.Name = rmqName
					rmq.Namespace = defaultNamespace
					Eventually(k.Object(rmq)).Within(time.Second * 5).WithPolling(time.Second).Should(HaveField("ObjectMeta.Annotations", HaveKey("rabbitmq.com/queueRebalanceNeededAt")))

					_, err := time.Parse(time.RFC3339, rmq.Annotations["rabbitmq.com/queueRebalanceNeededAt"])
					Expect(err).NotTo(HaveOccurred(), "annotation rabbitmq.com/queueRebalanceNeededAt was not a valid RFC3339 timestamp")
				})

				By("not removing the annotation when all replicas are updated but not yet ready", func() {
					// Setup transition
					Eventually(k.UpdateStatus(sts, func() {
						sts.Status.CurrentReplicas = 3
						sts.Status.CurrentRevision = "some-new-revision"
						sts.Status.UpdatedReplicas = 3
						sts.Status.UpdateRevision = "some-new-revision"
						sts.Status.ReadyReplicas = 2
						sts.Status.AvailableReplicas = 2
					})).Should(Succeed())

					// by not removing the annotation
					rmq := &rabbitmqv1beta1.RabbitmqCluster{}
					rmq.Name = rmqName
					rmq.Namespace = defaultNamespace
					Eventually(k.Object(rmq)).Within(time.Second * 5).WithPolling(time.Second).Should(HaveField("ObjectMeta.Annotations", HaveKey("rabbitmq.com/queueRebalanceNeededAt")))

					// by not running the commands
					Expect(fakeExecutor.ExecutedCommands()).NotTo(ContainElement(command{"sh", "-c", "rabbitmq-queues rebalance all"}))
					Expect(fakeExecutor.ExecutedCommands()).NotTo(ContainElement(command{"bash", "-c", "rabbitmqctl enable_feature_flag all"}))
					_, err := time.Parse(time.RFC3339, rmq.Annotations["rabbitmq.com/queueRebalanceNeededAt"])
					Expect(err).NotTo(HaveOccurred(), "Annotation rabbitmq.com/queueRebalanceNeededAt was not a valid RFC3339 timestamp")
				})

				By("removing the annotation once all Pods are up, and triggering the queue rebalance", func() {
					// setup transition to all pods ready
					sts.Status.ReadyReplicas = 3
					sts.Status.AvailableReplicas = 3
					Expect(client.Status().Update(ctx, sts)).To(Succeed())

					// by not having the annotation
					rmq := &rabbitmqv1beta1.RabbitmqCluster{}
					rmq.Name = rmqName
					rmq.Namespace = defaultNamespace
					Eventually(k.Object(rmq)).Within(time.Second * 5).WithPolling(time.Second).ShouldNot(HaveField("ObjectMeta.Annotations", HaveKey("rabbitmq.com/queueRebalanceNeededAt")))

					// by executing the commands
					Expect(fakeExecutor.ExecutedCommands()).To(ContainElement(command{"sh", "-c", "rabbitmq-queues rebalance all"}))
					Expect(fakeExecutor.ExecutedCommands()).To(ContainElement(command{"bash", "-c", "rabbitmqctl enable_feature_flag all"}))
				})
			})
		})

		Describe("autoEnableAllFeatureFlags", func() {
			var (
				sts *appsv1.StatefulSet
				k   komega.Komega
			)

			BeforeEach(func() {
				k = komega.New(client)
				sts = statefulSet(ctx, cluster)
				sts.Status = appsv1.StatefulSetStatus{
					Replicas:          3,
					ReadyReplicas:     3,
					CurrentReplicas:   3,
					UpdatedReplicas:   3,
					CurrentRevision:   "the last one",
					UpdateRevision:    "the last one",
					AvailableReplicas: 3,
				}
				sts.Annotations = make(map[string]string)
				Expect(client.Status().Update(ctx, sts)).To(Succeed())
			})

			When("disabled", func() {
				It("doesn't call enable_feature_flag CLI", func() {
					// BeforeEach updated the STS from zero replicas ready to all ready
					// Initial rabbitmqcluster create command has reconciles pending to have
					// all replicas ready to execute commands. We have to reset the "registry"
					// of commands.
					fakeExecutor.ResetExecutedCommands()

					Eventually(k.Update(cluster, func() {
						if cluster != nil {
							cluster.Spec.AutoEnableAllFeatureFlags = false
						}
					})).Should(Succeed())
					Consistently(fakeExecutor.ExecutedCommands).Within(time.Second * 5).WithPolling(time.Second).
						ShouldNot(ContainElement(command{"bash", "-c", "rabbitmqctl enable_feature_flag all"}))
				})
			})

			When("enabled", func() {
				It("calls enable_feature_flag CLI", func() {
					// BeforeEach updated the STS from zero replicas ready to all ready
					// Initial rabbitmqcluster create command has reconciles pending to have
					// all replicas ready to execute commands. We have to reset the "registry"
					// of commands.
					fakeExecutor.ResetExecutedCommands()

					Eventually(k.Update(cluster, func() {
						if cluster != nil {
							cluster.Spec.AutoEnableAllFeatureFlags = true
						}
					})).Should(Succeed())
					Eventually(fakeExecutor.ExecutedCommands).Within(time.Second * 5).WithPolling(time.Second).
						Should(ContainElement(command{"bash", "-c", "rabbitmqctl enable_feature_flag all"}))
				})
			})
		})
	})

	When("the cluster is not configured to run post-deploy steps", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-three-no-post-deploy",
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Replicas:            new(int32(3)),
					SkipPostDeploySteps: true,
				},
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})
		When("the cluster is updated", func() {
			var sts *appsv1.StatefulSet

			BeforeEach(func() {
				sts = statefulSet(ctx, cluster)
				sts.Status.Replicas = 3
				sts.Status.CurrentReplicas = 2
				sts.Status.CurrentRevision = "some-old-revision"
				sts.Status.UpdatedReplicas = 1
				sts.Status.UpdateRevision = "some-new-revision"

				Expect(client.Status().Update(ctx, sts)).To(Succeed())
			})

			It("does not trigger the controller to run rabbitmq-queues rebalance all", func() {
				By("never setting the annotation on the CR", func() {
					Consistently(func() map[string]string {
						rmq := &rabbitmqv1beta1.RabbitmqCluster{}
						err := client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)
						Expect(err).ToNot(HaveOccurred())
						return rmq.ObjectMeta.Annotations
					}, 5).ShouldNot(HaveKey("rabbitmq.com/queueRebalanceNeededAt"))
				})

				By("not running the rebalance command once all nodes are up", func() {
					sts.Status.CurrentReplicas = 3
					sts.Status.CurrentRevision = "some-new-revision"
					sts.Status.UpdatedReplicas = 3
					sts.Status.UpdateRevision = "some-new-revision"
					sts.Status.ReadyReplicas = 3
					Expect(client.Status().Update(ctx, sts)).To(Succeed())
					Consistently(func() map[string]string {
						rmq := &rabbitmqv1beta1.RabbitmqCluster{}
						err := client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)
						Expect(err).ToNot(HaveOccurred())
						return rmq.ObjectMeta.Annotations
					}, 5).ShouldNot(HaveKey("rabbitmq.com/queueRebalanceNeededAt"))
					Expect(fakeExecutor.ExecutedCommands()).NotTo(ContainElement(command{"sh", "-c", "rabbitmq-queues rebalance all"}))
				})
			})
		})
	})

	When("the cluster is a single node cluster", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-one-rebalance",
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Replicas:            new(int32(1)),
					SkipPostDeploySteps: false,
				},
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})
		When("the cluster is updated", func() {
			var sts *appsv1.StatefulSet

			BeforeEach(func() {
				sts = statefulSet(ctx, cluster)
				sts.Status.Replicas = 1
				sts.Status.CurrentReplicas = 1
				sts.Status.CurrentRevision = "some-old-revision"
				sts.Status.UpdatedReplicas = 0
				sts.Status.UpdateRevision = "some-new-revision"
				sts.Status.ReadyReplicas = 0

				Expect(client.Status().Update(ctx, sts)).To(Succeed())
			})

			It("does not trigger the controller to run rabbitmq-queues rebalance all", func() {
				By("never setting the annotation on the CR", func() {
					Consistently(func() map[string]string {
						rmq := &rabbitmqv1beta1.RabbitmqCluster{}
						err := client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)
						Expect(err).ToNot(HaveOccurred())
						return rmq.ObjectMeta.Annotations
					}, 5).ShouldNot(HaveKey("rabbitmq.com/queueRebalanceNeededAt"))
				})

				By("not running the rebalance command once all nodes are up", func() {
					sts.Status.CurrentReplicas = 1
					sts.Status.CurrentRevision = "some-new-revision"
					sts.Status.UpdatedReplicas = 1
					sts.Status.UpdateRevision = "some-new-revision"
					sts.Status.ReadyReplicas = 1
					Expect(client.Status().Update(ctx, sts)).To(Succeed())
					Consistently(func() map[string]string {
						rmq := &rabbitmqv1beta1.RabbitmqCluster{}
						err := client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)
						Expect(err).ToNot(HaveOccurred())
						return rmq.ObjectMeta.Annotations
					}, 5).ShouldNot(HaveKey("rabbitmq.com/queueRebalanceNeededAt"))
					Expect(fakeExecutor.ExecutedCommands()).NotTo(ContainElement(command{"sh", "-c", "rabbitmq-queues rebalance all"}))
				})
			})
		})
	})

	When("the cluster needs version annotations", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      fmt.Sprintf("rabbitmq-version-annotation-%d", time.Now().UnixNano()),
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Replicas: new(int32(1)),
				},
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("does not fetch version if statefulset is not ready", func() {
			sts := statefulSet(ctx, cluster)
			sts.Status.ReadyReplicas = 0
			sts.Status.Replicas = 1
			Expect(client.Status().Update(ctx, sts)).To(Succeed())

			// Wait for the controller to reconcile and requeue because replicas are not ready
			// We verify the annotation is not set
			Consistently(func() map[string]string {
				rmq := &rabbitmqv1beta1.RabbitmqCluster{}
				err := client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)
				Expect(err).ToNot(HaveOccurred())
				return rmq.ObjectMeta.Annotations
			}, 5).ShouldNot(HaveKey(rabbitmqv1beta1.RabbitmqVersionAnnotation))
		})

		It("attempts to fetch version if statefulset is ready and handles error gracefully", func() {
			fakeRabbitmqFactory.client = &fakeRabbitmqClient{
				err: fmt.Errorf("connection refused"),
			}

			sts := statefulSet(ctx, cluster)
			sts.Status.ReadyReplicas = 1
			sts.Status.Replicas = 1
			sts.Status.CurrentReplicas = 1
			sts.Status.UpdatedReplicas = 1
			sts.Status.CurrentRevision = sts.Status.UpdateRevision
			Expect(client.Status().Update(ctx, sts)).To(Succeed())

			// Wait for the controller to reconcile. It will try to fetch the version,
			// but since the client returns an error, it will fail gracefully.
			// It will log the error but will not crash.
			Consistently(func() map[string]string {
				rmq := &rabbitmqv1beta1.RabbitmqCluster{}
				err := client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)
				Expect(err).ToNot(HaveOccurred())
				return rmq.ObjectMeta.Annotations
			}, 3).ShouldNot(HaveKey(rabbitmqv1beta1.RabbitmqVersionAnnotation))
		})

		It("fetches and sets version when overview call is successful", func() {
			fakeRabbitmqFactory.client = &fakeRabbitmqClient{
				overview: &rabbithole.Overview{
					RabbitMQVersion: "3.13.0",
					ErlangVersion:   "26.2.1",
				},
				err: nil,
			}

			sts := statefulSet(ctx, cluster)
			sts.Status.ReadyReplicas = 1
			sts.Status.Replicas = 1
			sts.Status.CurrentReplicas = 1
			sts.Status.UpdatedReplicas = 1
			sts.Status.CurrentRevision = sts.Status.UpdateRevision
			Expect(client.Status().Update(ctx, sts)).To(Succeed())

			// The controller should reconcile and update the annotations
			Eventually(func() map[string]string {
				rmq := &rabbitmqv1beta1.RabbitmqCluster{}
				err := client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)
				Expect(err).ToNot(HaveOccurred())
				return rmq.ObjectMeta.Annotations
			}, 5).Should(And(
				HaveKeyWithValue(rabbitmqv1beta1.RabbitmqVersionAnnotation, "3.13.0"),
				HaveKeyWithValue(rabbitmqv1beta1.ErlangVersionAnnotation, "26.2.1"),
			))
		})

		It("updates annotations when RabbitMQ and Erlang versions change after upgrade", func() {
			rmq := &rabbitmqv1beta1.RabbitmqCluster{}
			Expect(client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)).To(Succeed())
			if rmq.Annotations == nil {
				rmq.Annotations = make(map[string]string)
			}
			rmq.Annotations[rabbitmqv1beta1.RabbitmqVersionAnnotation] = "3.12.0"
			rmq.Annotations[rabbitmqv1beta1.ErlangVersionAnnotation] = "26.1.0"
			Expect(client.Update(ctx, rmq)).To(Succeed())

			fakeRabbitmqFactory.client = &fakeRabbitmqClient{
				overview: &rabbithole.Overview{
					RabbitMQVersion: "3.13.0",
					ErlangVersion:   "26.2.1",
				},
				err: nil,
			}

			sts := statefulSet(ctx, cluster)
			sts.Status.ReadyReplicas = 1
			sts.Status.Replicas = 1
			sts.Status.CurrentReplicas = 1
			sts.Status.UpdatedReplicas = 1
			sts.Status.CurrentRevision = sts.Status.UpdateRevision
			Expect(client.Status().Update(ctx, sts)).To(Succeed())

			Eventually(func() map[string]string {
				rmq := &rabbitmqv1beta1.RabbitmqCluster{}
				err := client.Get(ctx, types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)
				Expect(err).ToNot(HaveOccurred())
				return rmq.ObjectMeta.Annotations
			}, 5).Should(And(
				HaveKeyWithValue(rabbitmqv1beta1.RabbitmqVersionAnnotation, "3.13.0"),
				HaveKeyWithValue(rabbitmqv1beta1.ErlangVersionAnnotation, "26.2.1"),
			))
		})
	})
})
