/*
RabbitMQ Cluster Operator

Copyright 2020 VMware, Inc. All Rights Reserved.

This product is licensed to you under the Mozilla Public license, Version 2.0 (the "License").  You may not use this product except in compliance with the Mozilla Public License.

This product may include a number of subcomponents with separate copyright notices and license terms. Your use of these subcomponents is subject to the terms and conditions of the subcomponent's license, as noted in the LICENSE file.
*/

package controllers_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"k8s.io/utils/ptr"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	. "github.com/onsi/ginkgo/v2"

	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	controllers "github.com/rabbitmq/cluster-operator/v2/internal/controller"
	"github.com/rabbitmq/cluster-operator/v2/internal/resource"
	"github.com/rabbitmq/cluster-operator/v2/internal/status"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	k8sresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	runtimeClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	ClusterCreationTimeout = 10 * time.Second
	ClusterDeletionTimeout = 5 * time.Second
)

var _ = Describe("RabbitmqClusterController", func() {

	var (
		cluster          *rabbitmqv1beta1.RabbitmqCluster
		suffix           string
		defaultNamespace = "default"
	)

	Context("default settings", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-one",
				Namespace: defaultNamespace,
			}

			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("works", func() {
			By("populating the image spec with the default image", func() {
				fetchedCluster := &rabbitmqv1beta1.RabbitmqCluster{}
				Expect(client.Get(ctx, runtimeClient.ObjectKeyFromObject(cluster), fetchedCluster)).To(Succeed())
				Expect(fetchedCluster.Spec.Image).To(Equal(defaultRabbitmqImage))
			})

			var sts *appsv1.StatefulSet
			By("creating a statefulset with default configurations", func() {
				sts = statefulSet(ctx, cluster)

				Expect(sts.Name).To(Equal(cluster.ChildResourceName("server")))

				Expect(sts.Spec.VolumeClaimTemplates).To(HaveLen(1))
				Expect(sts.Spec.VolumeClaimTemplates[0].Spec.StorageClassName).To(BeNil())
			})

			By("setting the default imagePullSecrets", func() {
				Expect(sts.Spec.Template.Spec.ImagePullSecrets).To(ConsistOf(
					[]corev1.LocalObjectReference{
						{
							Name: "image-secret-1",
						},
						{
							Name: "image-secret-2",
						},
						{
							Name: "image-secret-3",
						},
					},
				))
			})

			By("setting the default StartupProbe", func() {
				rabbitmqContainer := sts.Spec.Template.Spec.Containers[0]
				Expect(rabbitmqContainer.Name).To(Equal("rabbitmq"))
				Expect(rabbitmqContainer.StartupProbe).NotTo(BeNil())
				Expect(rabbitmqContainer.StartupProbe.ProbeHandler.HTTPGet).NotTo(BeNil())
				Expect(rabbitmqContainer.StartupProbe.ProbeHandler.HTTPGet.Path).To(Equal("/api/health/checks/reached-target-cluster-size"))
				Expect(rabbitmqContainer.StartupProbe.ProbeHandler.HTTPGet.Port).To(Equal(intstr.FromString("management")))
				Expect(rabbitmqContainer.StartupProbe.ProbeHandler.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTP))
				Expect(rabbitmqContainer.StartupProbe.InitialDelaySeconds).To(BeEquivalentTo(10))
				Expect(rabbitmqContainer.StartupProbe.TimeoutSeconds).To(BeEquivalentTo(5))
				Expect(rabbitmqContainer.StartupProbe.PeriodSeconds).To(BeEquivalentTo(10))
				Expect(rabbitmqContainer.StartupProbe.FailureThreshold).To(BeEquivalentTo(30))
			})

			By("creating the server conf configmap", func() {
				cfm := configMap(ctx, cluster, "server-conf")
				Expect(cfm.Name).To(Equal(cluster.ChildResourceName("server-conf")))
				Expect(cfm.OwnerReferences[0].Name).To(Equal(cluster.Name))
			})

			By("creating the plugins conf configmap", func() {
				cfm := configMap(ctx, cluster, "plugins-conf")
				Expect(cfm.Name).To(Equal(cluster.ChildResourceName("plugins-conf")))
				Expect(cfm.OwnerReferences[0].Name).To(Equal(cluster.Name))
			})

			By("creating a rabbitmq default-user secret", func() {
				secretName := cluster.ChildResourceName("default-user")
				secret, err := clientSet.CoreV1().Secrets(cluster.Namespace).Get(ctx, secretName, metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())
				Expect(secret.Name).To(Equal(secretName))
				Expect(secret.OwnerReferences[0].Name).To(Equal(cluster.Name))
			})

			By("creating an erlang cookie secret", func() {
				secretName := cluster.ChildResourceName("erlang-cookie")
				secret, err := clientSet.CoreV1().Secrets(cluster.Namespace).Get(ctx, secretName, metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())
				Expect(secret.Name).To(Equal(secretName))
				Expect(secret.OwnerReferences[0].Name).To(Equal(cluster.Name))
			})

			By("creating a rabbitmq service", func() {
				svc := service(ctx, cluster, "")
				Expect(svc.Name).To(Equal(cluster.ChildResourceName("")))
				Expect(svc.OwnerReferences[0].Name).To(Equal(cluster.Name))
				Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
			})

			By("creating a rabbitmq headless service", func() {
				svc := service(ctx, cluster, "nodes")
				Expect(svc.Name).To(Equal(cluster.ChildResourceName("nodes")))
				Expect(svc.OwnerReferences[0].Name).To(Equal(cluster.Name))
			})

			By("creating a service account", func() {
				serviceAccountName := cluster.ChildResourceName("server")
				serviceAccount, err := clientSet.CoreV1().ServiceAccounts(cluster.Namespace).Get(ctx, serviceAccountName, metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())
				Expect(serviceAccount.Name).To(Equal(serviceAccountName))
				Expect(serviceAccount.OwnerReferences[0].Name).To(Equal(cluster.Name))
			})

			By("creating a role", func() {
				roleName := cluster.ChildResourceName("peer-discovery")
				role, err := clientSet.RbacV1().Roles(cluster.Namespace).Get(ctx, roleName, metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())
				Expect(role.Name).To(Equal(roleName))
				Expect(role.OwnerReferences[0].Name).To(Equal(cluster.Name))
			})

			By("creating a role binding", func() {
				roleBindingName := cluster.ChildResourceName("server")
				roleBinding, err := clientSet.RbacV1().RoleBindings(cluster.Namespace).Get(ctx, roleBindingName, metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())
				Expect(roleBinding.Name).To(Equal(roleBindingName))
				Expect(roleBinding.OwnerReferences[0].Name).To(Equal(cluster.Name))
			})
			By("recording SuccessfulCreate events for all child resources", func() {
				allEventMsgs := aggregateEventMsgs(ctx, cluster, "SuccessfulCreate")
				Expect(allEventMsgs).To(SatisfyAll(
					ContainSubstring("created resource %s of Type *v1.StatefulSet", cluster.ChildResourceName("server")),
					ContainSubstring("created resource %s of Type *v1.Service", cluster.ChildResourceName("")),
					ContainSubstring("created resource %s of Type *v1.Service", cluster.ChildResourceName("nodes")),
					ContainSubstring("created resource %s of Type *v1.ConfigMap", cluster.ChildResourceName("plugins-conf")),
					ContainSubstring("created resource %s of Type *v1.ConfigMap", cluster.ChildResourceName("server-conf")),
					ContainSubstring("created resource %s of Type *v1.Secret", cluster.ChildResourceName("erlang-cookie")),
					ContainSubstring("created resource %s of Type *v1.Secret", cluster.ChildResourceName("default-user")),
					ContainSubstring("created resource %s of Type *v1.ServiceAccount", cluster.ChildResourceName("server")),
					ContainSubstring("created resource %s of Type *v1.Role", cluster.ChildResourceName("peer-discovery")),
					ContainSubstring("created resource %s of Type *v1.RoleBinding", cluster.ChildResourceName("server")),
				))
			})
		})
	})

	Context("default user from additionalConfig", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-default-user-from-config",
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Rabbitmq: rabbitmqv1beta1.RabbitmqClusterConfigurationSpec{
						AdditionalConfig: "default_user = my-user\ndefault_pass = my-password",
					},
				},
			}

			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("should use the credentials from additionalConfig in the default-user secret", func() {
			secretName := cluster.ChildResourceName("default-user")
			secret, err := clientSet.CoreV1().Secrets(cluster.Namespace).Get(ctx, secretName, metav1.GetOptions{})
			Expect(err).NotTo(HaveOccurred())
			Expect(string(secret.Data["username"])).To(Equal("my-user"))
			Expect(string(secret.Data["password"])).To(Equal("my-password"))
		})
	})

	Context("Annotations set on the instance", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-annotations",
				Namespace: defaultNamespace,
				Annotations: map[string]string{
					"my-annotation": "this-annotation",
				},
			}

			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("adds annotations to child resources", func() {
			headlessSvc := service(ctx, cluster, "nodes")
			Expect(headlessSvc.Annotations).Should(HaveKeyWithValue("my-annotation", "this-annotation"))

			sts := statefulSet(ctx, cluster)
			Expect(sts.Annotations).Should(HaveKeyWithValue("my-annotation", "this-annotation"))
		})

	})

	Context("Vault is enabled for DefaultUser", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-vault",
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					SecretBackend: rabbitmqv1beta1.SecretBackend{
						Vault: &rabbitmqv1beta1.VaultSpec{
							Role:            "some-role",
							DefaultUserPath: "some-path",
						},
					},
				},
			}

			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("applies the Vault configuration", func() {
			By("not exposing DefaultUser or its Binding as status")
			Expect(cluster).NotTo(BeNil())
			Expect(cluster.Status).NotTo(BeNil())
			Expect(cluster.Status.DefaultUser).To(BeNil())
			Expect(cluster.Status.Binding).To(BeNil())
			By("setting the default user updater image to the controller default")
			fetchedCluster := &rabbitmqv1beta1.RabbitmqCluster{}
			Expect(client.Get(ctx, runtimeClient.ObjectKeyFromObject(cluster), fetchedCluster)).To(Succeed())
			Expect(fetchedCluster.Spec.SecretBackend.Vault.DefaultUserUpdaterImage).To(PointTo(Equal(defaultUserUpdaterImage)))
		})
	})

	Context("ImagePullSecret configure on the instance", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-two",
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					ImagePullSecrets: []corev1.LocalObjectReference{{Name: "rabbit-two-secret"}},
				},
			}

			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("configures the imagePullSecret on sts correctly", func() {
			By("using the instance spec secret", func() {
				sts := statefulSet(ctx, cluster)
				Expect(sts.Spec.Template.Spec.ImagePullSecrets).Should(ContainElement(corev1.LocalObjectReference{Name: "rabbit-two-secret"}))
			})
		})
	})

	Context("Affinity configurations", func() {
		var affinity = &corev1.Affinity{
			PodAffinity: &corev1.PodAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{
					{
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								"affinity-label": "anti-affinity",
							},
						},
						TopologyKey: "kubernetes.io/hostname",
					},
				},
			},
		}
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-affinity",
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Affinity: affinity,
				},
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
		})

		It("adds the affinity rules to pod spec", func() {
			sts := statefulSet(ctx, cluster)
			podSpecAffinity := sts.Spec.Template.Spec.Affinity
			Expect(podSpecAffinity).To(Equal(affinity))
		})
	})

	Context("Service configurations", func() {
		DescribeTable("preserves allocated NodePorts for additional override ports", func(serviceType, overrideType corev1.ServiceType) {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      fmt.Sprintf("rabbit-nodeport-%d", time.Now().UnixNano()),
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Service: rabbitmqv1beta1.RabbitmqClusterServiceSpec{
						Type:           serviceType,
						IPFamilyPolicy: ptr.To(corev1.IPFamilyPolicySingleStack),
					},
					Override: rabbitmqv1beta1.RabbitmqClusterOverrideSpec{
						Service: &rabbitmqv1beta1.Service{
							Spec: &corev1.ServiceSpec{
								Type: overrideType,
								Ports: []corev1.ServicePort{{
									Name:       "additional-port",
									Protocol:   corev1.ProtocolTCP,
									Port:       15535,
									TargetPort: intstr.FromInt(15535),
								}},
							},
						},
					},
				},
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
			statefulSet(ctx, cluster)

			svc := service(ctx, cluster, "")
			Expect(svc.Spec.Ports).To(HaveLen(4))
			for _, port := range svc.Spec.Ports {
				Expect(port.NodePort).To(BeNumerically(">", 0))
			}
			initialPorts := svc.Spec.Ports
			initialResourceVersion := svc.ResourceVersion

			By("avoiding an update even when the API server would preserve omitted NodePorts")
			builder := resource.RabbitmqResourceBuilder{Instance: cluster, Scheme: client.Scheme()}
			reconciledService := &corev1.Service{Name: svc.Name, Namespace: svc.Namespace}
			operation, err := controllerutil.CreateOrUpdate(ctx, client, reconciledService, func() error {
				return builder.Service().Update(reconciledService)
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(operation).To(Equal(controllerutil.OperationResultNone))

			By("reconciling unrelated spec changes without updating the Service")
			for gracePeriod := int64(30); gracePeriod < 33; gracePeriod++ {
				Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
					r.Spec.TerminationGracePeriodSeconds = ptr.To(gracePeriod)
				})).To(Succeed())
				// Services are reconciled before the StatefulSet, so observing the
				// updated pod template confirms this spec change was reconciled.
				Eventually(func() *int64 {
					return statefulSet(ctx, cluster).Spec.Template.Spec.TerminationGracePeriodSeconds
				}, ClusterCreationTimeout).Should(Equal(ptr.To(gracePeriod)))

				svc = service(ctx, cluster, "")
				Expect(svc.Spec.Ports).To(Equal(initialPorts))
				Expect(svc.ResourceVersion).To(Equal(initialResourceVersion))
			}

			By("removing the additional port when its override is removed")
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.Override.Service.Spec.Ports = nil
			})).To(Succeed())
			Eventually(func() []corev1.ServicePort {
				return service(ctx, cluster, "").Spec.Ports
			}, ClusterCreationTimeout).Should(HaveLen(3))
			Expect(service(ctx, cluster, "").Spec.Ports).NotTo(ContainElement(HaveField("Name", "additional-port")))

			By("clearing NodePorts when changing to ClusterIP")
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.Override.Service.Spec.Type = corev1.ServiceTypeClusterIP
			})).To(Succeed())
			Eventually(func() corev1.ServiceType {
				return service(ctx, cluster, "").Spec.Type
			}, ClusterCreationTimeout).Should(Equal(corev1.ServiceTypeClusterIP))
			for _, port := range service(ctx, cluster, "").Spec.Ports {
				Expect(port.NodePort).To(BeZero())
			}
		},
			Entry("with a NodePort service", corev1.ServiceTypeNodePort, corev1.ServiceType("")),
			Entry("with a LoadBalancer service", corev1.ServiceTypeLoadBalancer, corev1.ServiceType("")),
			Entry("with NodePort configured only in the override", corev1.ServiceTypeClusterIP, corev1.ServiceTypeNodePort),
		)

		It("creates the service type and annotations as configured in instance spec", func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbit-service-2",
				Namespace: defaultNamespace,
			}
			cluster.Spec.Service.Type = "LoadBalancer"
			cluster.Spec.Service.Annotations = map[string]string{"annotations": "cr-annotation"}

			Expect(client.Create(ctx, cluster)).To(Succeed())

			clientSvc := service(ctx, cluster, "")
			Expect(clientSvc.Spec.Type).Should(Equal(corev1.ServiceTypeLoadBalancer))
			Expect(clientSvc.Annotations).Should(HaveKeyWithValue("annotations", "cr-annotation"))
		})

		It("creates the service with the expected IP family policy", func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name: "rabbit-with-ip-family", Namespace: defaultNamespace,
			}
			cluster.Spec.Service.IPFamilyPolicy = ptr.To(corev1.IPFamilyPolicyPreferDualStack)

			Expect(client.Create(ctx, cluster)).To(Succeed())

			clientSvc := service(ctx, cluster, "")
			Expect(clientSvc.Spec.IPFamilyPolicy).ToNot(BeNil())
			Expect(clientSvc.Spec.IPFamilyPolicy).To(BeEquivalentTo(new("PreferDualStack")))

			headlessSvc := service(ctx, cluster, "nodes")
			Expect(headlessSvc.Spec.IPFamilyPolicy).ToNot(BeNil())
			Expect(headlessSvc.Spec.IPFamilyPolicy).To(BeEquivalentTo(new("PreferDualStack")))
		})
	})

	Context("Resource requirements configurations", func() {
		It("uses resource requirements from instance spec when provided", func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbit-resource-2",
				Namespace: defaultNamespace,
			}
			cluster.Spec.Resources = &corev1.ResourceRequirements{
				Limits: map[corev1.ResourceName]k8sresource.Quantity{
					corev1.ResourceMemory: k8sresource.MustParse("4Gi"),
				},
				Requests: map[corev1.ResourceName]k8sresource.Quantity{
					corev1.ResourceMemory: k8sresource.MustParse("4Gi"),
				},
			}

			Expect(client.Create(ctx, cluster)).To(Succeed())

			sts := statefulSet(ctx, cluster)

			actualResources := sts.Spec.Template.Spec.Containers[0].Resources
			expectedResources := corev1.ResourceRequirements{
				Limits: map[corev1.ResourceName]k8sresource.Quantity{
					corev1.ResourceMemory: k8sresource.MustParse("4Gi"),
				},
				Requests: map[corev1.ResourceName]k8sresource.Quantity{
					corev1.ResourceMemory: k8sresource.MustParse("4Gi"),
				},
			}

			Expect(actualResources).To(Equal(expectedResources))

		})
	})

	Context("Persistence configurations", func() {
		It("creates the RabbitmqCluster with the specified storage from instance spec", func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbit-persistence-1",
				Namespace: defaultNamespace,
			}
			storageClassName := "my-storage-class"
			cluster.Spec.Persistence.StorageClassName = &storageClassName
			storage := k8sresource.MustParse("100Gi")
			cluster.Spec.Persistence.Storage = &storage
			Expect(client.Create(ctx, cluster)).To(Succeed())

			sts := statefulSet(ctx, cluster)

			Expect(sts.Spec.VolumeClaimTemplates).To(HaveLen(1))
			Expect(*sts.Spec.VolumeClaimTemplates[0].Spec.StorageClassName).To(Equal("my-storage-class"))
			actualStorageCapacity := sts.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage]
			Expect(actualStorageCapacity).To(Equal(k8sresource.MustParse("100Gi")))
		})
	})

	Context("Custom Resource updates", FlakeAttempts(3), func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      fmt.Sprintf("cr-update-%d-%d", GinkgoParallelProcess(), time.Now().Unix()),
				Namespace: defaultNamespace,
			}

			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("the service annotations are updated", func() {
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.Service.Annotations = map[string]string{"test-key": "test-value"}
			})).To(Succeed())

			Eventually(func() map[string]string {
				svc := service(ctx, cluster, "")
				return svc.Annotations
			}, 3).Should(HaveKeyWithValue("test-key", "test-value"))

			// verify that SuccessfulUpdate event is recorded for the service
			Eventually(func() string {
				return aggregateEventMsgs(ctx, cluster, "SuccessfulUpdate")
			}, 5).Should(ContainSubstring("updated resource %s of Type *v1.Service", cluster.ChildResourceName("")))
		})

		It("the CPU and memory requirements are updated", func() {
			var resourceRequirements corev1.ResourceRequirements
			expectedRequirements := &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    k8sresource.MustParse("1100m"),
					corev1.ResourceMemory: k8sresource.MustParse("5Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    k8sresource.MustParse("1200m"),
					corev1.ResourceMemory: k8sresource.MustParse("6Gi"),
				},
			}

			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.Resources = expectedRequirements
			})).To(Succeed())

			Eventually(func() corev1.ResourceList {
				sts := statefulSet(ctx, cluster)
				resourceRequirements = sts.Spec.Template.Spec.Containers[0].Resources
				return resourceRequirements.Requests
			}, 3).Should(HaveKeyWithValue(corev1.ResourceCPU, expectedRequirements.Requests[corev1.ResourceCPU]))
			Expect(resourceRequirements.Limits).To(HaveKeyWithValue(corev1.ResourceCPU, expectedRequirements.Limits[corev1.ResourceCPU]))

			Expect(resourceRequirements.Requests).To(HaveKeyWithValue(corev1.ResourceMemory, expectedRequirements.Requests[corev1.ResourceMemory]))
			Expect(resourceRequirements.Limits).To(HaveKeyWithValue(corev1.ResourceMemory, expectedRequirements.Limits[corev1.ResourceMemory]))

			// verify that SuccessfulUpdate event is recorded for the StatefulSet
			Eventually(func() string {
				return aggregateEventMsgs(ctx, cluster, "SuccessfulUpdate")
			}).
				Within(5 * time.Second).
				WithPolling(time.Second).
				Should(ContainSubstring("updated resource %s of Type *v1.StatefulSet", cluster.ChildResourceName("server")))
		})

		It("the rabbitmq image is updated", func() {
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.Image = "rabbitmq:3.8.0"
			})).To(Succeed())

			Eventually(func() string {
				sts := statefulSet(ctx, cluster)
				return sts.Spec.Template.Spec.Containers[0].Image
			}, 3).Should(Equal("rabbitmq:3.8.0"))
		})

		It("the rabbitmq ImagePullSecret is updated", func() {
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "my-new-secret"}}
			})).To(Succeed())

			Eventually(func() []corev1.LocalObjectReference {
				sts := statefulSet(ctx, cluster)
				return sts.Spec.Template.Spec.ImagePullSecrets
			}, 3).Should(ConsistOf(corev1.LocalObjectReference{Name: "my-new-secret"}))
		})

		It("labels are updated", func() {
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Labels = make(map[string]string)
				r.Labels["foo"] = "bar"
			})).To(Succeed())

			Eventually(func() map[string]string {
				svc := service(ctx, cluster, "")
				return svc.Labels
			}, 3).Should(HaveKeyWithValue("foo", "bar"))
			Eventually(func() map[string]string {
				sts := statefulSet(ctx, cluster)
				return sts.Labels
			}, 3).Should(HaveKeyWithValue("foo", "bar"))
		})

		When("the plugin configuration is updated", func() {
			It("updates the secret port configuration", func() {
				Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
					r.Spec.Rabbitmq.AdditionalPlugins = []rabbitmqv1beta1.Plugin{"rabbitmq_stream"}
				})).To(Succeed())

				Eventually(func() map[string][]byte {
					secret, err := clientSet.CoreV1().Secrets(cluster.Namespace).Get(ctx, cluster.ChildResourceName("default-user"), metav1.GetOptions{})
					Expect(err).NotTo(HaveOccurred())
					return secret.Data
				}).Should(HaveKeyWithValue("stream-port", []byte("5552")))
			})
		})

		When("instance annotations are updated", func() {
			annotationKey := "anno-key"
			annotationValue := "anno-value"

			BeforeEach(func() {
				Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
					r.Annotations = make(map[string]string)
					r.Annotations[annotationKey] = annotationValue
				})).To(Succeed())
			})

			It("updates annotations for services", func() {
				Eventually(func() map[string]string {
					svc := service(ctx, cluster, "nodes")
					return svc.Annotations
				}, 3).Should(HaveKeyWithValue(annotationKey, annotationValue))

				Eventually(func() map[string]string {
					svc := service(ctx, cluster, "")
					return svc.Annotations
				}, 3).Should(HaveKeyWithValue(annotationKey, annotationValue))
			})

			It("updates annotations for stateful set", func() {
				Eventually(func() map[string]string {
					sts := statefulSet(ctx, cluster)
					return sts.Annotations
				}, 3).Should(HaveKeyWithValue(annotationKey, annotationValue))
			})

			It("updates annotations for role binding", func() {
				Eventually(func() map[string]string {
					roleBinding, err := clientSet.RbacV1().RoleBindings(cluster.Namespace).Get(ctx, cluster.ChildResourceName("server"), metav1.GetOptions{})
					Expect(err).NotTo(HaveOccurred())
					return roleBinding.Annotations
				}, 3).Should(HaveKeyWithValue(annotationKey, annotationValue))
			})

			It("updates annotations for role", func() {
				Eventually(func() map[string]string {
					roleBinding, err := clientSet.RbacV1().Roles(cluster.Namespace).Get(ctx, cluster.ChildResourceName("peer-discovery"), metav1.GetOptions{})
					Expect(err).NotTo(HaveOccurred())
					return roleBinding.Annotations
				}, 3).Should(HaveKeyWithValue(annotationKey, annotationValue))
			})

			It("updates annotations for service account", func() {
				Eventually(func() map[string]string {
					roleBinding, err := clientSet.CoreV1().ServiceAccounts(cluster.Namespace).Get(ctx, cluster.ChildResourceName("server"), metav1.GetOptions{})
					Expect(err).NotTo(HaveOccurred())
					return roleBinding.Annotations
				}, 3).Should(HaveKeyWithValue(annotationKey, annotationValue))
			})

			It("updates annotations for secrets", func() {
				Eventually(func() map[string]string {
					roleBinding, err := clientSet.CoreV1().Secrets(cluster.Namespace).Get(ctx, cluster.ChildResourceName("default-user"), metav1.GetOptions{})
					Expect(err).NotTo(HaveOccurred())
					return roleBinding.Annotations
				}, 3).Should(HaveKeyWithValue(annotationKey, annotationValue))

				Eventually(func() map[string]string {
					roleBinding, err := clientSet.CoreV1().Secrets(cluster.Namespace).Get(ctx, cluster.ChildResourceName("erlang-cookie"), metav1.GetOptions{})
					Expect(err).NotTo(HaveOccurred())
					return roleBinding.Annotations
				}, 3).Should(HaveKeyWithValue(annotationKey, annotationValue))
			})
		})

		When("the RabbitMQ version is upgraded to 4.1.0 or greater", func() {
			It("deletes the peer-discovery Role and RoleBinding but keeps the ServiceAccount", func() {
				// First, ensure the resources exist
				_, err := clientSet.CoreV1().ServiceAccounts(cluster.Namespace).Get(ctx, cluster.ChildResourceName("server"), metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())

				_, err = clientSet.RbacV1().Roles(cluster.Namespace).Get(ctx, cluster.ChildResourceName("peer-discovery"), metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())

				_, err = clientSet.RbacV1().RoleBindings(cluster.Namespace).Get(ctx, cluster.ChildResourceName("server"), metav1.GetOptions{})
				Expect(err).NotTo(HaveOccurred())

				// Upgrade to 4.1.5
				Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
					if r.Annotations == nil {
						r.Annotations = make(map[string]string)
					}
					r.Annotations[rabbitmqv1beta1.RabbitmqVersionAnnotation] = "4.1.5"
				})).To(Succeed())

				// Verify Role and RoleBinding are deleted
				Eventually(func() bool {
					_, err := clientSet.RbacV1().Roles(cluster.Namespace).Get(ctx, cluster.ChildResourceName("peer-discovery"), metav1.GetOptions{})
					return apierrors.IsNotFound(err)
				}, 5).Should(BeTrueBecause("Role should be deleted when version >= 4.1.0"))

				Eventually(func() bool {
					_, err := clientSet.RbacV1().RoleBindings(cluster.Namespace).Get(ctx, cluster.ChildResourceName("server"), metav1.GetOptions{})
					return apierrors.IsNotFound(err)
				}, 5).Should(BeTrueBecause("RoleBinding should be deleted when version >= 4.1.0"))

				// Verify the ServiceAccount is kept (other integrations such as Vault Kubernetes auth may rely on it)
				Consistently(func() bool {
					_, err := clientSet.CoreV1().ServiceAccounts(cluster.Namespace).Get(ctx, cluster.ChildResourceName("server"), metav1.GetOptions{})
					return err == nil
				}, 3).Should(BeTrueBecause("ServiceAccount should be kept when version >= 4.1.0"))
			})
		})

		It("service type is updated", func() {
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.Service.Type = "NodePort"
			})).To(Succeed())

			Eventually(func() string {
				svc := service(ctx, cluster, "")
				return string(svc.Spec.Type)
			}, 3).Should(Equal("NodePort"))
		})

		It("affinity rules are updated", func() {
			affinity := &corev1.Affinity{
				NodeAffinity: &corev1.NodeAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
						NodeSelectorTerms: []corev1.NodeSelectorTerm{
							{
								MatchExpressions: []corev1.NodeSelectorRequirement{
									{
										Key:      "foo",
										Operator: "Exists",
										Values:   nil,
									},
								},
							},
						},
					},
				},
			}

			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.Affinity = affinity
			})).To(Succeed())

			Eventually(func() *corev1.Affinity {
				sts := statefulSet(ctx, cluster)
				return sts.Spec.Template.Spec.Affinity
			}, 3).Should(Equal(affinity))

			Expect(client.Get(
				ctx,
				types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace},
				cluster,
			)).To(Succeed())

			affinity = nil
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.Affinity = affinity
			})).To(Succeed())
			Eventually(func() *corev1.Affinity {
				sts := statefulSet(ctx, cluster)
				return sts.Spec.Template.Spec.Affinity
			}, 3).Should(BeNil())
		})
	})

	Context("Recreate child resources after deletion", func() {
		var (
			svcName             string
			headlessServiceName string
			stsName             string
			configMapName       string
		)
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-delete",
				Namespace: defaultNamespace,
			}
			svcName = cluster.ChildResourceName("")
			headlessServiceName = cluster.ChildResourceName("nodes")
			stsName = cluster.ChildResourceName("server")
			configMapName = cluster.ChildResourceName("server-conf")

			Expect(client.Create(ctx, cluster)).To(Succeed())
			time.Sleep(500 * time.Millisecond)
		})

		AfterEach(func() {
			Expect(client.Delete(ctx, cluster)).To(Succeed())
		})

		It("recreates child resources after deletion", func() {
			oldConfMap := configMap(ctx, cluster, "server-conf")
			oldClientSvc := service(ctx, cluster, "")
			oldHeadlessSvc := service(ctx, cluster, "nodes")
			oldSts := statefulSet(ctx, cluster)

			Expect(clientSet.AppsV1().StatefulSets(defaultNamespace).Delete(ctx, stsName, metav1.DeleteOptions{})).NotTo(HaveOccurred())
			Expect(clientSet.CoreV1().ConfigMaps(defaultNamespace).Delete(ctx, configMapName, metav1.DeleteOptions{})).NotTo(HaveOccurred())
			Expect(clientSet.CoreV1().Services(defaultNamespace).Delete(ctx, svcName, metav1.DeleteOptions{})).NotTo(HaveOccurred())
			Expect(clientSet.CoreV1().Services(defaultNamespace).Delete(ctx, headlessServiceName, metav1.DeleteOptions{})).NotTo(HaveOccurred())

			Eventually(func() bool {
				sts := statefulSet(ctx, cluster)
				return string(sts.UID) != string(oldSts.UID)
			}, 10).Should(BeTrue())

			Eventually(func() bool {
				clientSvc := service(ctx, cluster, "")
				return string(clientSvc.UID) != string(oldClientSvc.UID)
			}, 5).Should(BeTrue())

			Eventually(func() bool {
				headlessSvc := service(ctx, cluster, "nodes")
				return string(headlessSvc.UID) != string(oldHeadlessSvc.UID)
			}, 5).Should(Not(Equal(oldHeadlessSvc.UID)))

			Eventually(func() bool {
				configMap, err := clientSet.CoreV1().ConfigMaps(defaultNamespace).Get(ctx, configMapName, metav1.GetOptions{})
				if err != nil {
					return false
				}
				return string(configMap.UID) != string(oldConfMap.UID)
			}, 5).Should(Not(Equal(oldConfMap.UID)))

		})
	})

	Context("RabbitMQ CR ReconcileSuccess condition", func() {
		var crName string

		BeforeEach(func() {
			crName = "irreconcilable"
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      crName,
				Namespace: defaultNamespace,
			}
			cluster.Spec.Replicas = new(int32(1))
		})

		It("exposes ReconcileSuccess condition", func() {
			By("setting to False when spec is not valid", func() {
				// Annotations must end in alphanumeric character. However KubeAPI will accept this manifest
				cluster.Spec.Service.Annotations = map[string]string{"thisIs-": "notValidForK8s"}
				Expect(client.Create(ctx, cluster)).To(Succeed())
				waitForClusterCreation(ctx, cluster, client)

				Eventually(func() string {
					someRabbit := &rabbitmqv1beta1.RabbitmqCluster{}
					Expect(client.Get(ctx, runtimeClient.ObjectKey{
						Name:      crName,
						Namespace: defaultNamespace,
					}, someRabbit)).To(Succeed())

					for i := range someRabbit.Status.Conditions {
						if someRabbit.Status.Conditions[i].Type == status.ReconcileSuccess {
							return fmt.Sprintf("ReconcileSuccess status: %s", someRabbit.Status.Conditions[i].Status)
						}
					}
					return "ReconcileSuccess status: condition not present"
				}, 5).Should(Equal("ReconcileSuccess status: False"))
			})
		})

		When("the resource builder fails", func() {
			var (
				fakeClient runtimeClient.Client
				reconciler *controllers.RabbitmqClusterReconciler
			)

			BeforeEach(func() {
				storage := k8sresource.MustParse("10Gi")
				cluster.Spec.Persistence.Storage = &storage
				cluster.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						Selector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"my-label": "my-value"},
						},
					},
				}

				scheme := runtime.NewScheme()
				Expect(rabbitmqv1beta1.AddToScheme(scheme)).To(Succeed())
				Expect(corev1.AddToScheme(scheme)).To(Succeed())
				Expect(appsv1.AddToScheme(scheme)).To(Succeed())
				Expect(rbacv1.AddToScheme(scheme)).To(Succeed())
				Expect(discoveryv1.AddToScheme(scheme)).To(Succeed())

				fakeClient = fake.NewClientBuilder().
					WithScheme(scheme).
					WithObjects(cluster).
					WithStatusSubresource(&rabbitmqv1beta1.RabbitmqCluster{}).
					Build()

				reconciler = &controllers.RabbitmqClusterReconciler{
					Client:    fakeClient,
					APIReader: fakeClient,
					Scheme:    scheme,
					Recorder:  record.NewFakeRecorder(10),
				}
			})

			It("sets ReconcileSuccess to False", func() {
				_, err := reconciler.Reconcile(ctx, ctrl.Request{Name: crName, Namespace: defaultNamespace})
				Expect(err).To(HaveOccurred())

				updated := &rabbitmqv1beta1.RabbitmqCluster{}
				Expect(fakeClient.Get(ctx, types.NamespacedName{Name: crName, Namespace: defaultNamespace}, updated)).To(Succeed())

				var reconcileSuccess *status.RabbitmqClusterCondition
				for i := range updated.Status.Conditions {
					if updated.Status.Conditions[i].Type == status.ReconcileSuccess {
						reconcileSuccess = &updated.Status.Conditions[i]
					}
				}
				Expect(reconcileSuccess).NotTo(BeNil(), "expected a ReconcileSuccess condition to be set")
				Expect(reconcileSuccess.Status).To(Equal(corev1.ConditionFalse))
			})
		})
	})

	Context("Stateful Set Override", func() {
		var (
			q, myStorage     k8sresource.Quantity
			storageClassName string
		)

		BeforeEach(func() {
			storageClassName = "my-storage-class"
			myStorage = k8sresource.MustParse("100Gi")
			q, _ = k8sresource.ParseQuantity("10Gi")
			suffix = fmt.Sprintf("-%d", time.Now().UnixNano())
			clusterName := "rabbitmq-sts-override" + suffix
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      clusterName,
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Replicas: new(int32(10)),
					Override: rabbitmqv1beta1.RabbitmqClusterOverrideSpec{
						StatefulSet: &rabbitmqv1beta1.StatefulSet{
							Spec: &rabbitmqv1beta1.StatefulSetSpec{
								VolumeClaimTemplates: []rabbitmqv1beta1.PersistentVolumeClaim{
									{
										Name:      "persistence",
										Namespace: defaultNamespace,
										Labels: map[string]string{
											"app.kubernetes.io/name": clusterName,
										},
										Annotations: map[string]string{},
										Spec: corev1.PersistentVolumeClaimSpec{
											AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
											Resources: corev1.VolumeResourceRequirements{
												Requests: map[corev1.ResourceName]k8sresource.Quantity{
													corev1.ResourceStorage: q,
												},
											},
										},
									},
									{
										Name:      "disk-2",
										Namespace: defaultNamespace,
										Labels: map[string]string{
											"app.kubernetes.io/name": clusterName,
										},
										Spec: corev1.PersistentVolumeClaimSpec{
											Resources: corev1.VolumeResourceRequirements{
												Requests: corev1.ResourceList{
													corev1.ResourceStorage: myStorage,
												},
											},
											StorageClassName: &storageClassName,
											AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
										},
									},
								},
								Template: &rabbitmqv1beta1.PodTemplateSpec{
									Spec: &corev1.PodSpec{
										HostNetwork: false,
										Volumes: []corev1.Volume{
											{
												Name: "additional-config",
												ConfigMap: &corev1.ConfigMapVolumeSource{
													Name: "additional-config-confmap",
												},
											},
										},
										Containers: []corev1.Container{
											{
												Name:  "additional-container",
												Image: "my-great-image",
											},
										},
									},
								},
							},
						},
					},
				},
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("creates a StatefulSet with the override applied", func() {
			sts := statefulSet(ctx, cluster)
			myStorage := k8sresource.MustParse("100Gi")
			volumeMode := corev1.PersistentVolumeMode("Filesystem")
			defaultMode := int32(420)

			Expect(sts.ObjectMeta.Labels).To(Equal(map[string]string{
				"app.kubernetes.io/name":      "rabbitmq-sts-override" + suffix,
				"app.kubernetes.io/component": "rabbitmq",
				"app.kubernetes.io/part-of":   "rabbitmq",
			}))

			Expect(sts.Spec.ServiceName).To(Equal("rabbitmq-sts-override" + suffix + "-nodes"))
			Expect(sts.Spec.Selector.MatchLabels).To(Equal(map[string]string{
				"app.kubernetes.io/name": "rabbitmq-sts-override" + suffix,
			}))

			Expect(sts.Spec.VolumeClaimTemplates).To(HaveLen(2))

			Expect(sts.Spec.VolumeClaimTemplates[0].ObjectMeta.Name).To(Equal("persistence"))
			Expect(sts.Spec.VolumeClaimTemplates[0].ObjectMeta.Namespace).To(Equal("default"))
			Expect(sts.Spec.VolumeClaimTemplates[0].ObjectMeta.Labels).To(Equal(
				map[string]string{
					"app.kubernetes.io/name": "rabbitmq-sts-override" + suffix,
				}))
			Expect(sts.Spec.VolumeClaimTemplates[0].OwnerReferences[0].Name).To(Equal("rabbitmq-sts-override" + suffix))
			Expect(sts.Spec.VolumeClaimTemplates[0].Spec).To(Equal(
				corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					VolumeMode:  &volumeMode,
					Resources: corev1.VolumeResourceRequirements{
						Requests: map[corev1.ResourceName]k8sresource.Quantity{
							corev1.ResourceStorage: q,
						},
					},
				}))

			Expect(sts.Spec.VolumeClaimTemplates[1].ObjectMeta.Name).To(Equal("disk-2"))
			Expect(sts.Spec.VolumeClaimTemplates[1].ObjectMeta.Namespace).To(Equal("default"))
			Expect(sts.Spec.VolumeClaimTemplates[1].ObjectMeta.Labels).To(Equal(
				map[string]string{
					"app.kubernetes.io/name": "rabbitmq-sts-override" + suffix,
				}))
			Expect(sts.Spec.VolumeClaimTemplates[1].OwnerReferences[0].Name).To(Equal("rabbitmq-sts-override" + suffix))
			Expect(sts.Spec.VolumeClaimTemplates[1].Spec).To(Equal(
				corev1.PersistentVolumeClaimSpec{
					VolumeMode:       &volumeMode,
					StorageClassName: &storageClassName,
					Resources: corev1.VolumeResourceRequirements{
						Requests: map[corev1.ResourceName]k8sresource.Quantity{
							corev1.ResourceStorage: myStorage,
						},
					},
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				}))

			Expect(sts.Spec.Template.Spec.HostNetwork).To(BeFalse())
			Expect(sts.Spec.Template.Spec.Volumes).To(ConsistOf([]corev1.Volume{
				{
					Name: "additional-config",
					ConfigMap: &corev1.ConfigMapVolumeSource{
						Name:        "additional-config-confmap",
						DefaultMode: &defaultMode,
					},
				},
				{
					Name: "rabbitmq-confd",
					Projected: &corev1.ProjectedVolumeSource{
						Sources: []corev1.VolumeProjection{
							{
								ConfigMap: &corev1.ConfigMapProjection{
									Name: "rabbitmq-sts-override" + suffix + "-server-conf",
									Items: []corev1.KeyToPath{
										{
											Key:  "operatorDefaults.conf",
											Path: "operatorDefaults.conf",
										},
										{
											Key:  "userDefinedConfiguration.conf",
											Path: "userDefinedConfiguration.conf",
										},
									},
								},
							},
							{
								Secret: &corev1.SecretProjection{
									Name: "rabbitmq-sts-override" + suffix + "-default-user",
									Items: []corev1.KeyToPath{
										{
											Key:  "default_user.conf",
											Path: "default_user.conf",
										},
									},
								},
							},
						},
						DefaultMode: &defaultMode,
					},
				},
				{
					Name: "plugins-conf",
					ConfigMap: &corev1.ConfigMapVolumeSource{
						DefaultMode: &defaultMode,
						Name:        "rabbitmq-sts-override" + suffix + "-plugins-conf",
					},
				},

				{
					Name:     "rabbitmq-plugins",
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
				{
					Name:     "rabbitmq-erlang-cookie",
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
				{
					Name: "erlang-cookie-secret",
					Secret: &corev1.SecretVolumeSource{
						DefaultMode: &defaultMode,
						SecretName:  "rabbitmq-sts-override" + suffix + "-erlang-cookie",
					},
				},
				{
					Name: "pod-info",
					DownwardAPI: &corev1.DownwardAPIVolumeSource{
						DefaultMode: &defaultMode,
						Items: []corev1.DownwardAPIVolumeFile{
							{
								Path: "skipPreStopChecks",
								FieldRef: &corev1.ObjectFieldSelector{
									APIVersion: "v1",
									FieldPath:  fmt.Sprintf("metadata.labels['%s']", "skipPreStopChecks"),
								},
							},
						},
					},
				}}))

			Expect(extractContainer(sts.Spec.Template.Spec.Containers, "additional-container").Image).To(Equal("my-great-image"))
		})

		It("updates", func() {
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				cluster.Spec.Override.StatefulSet.Spec.Replicas = new(int32(15))
				cluster.Spec.Override.StatefulSet.Spec.Template.Spec.Containers = []corev1.Container{
					{
						Name:  "additional-container-2",
						Image: "my-great-image-2",
					},
				}
			})).To(Succeed())

			Eventually(func() int32 {
				sts := statefulSet(ctx, cluster)
				return *sts.Spec.Replicas
			}, 3).Should(Equal(int32(15)))

			Eventually(func() string {
				sts := statefulSet(ctx, cluster)
				c := extractContainer(sts.Spec.Template.Spec.Containers, "additional-container-2")
				return c.Image
			}, 3).Should(Equal("my-great-image-2"))
		})

		It("can reset the securityContext of the RabbitMQ container and initContainer to default", func() {
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				cluster.Spec.Override.StatefulSet.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{}
				cluster.Spec.Override.StatefulSet.Spec.Template.Spec.InitContainers = []corev1.Container{
					{
						Name:            "setup-container",
						SecurityContext: &corev1.SecurityContext{},
					},
				}
			})).To(Succeed())

			Eventually(func() corev1.PodSecurityContext {
				sts := statefulSet(ctx, cluster)
				return *sts.Spec.Template.Spec.SecurityContext
			}, 3).Should(MatchFields(IgnoreExtras, Fields{
				"RunAsUser": BeNil(),
				"FSGroup":   BeNil(),
			}))
			Expect(statefulSet(ctx, cluster).Spec.Template.Spec.InitContainers[0].SecurityContext).To(BeNil())
		})

		It("preserves independent probes when a sidecar precedes RabbitMQ in the override", func() {
			rabbitmqReadiness := corev1.ProbeHandler{
				HTTPGet: &corev1.HTTPGetAction{
					Path:   "/api/health/checks/ready-to-serve-clients",
					Port:   intstr.FromString("management"),
					Scheme: corev1.URISchemeHTTP,
				},
			}
			rabbitmqStartup := corev1.ProbeHandler{
				Exec: &corev1.ExecAction{Command: []string{"rabbitmq-diagnostics", "ping"}},
			}
			sidecarReadiness := corev1.ProbeHandler{
				Exec: &corev1.ExecAction{Command: []string{"sidecar-ready"}},
			}
			sidecarStartup := corev1.ProbeHandler{
				Exec: &corev1.ExecAction{Command: []string{"sidecar-started"}},
			}
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				r.Spec.Override.StatefulSet.Spec.Template.Spec.Containers = []corev1.Container{
					{
						Name:           "additional-container",
						Image:          "my-great-image",
						ReadinessProbe: &corev1.Probe{ProbeHandler: sidecarReadiness},
						StartupProbe:   &corev1.Probe{ProbeHandler: sidecarStartup},
					},
					{
						Name:           "rabbitmq",
						ReadinessProbe: &corev1.Probe{ProbeHandler: rabbitmqReadiness},
						StartupProbe:   &corev1.Probe{ProbeHandler: rabbitmqStartup},
					},
				}
			})).To(Succeed())

			Eventually(func(g Gomega) {
				sts, err := clientSet.AppsV1().StatefulSets(cluster.Namespace).Get(ctx, cluster.ChildResourceName("server"), metav1.GetOptions{})
				g.Expect(err).NotTo(HaveOccurred())
				rabbitmq := extractContainer(sts.Spec.Template.Spec.Containers, "rabbitmq")
				sidecar := extractContainer(sts.Spec.Template.Spec.Containers, "additional-container")
				g.Expect(rabbitmq.ReadinessProbe).NotTo(BeNil())
				g.Expect(rabbitmq.ReadinessProbe.ProbeHandler).To(Equal(rabbitmqReadiness))
				g.Expect(rabbitmq.StartupProbe).NotTo(BeNil())
				g.Expect(rabbitmq.StartupProbe.ProbeHandler).To(Equal(rabbitmqStartup))
				g.Expect(sidecar.ReadinessProbe).NotTo(BeNil())
				g.Expect(sidecar.ReadinessProbe.ProbeHandler).To(Equal(sidecarReadiness))
				g.Expect(sidecar.StartupProbe).NotTo(BeNil())
				g.Expect(sidecar.StartupProbe.ProbeHandler).To(Equal(sidecarStartup))
			}, 3*time.Second).Should(Succeed())
		})

		It("can override the StartupProbe", func() {
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				cluster.Spec.Override.StatefulSet.Spec.Template.Spec.Containers = []corev1.Container{
					{
						Name: "rabbitmq",
						StartupProbe: &corev1.Probe{
							Exec: &corev1.ExecAction{
								Command: []string{"custom-startup-check"},
							},
							InitialDelaySeconds: 5,
							TimeoutSeconds:      10,
							PeriodSeconds:       15,
							FailureThreshold:    20,
						},
					},
				}
			})).To(Succeed())

			Eventually(func() *corev1.Probe {
				sts := statefulSet(ctx, cluster)
				rabbitmqContainer := extractContainer(sts.Spec.Template.Spec.Containers, "rabbitmq")
				return rabbitmqContainer.StartupProbe
			}, 3).Should(PointTo(MatchFields(IgnoreExtras, Fields{
				"ProbeHandler": MatchFields(IgnoreExtras, Fields{
					"Exec": PointTo(MatchFields(IgnoreExtras, Fields{
						"Command": Equal([]string{"custom-startup-check"}),
					})),
				}),
				"InitialDelaySeconds": BeEquivalentTo(5),
				"TimeoutSeconds":      BeEquivalentTo(10),
				"PeriodSeconds":       BeEquivalentTo(15),
				"FailureThreshold":    BeEquivalentTo(20),
			})))
		})

	})

	Context("Service Override", func() {
		var clusterName string
		BeforeEach(func() {
			suffix = fmt.Sprintf("-%d", time.Now().UnixNano())
			clusterName = "svc-override" + suffix
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      clusterName,
				Namespace: defaultNamespace,
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Service: rabbitmqv1beta1.RabbitmqClusterServiceSpec{
						Type: "LoadBalancer",
					},
					Override: rabbitmqv1beta1.RabbitmqClusterOverrideSpec{
						Service: &rabbitmqv1beta1.Service{
							Spec: &corev1.ServiceSpec{
								Ports: []corev1.ServicePort{
									{
										Protocol: corev1.ProtocolTCP,
										Port:     15535,
										Name:     "additional-port",
									},
								},
								Selector: map[string]string{
									"a-selector": "a-label",
								},
								Type:                     "ClusterIP",
								SessionAffinity:          "ClientIP",
								PublishNotReadyAddresses: false,
							},
						},
					},
				},
			}

			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("creates a Service with the override applied", func() {
			amqpTargetPort := intstr.IntOrString{IntVal: int32(5672)}
			managementTargetPort := intstr.IntOrString{IntVal: int32(15672)}
			prometheusTargetPort := intstr.IntOrString{IntVal: int32(15692)}
			additionalTargetPort := intstr.IntOrString{IntVal: int32(15535)}
			svc := service(ctx, cluster, "")
			Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
			Expect(svc.Spec.Ports).To(ConsistOf(
				corev1.ServicePort{
					Name:        "amqp",
					Port:        5672,
					Protocol:    corev1.ProtocolTCP,
					TargetPort:  amqpTargetPort,
					AppProtocol: new("amqp"),
				},
				corev1.ServicePort{
					Name:        "management",
					Port:        15672,
					Protocol:    corev1.ProtocolTCP,
					TargetPort:  managementTargetPort,
					AppProtocol: new("http"),
				},
				corev1.ServicePort{
					Name:        "prometheus",
					Port:        15692,
					Protocol:    corev1.ProtocolTCP,
					TargetPort:  prometheusTargetPort,
					AppProtocol: new("prometheus.io/metrics"),
				},
				corev1.ServicePort{
					Protocol:   corev1.ProtocolTCP,
					Port:       15535,
					Name:       "additional-port",
					TargetPort: additionalTargetPort,
				},
			))
			Expect(svc.Spec.Selector).To(Equal(map[string]string{"a-selector": "a-label", "app.kubernetes.io/name": clusterName}))
			Expect(svc.Spec.SessionAffinity).To(Equal(corev1.ServiceAffinityClientIP))
			Expect(svc.Spec.PublishNotReadyAddresses).To(BeFalse())
		})

		It("updates", func() {
			Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
				cluster.Spec.Override.Service.Spec.Type = "LoadBalancer"
			})).To(Succeed())

			Eventually(func() corev1.ServiceType {
				svc := service(ctx, cluster, "")
				return svc.Spec.Type
			}, 5).Should(Equal(corev1.ServiceTypeLoadBalancer))
		})
	})

	Context("Pause reconciliation", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-pause-reconcile",
				Namespace: defaultNamespace,
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("works", func() {
			By("skipping reconciling if label is set to true", func() {
				Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
					r.Labels = map[string]string{"rabbitmq.com/pauseReconciliation": "true"}
					r.Spec.Service.Type = "LoadBalancer"
					r.Spec.Rabbitmq.AdditionalConfig = "test=test"
				})).To(Succeed())

				// service type is unchanged
				Consistently(func() corev1.ServiceType {
					return service(ctx, cluster, "").Spec.Type
				}, 10*time.Second).Should(Equal(corev1.ServiceTypeClusterIP))

				// configMap and statefulSet do not have their update and restart annotations set
				Expect(configMap(ctx, cluster, "server-conf").Annotations).ShouldNot(HaveKey("rabbitmq.com/serverConfUpdatedAt"))
				Expect(statefulSet(ctx, cluster).Annotations).ShouldNot(HaveKey("rabbitmq.com/lastRestartAt"))

				// PausedReconciliation event is published
				Expect(aggregateEventMsgs(ctx, cluster, "PausedReconciliation")).To(
					ContainSubstring("label 'rabbitmq.com/pauseReconciliation' is set to true"))

				// NoWarnings status.condition is set to false with reason 'reconciliation paused'
				Eventually(func() string {
					rmq := &rabbitmqv1beta1.RabbitmqCluster{}
					Expect(client.Get(ctx,
						types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)).To(Succeed())
					for i := range rmq.Status.Conditions {
						if rmq.Status.Conditions[i].Type == status.NoWarnings {
							return fmt.Sprintf("NoWarnings status: %s with reason: %s",
								rmq.Status.Conditions[i].Status,
								rmq.Status.Conditions[i].Reason)
						}
					}
					return "NoWarnings status: condition not present"
				}, 5).Should(Equal("NoWarnings status: False with reason: reconciliation paused"))
			})

			By("resuming reconciliation when label is removed", func() {
				Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
					r.Labels = map[string]string{}
				})).To(Succeed())

				// service type is updated
				Eventually(func() corev1.ServiceType {
					svc := service(ctx, cluster, "")
					return svc.Spec.Type
				}, 10*time.Second).Should(Equal(corev1.ServiceTypeLoadBalancer))

				// configMap and statefulSet now have their update and restart annotations set
				Eventually(func() map[string]string {
					return configMap(ctx, cluster, "server-conf").Annotations
				}, 10*time.Second).Should(HaveKey("rabbitmq.com/serverConfUpdatedAt"))
				Eventually(func() map[string]string {
					return statefulSet(ctx, cluster).Spec.Template.Annotations
				}, 10*time.Second).Should(HaveKey("rabbitmq.com/lastRestartAt"))

				// NoWarnings status.condition is set to true
				Eventually(func() string {
					rmq := &rabbitmqv1beta1.RabbitmqCluster{}
					Expect(client.Get(ctx,
						types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)).To(Succeed())
					for i := range rmq.Status.Conditions {
						if rmq.Status.Conditions[i].Type == status.NoWarnings {
							return fmt.Sprintf("NoWarnings status: %s", rmq.Status.Conditions[i].Status)
						}
					}
					return "NoWarnings status: condition not present"
				}, 5).Should(Equal("NoWarnings status: True"))
			})
		})
	})

	Context("Trigger reconciliation", func() {
		BeforeEach(func() {
			cluster = &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq-trigger-reconcile",
				Namespace: defaultNamespace,
			}
			Expect(client.Create(ctx, cluster)).To(Succeed())
			waitForClusterCreation(ctx, cluster, client)
		})

		It("works", func() {
			By("consuming the annotation and emitting an event when not paused", func() {
				timestamp := time.Now().UTC().Format(time.RFC3339)
				Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
					r.Annotations = map[string]string{"rabbitmq.com/triggerReconciliation": timestamp}
				})).To(Succeed())

				// the annotation is removed once consumed
				Eventually(func() map[string]string {
					rmq := &rabbitmqv1beta1.RabbitmqCluster{}
					Expect(client.Get(ctx,
						types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)).To(Succeed())
					return rmq.Annotations
				}, 10*time.Second).ShouldNot(HaveKey("rabbitmq.com/triggerReconciliation"))

				// ReconciliationTriggered event is published
				Eventually(func() string {
					return aggregateEventMsgs(ctx, cluster, "ReconciliationTriggered")
				}, 10*time.Second).Should(
					ContainSubstring(fmt.Sprintf("manual reconciliation requested at %s", timestamp)))
			})

			By("not consuming the annotation while reconciliation is paused", func() {
				timestamp := time.Now().UTC().Format(time.RFC3339)
				Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
					r.Labels = map[string]string{"rabbitmq.com/pauseReconciliation": "true"}
					r.Annotations = map[string]string{"rabbitmq.com/triggerReconciliation": timestamp}
				})).To(Succeed())

				getAnnotations := func() map[string]string {
					rmq := &rabbitmqv1beta1.RabbitmqCluster{}
					Expect(client.Get(ctx,
						types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)).To(Succeed())
					return rmq.Annotations
				}

				// wait for the write to be observable, then confirm it is left untouched while paused
				Eventually(getAnnotations, 10*time.Second).Should(HaveKeyWithValue("rabbitmq.com/triggerReconciliation", timestamp))
				Consistently(getAnnotations, 5*time.Second).Should(HaveKeyWithValue("rabbitmq.com/triggerReconciliation", timestamp))

				Expect(updateWithRetry(cluster, func(r *rabbitmqv1beta1.RabbitmqCluster) {
					r.Labels = map[string]string{}
				})).To(Succeed())

				// annotation is consumed once resumed
				Eventually(func() map[string]string {
					rmq := &rabbitmqv1beta1.RabbitmqCluster{}
					Expect(client.Get(ctx,
						types.NamespacedName{Name: cluster.Name, Namespace: cluster.Namespace}, rmq)).To(Succeed())
					return rmq.Annotations
				}, 10*time.Second).ShouldNot(HaveKey("rabbitmq.com/triggerReconciliation"))
			})
		})
	})

})

func extractContainer(containers []corev1.Container, containerName string) corev1.Container {
	for _, container := range containers {
		if container.Name == containerName {
			return container
		}
	}

	return corev1.Container{}
}

// aggregateEventMsgs - helper function to aggregate all event messages for a given rabbitmqcluster
// and filters on a specific event reason string
func aggregateEventMsgs(ctx context.Context, rabbit *rabbitmqv1beta1.RabbitmqCluster, reason string) string {
	events, err := clientSet.CoreV1().Events(rabbit.Namespace).List(ctx, metav1.ListOptions{
		FieldSelector: fmt.Sprintf("involvedObject.name=%s,involvedObject.namespace=%s,reason=%s", rabbit.Name, rabbit.Namespace, reason),
	})
	ExpectWithOffset(1, err).To(Succeed())
	var msgs string
	for _, e := range events.Items {
		msgs = msgs + e.Message + " "
	}
	return msgs
}

func statefulSet(ctx context.Context, rabbitmqCluster *rabbitmqv1beta1.RabbitmqCluster) *appsv1.StatefulSet {
	stsName := rabbitmqCluster.ChildResourceName("server")
	var sts *appsv1.StatefulSet
	EventuallyWithOffset(1, func() error {
		var err error
		sts, err = clientSet.AppsV1().StatefulSets(rabbitmqCluster.Namespace).Get(ctx, stsName, metav1.GetOptions{})
		return err
	}, 10).Should(Succeed())
	return sts
}

func service(ctx context.Context, rabbitmqCluster *rabbitmqv1beta1.RabbitmqCluster, svcName string) *corev1.Service {
	serviceName := rabbitmqCluster.ChildResourceName(svcName)
	var svc *corev1.Service
	EventuallyWithOffset(1, func() error {
		var err error
		svc, err = clientSet.CoreV1().Services(rabbitmqCluster.Namespace).Get(ctx, serviceName, metav1.GetOptions{})
		return err
	}, 10).Should(Succeed())
	return svc
}

func configMap(ctx context.Context, rabbitmqCluster *rabbitmqv1beta1.RabbitmqCluster, configMapName string) *corev1.ConfigMap {
	cfmName := rabbitmqCluster.ChildResourceName(configMapName)
	var cfm *corev1.ConfigMap
	EventuallyWithOffset(1, func() error {
		var err error
		cfm, err = clientSet.CoreV1().ConfigMaps(rabbitmqCluster.Namespace).Get(ctx, cfmName, metav1.GetOptions{})
		return err
	}, 10).Should(Succeed())
	return cfm
}

func createSecret(ctx context.Context, secretName string, namespace string, data map[string]string) (corev1.Secret, error) {
	secret := corev1.Secret{
		Name:       secretName,
		Namespace:  namespace,
		StringData: data,
	}

	_, err := clientSet.CoreV1().Secrets(namespace).Create(ctx, &secret, metav1.CreateOptions{})
	return secret, err
}

func waitForClusterCreation(ctx context.Context, rabbitmqCluster *rabbitmqv1beta1.RabbitmqCluster, client runtimeClient.Client) {
	EventuallyWithOffset(1, func() string {
		rabbitmqClusterCreated := rabbitmqv1beta1.RabbitmqCluster{}
		if err := client.Get(
			ctx,
			types.NamespacedName{Name: rabbitmqCluster.Name, Namespace: rabbitmqCluster.Namespace},
			&rabbitmqClusterCreated,
		); err != nil {
			return fmt.Sprintf("%v+", err)
		}

		if len(rabbitmqClusterCreated.Status.Conditions) == 0 {
			return "not ready"
		}

		return "ready"

	}, ClusterCreationTimeout, 1*time.Second).Should(Equal("ready"))

}

func waitForClusterDeletion(ctx context.Context, rabbitmqCluster *rabbitmqv1beta1.RabbitmqCluster, client runtimeClient.Client) {
	EventuallyWithOffset(1, func() bool {
		rabbitmqClusterCreated := rabbitmqv1beta1.RabbitmqCluster{}
		err := client.Get(
			ctx,
			types.NamespacedName{Name: rabbitmqCluster.Name, Namespace: rabbitmqCluster.Namespace},
			&rabbitmqClusterCreated,
		)
		return apierrors.IsNotFound(err)
	}, ClusterDeletionTimeout, 1*time.Second).Should(BeTrue(), "expected to delete cluster '%s' but it still exists", rabbitmqCluster.Name)

}

func verifyTLSErrorEvents(ctx context.Context, rabbitmqCluster *rabbitmqv1beta1.RabbitmqCluster, expectedError string) {
	tlsEventTimeout := 5 * time.Second
	tlsRetry := 1 * time.Second
	Eventually(func() string { return aggregateEventMsgs(ctx, rabbitmqCluster, "TLSError") }, tlsEventTimeout, tlsRetry).Should(ContainSubstring(expectedError))
}

func TestReconcilePluginsConfigMap(t *testing.T) {
	ctx := t.Context()
	g := NewWithT(t)
	scheme := runtime.NewScheme()
	g.Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
	g.Expect(rabbitmqv1beta1.AddToScheme(scheme)).To(Succeed())

	cluster := &rabbitmqv1beta1.RabbitmqCluster{
		Name:      "rabbitmq",
		Namespace: "default",
		Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
			Image:    "rabbitmq:4.3.4-management",
			Replicas: new(int32(1)),
			Rabbitmq: rabbitmqv1beta1.RabbitmqClusterConfigurationSpec{
				AdditionalPlugins: []rabbitmqv1beta1.Plugin{"rabbitmq_federation"},
			},
			Persistence: rabbitmqv1beta1.RabbitmqClusterPersistenceSpec{
				Storage: new(k8sresource.MustParse("10Gi")),
			},
		},
	}
	configKey := types.NamespacedName{Namespace: cluster.Namespace, Name: cluster.ChildResourceName(resource.PluginsConfigName)}
	serverConfigKey := types.NamespacedName{Namespace: cluster.Namespace, Name: cluster.ChildResourceName(resource.ServerConfigMapName)}
	stopAfterPlugins := errors.New("stop reconciliation after the plugin ConfigMap")
	const marker = "rabbitmq.com/pluginsUpdatedAt"
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).
		WithStatusSubresource(cluster).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c runtimeClient.WithWatch, obj runtimeClient.Object, opts ...runtimeClient.CreateOption) error {
				if _, ok := obj.(*corev1.ConfigMap); ok && runtimeClient.ObjectKeyFromObject(obj) == serverConfigKey {
					return stopAfterPlugins
				}
				return c.Create(ctx, obj, opts...)
			},
			Patch: func(ctx context.Context, c runtimeClient.WithWatch, obj runtimeClient.Object, patch runtimeClient.Patch, opts ...runtimeClient.PatchOption) error {
				if _, ok := obj.(*corev1.ConfigMap); ok && runtimeClient.ObjectKeyFromObject(obj) == configKey {
					return errors.New("plugin ConfigMap patch failed")
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
		}).Build()
	reconciler := &controllers.RabbitmqClusterReconciler{
		Client: c, APIReader: c, Scheme: scheme, Recorder: record.NewFakeRecorder(100),
	}
	request := ctrl.Request{NamespacedName: runtimeClient.ObjectKeyFromObject(cluster)}

	_, err := reconciler.Reconcile(ctx, request)
	g.Expect(err).To(MatchError(stopAfterPlugins))
	config := &corev1.ConfigMap{}
	g.Expect(c.Get(ctx, configKey, config)).To(Succeed())
	g.Expect(config.Annotations).NotTo(HaveKey(marker))
	g.Expect(config.Data["enabled_plugins"]).To(ContainSubstring("rabbitmq_federation"))

	g.Expect(c.Get(ctx, request.NamespacedName, cluster)).To(Succeed())
	cluster.Spec.Rabbitmq.AdditionalPlugins = []rabbitmqv1beta1.Plugin{"rabbitmq_shovel"}
	g.Expect(c.Update(ctx, cluster)).To(Succeed())

	_, err = reconciler.Reconcile(ctx, request)
	g.Expect(c.Get(ctx, configKey, config)).To(Succeed())
	g.Expect(config.Data["enabled_plugins"]).To(ContainSubstring("rabbitmq_shovel"))
	g.Expect(config.Annotations).To(HaveKey(marker), "the plugin list and its marker must be persisted together")
	g.Expect(err).To(MatchError(stopAfterPlugins))

	// Give the pending marker a distinguishable timestamp so an unintended rewrite is visible.
	const pendingAt = "2026-01-01T00:00:00Z"
	config.Annotations[marker] = pendingAt
	g.Expect(c.Update(ctx, config)).To(Succeed())
	_, err = reconciler.Reconcile(ctx, request)
	g.Expect(err).To(MatchError(stopAfterPlugins))
	config = &corev1.ConfigMap{}
	g.Expect(c.Get(ctx, configKey, config)).To(Succeed())
	g.Expect(config.Annotations).To(HaveKeyWithValue(marker, pendingAt))
}
