// RabbitMQ Cluster Operator
//
// Copyright 2020 VMware, Inc. All Rights Reserved.
//
// This product is licensed to you under the Mozilla Public license, Version 2.0 (the "License").  You may not use this product except in compliance with the Mozilla Public License.
//
// This product may include a number of subcomponents with separate copyright notices and license terms. Your use of these subcomponents is subject to the terms and conditions of the subcomponent's license, as noted in the LICENSE file.
//

package resource_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"github.com/rabbitmq/cluster-operator/v2/internal/resource"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8sresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	defaultscheme "k8s.io/client-go/kubernetes/scheme"
)

var _ = Describe("StatefulSet", func() {
	var (
		instance   rabbitmqv1beta1.RabbitmqCluster
		scheme     *runtime.Scheme
		builder    *resource.RabbitmqResourceBuilder
		stsBuilder *resource.StatefulSetBuilder
	)

	Describe("Build", func() {
		BeforeEach(func() {
			instance = generateRabbitmqCluster()

			scheme = runtime.NewScheme()
			Expect(rabbitmqv1beta1.AddToScheme(scheme)).To(Succeed())
			Expect(defaultscheme.AddToScheme(scheme)).To(Succeed())
			builder = &resource.RabbitmqResourceBuilder{
				Instance: &instance,
				Scheme:   scheme,
			}
			stsBuilder = builder.StatefulSet()
		})

		It("sets the name and namespace", func() {
			obj, err := stsBuilder.Build()
			Expect(err).NotTo(HaveOccurred())
			sts := obj.(*appsv1.StatefulSet)

			Expect(sts.Name).To(Equal("foo-server"))
			Expect(sts.Namespace).To(Equal("foo-namespace"))
		})

		It("sets the right service name", func() {
			obj, err := stsBuilder.Build()
			Expect(err).NotTo(HaveOccurred())
			statefulSet := obj.(*appsv1.StatefulSet)

			Expect(statefulSet.Spec.ServiceName).To(Equal(instance.ChildResourceName("nodes")))
		})

		It("adds the correct label selector", func() {
			obj, err := stsBuilder.Build()
			Expect(err).NotTo(HaveOccurred())
			statefulSet := obj.(*appsv1.StatefulSet)

			labels := statefulSet.Spec.Selector.MatchLabels
			Expect(labels["app.kubernetes.io/name"]).To(Equal(instance.Name))
		})

		It("sets pod management policy to 'Parallel' ", func() {
			obj, err := stsBuilder.Build()
			Expect(err).NotTo(HaveOccurred())
			statefulSet := obj.(*appsv1.StatefulSet)

			Expect(statefulSet.Spec.PodManagementPolicy).To(Equal(appsv1.ParallelPodManagement))
		})

		It("references the storage class name when specified", func() {
			storageClassName := "my-storage-class"
			builder.Instance.Spec.Persistence.StorageClassName = &storageClassName

			obj, err := stsBuilder.Build()
			Expect(err).NotTo(HaveOccurred())
			statefulSet := obj.(*appsv1.StatefulSet)

			Expect(*statefulSet.Spec.VolumeClaimTemplates[0].Spec.StorageClassName).To(Equal("my-storage-class"))
		})

		It("creates the PersistentVolume template according to configurations in the instance", func() {
			storage := k8sresource.MustParse("21Gi")
			builder.Instance.Spec.Persistence.Storage = &storage

			obj, err := stsBuilder.Build()
			Expect(err).NotTo(HaveOccurred())
			statefulSet := obj.(*appsv1.StatefulSet)

			q, _ := k8sresource.ParseQuantity("21Gi")
			Expect(statefulSet.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests["storage"]).To(Equal(q))
		})

		It("sets the persistent volume claim retention policy", func() {
			obj, err := stsBuilder.Build()
			Expect(err).ToNot(HaveOccurred())

			statefulSet := obj.(*appsv1.StatefulSet)
			Expect(statefulSet.Spec.PersistentVolumeClaimRetentionPolicy).ToNot(BeNil())
			Expect(statefulSet.Spec.PersistentVolumeClaimRetentionPolicy).
				To(HaveField("WhenDeleted", BeEquivalentTo("Delete")))
			Expect(statefulSet.Spec.PersistentVolumeClaimRetentionPolicy).
				To(HaveField("WhenScaled", BeEquivalentTo("Retain")))
		})

		Context("PVC template", func() {
			It("creates the required PersistentVolumeClaim", func() {
				q, _ := k8sresource.ParseQuantity("10Gi")

				obj, err := stsBuilder.Build()
				Expect(err).NotTo(HaveOccurred())
				statefulSet := obj.(*appsv1.StatefulSet)

				expectedPersistentVolumeClaim := corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "persistence",
						Namespace: instance.Namespace,
						Labels: map[string]string{
							"app.kubernetes.io/name":      instance.Name,
							"app.kubernetes.io/component": "rabbitmq",
							"app.kubernetes.io/part-of":   "rabbitmq",
						},
						Annotations:     map[string]string{},
						OwnerReferences: nil, // expecting nil explicitly, to check that it is not set
					},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						Resources: corev1.VolumeResourceRequirements{
							Requests: map[corev1.ResourceName]k8sresource.Quantity{
								corev1.ResourceStorage: q,
							},
						},
					},
				}

				actualPersistentVolumeClaim := statefulSet.Spec.VolumeClaimTemplates[0]
				Expect(actualPersistentVolumeClaim).To(Equal(expectedPersistentVolumeClaim))
			})

			It("doesn't create the default PersistentVolumeClaim when storage == 0", func() {
				zero := k8sresource.MustParse("0Gi")

				builder.Instance.Spec.Persistence.Storage = &zero
				// we shouldn't create the `persistence` PVC if storage==0, even if overrides are used
				builder.Instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						VolumeClaimTemplates: []rabbitmqv1beta1.PersistentVolumeClaim{
							{
								Name:      "persistence",
								Namespace: instance.Namespace,
								Spec: corev1.PersistentVolumeClaimSpec{
									Resources: corev1.VolumeResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceStorage: k8sresource.MustParse("10Gi"),
										},
									},
								},
							},
						},
					},
				}

				obj, err := stsBuilder.Build()
				Expect(err).NotTo(HaveOccurred())
				statefulSet := obj.(*appsv1.StatefulSet)

				Expect(statefulSet.Spec.VolumeClaimTemplates).To(BeEmpty())
			})
		})

		Context("Override", func() {
			It("overrides statefulSet.spec.selector", func() {
				builder.Instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						Selector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								"my-label": "my-label",
							},
						},
						Template: &rabbitmqv1beta1.PodTemplateSpec{
							EmbeddedObjectMeta: &rabbitmqv1beta1.EmbeddedObjectMeta{
								Labels: map[string]string{
									"my-label": "my-label",
								},
							},
						},
					},
				}

				obj, err := stsBuilder.Build()
				Expect(err).NotTo(HaveOccurred())
				statefulSet := obj.(*appsv1.StatefulSet)
				Expect(statefulSet.Spec.Selector.MatchLabels).To(Equal(map[string]string{"my-label": "my-label"}))
			})

			It("rejects a selector override that doesn't match the pod template labels", func() {
				builder.Instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						Selector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								"my-label": "my-label",
							},
						},
					},
				}

				_, err := stsBuilder.Build()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("selector does not match"))
				Expect(err).To(MatchError(resource.ErrInvalidStatefulSetSelectorOverride))
			})

			It("rejects a pod template label override that breaks the default selector match, even with no explicit selector override", func() {
				builder.Instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						Template: &rabbitmqv1beta1.PodTemplateSpec{
							EmbeddedObjectMeta: &rabbitmqv1beta1.EmbeddedObjectMeta{
								Labels: map[string]string{
									"app.kubernetes.io/name": "renamed",
								},
							},
						},
					},
				}

				_, err := stsBuilder.Build()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("selector does not match"))
			})

			It("rejects an explicit empty selector override, since it would match every pod in the namespace", func() {
				builder.Instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						Selector: &metav1.LabelSelector{},
					},
				}

				_, err := stsBuilder.Build()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("must not be empty"))
			})

			It("overrides statefulSet.spec.serviceName", func() {
				builder.Instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						ServiceName: "mysevice",
					},
				}

				obj, err := stsBuilder.Build()
				Expect(err).NotTo(HaveOccurred())
				statefulSet := obj.(*appsv1.StatefulSet)
				Expect(statefulSet.Spec.ServiceName).To(Equal("mysevice"))
			})
		})
	})

	Describe("Update", func() {
		var (
			statefulSet *appsv1.StatefulSet
			stsBuilder  *resource.StatefulSetBuilder
		)

		BeforeEach(func() {
			instance = generateRabbitmqCluster()
			scheme = runtime.NewScheme()
			Expect(rabbitmqv1beta1.AddToScheme(scheme)).To(Succeed())
			Expect(defaultscheme.AddToScheme(scheme)).To(Succeed())

			builder = &resource.RabbitmqResourceBuilder{
				Instance: &instance,
				Scheme:   scheme,
			}

			stsBuilder = builder.StatefulSet()

			statefulSet = &appsv1.StatefulSet{
				Name:      instance.Name,
				Namespace: instance.Namespace,
			}
		})

		It("creates the affinity rule as provided in the instance", func() {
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
			stsBuilder.Instance.Spec.Affinity = affinity

			Expect(stsBuilder.Update(statefulSet)).To(Succeed())
			Expect(statefulSet.Spec.Template.Spec.Affinity).To(Equal(affinity))
		})

		It("sets the owner reference", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			Expect(statefulSet.OwnerReferences).To(HaveLen(1))
			Expect(statefulSet.OwnerReferences[0].Name).To(Equal(builder.Instance.Name))
		})

		It("specifies the upgrade policy", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())
			updateStrategy := appsv1.StatefulSetUpdateStrategy{
				RollingUpdate: &appsv1.RollingUpdateStatefulSetStrategy{
					Partition: new(int32(0)),
				},
				Type: appsv1.RollingUpdateStatefulSetStrategyType,
			}

			Expect(statefulSet.Spec.UpdateStrategy).To(Equal(updateStrategy))
		})

		It("updates toleration", func() {
			newToleration := corev1.Toleration{
				Key:      "update",
				Operator: "equals",
				Value:    "works",
				Effect:   "NoSchedule",
			}
			stsBuilder.Instance.Spec.Tolerations = []corev1.Toleration{newToleration}
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			Expect(statefulSet.Spec.Template.Spec.Tolerations).
				To(ConsistOf(newToleration))
		})

		Context("label inheritance", func() {
			BeforeEach(func() {
				instance = generateRabbitmqCluster()
				instance.Namespace = "foo-namespace"
				instance.Name = "foo"
				instance.Labels = map[string]string{
					"app.kubernetes.io/foo": "bar",
					"foo":                   "bar",
					"rabbitmq":              "is-great",
					"foo/app.kubernetes.io": "edgecase",
				}

				scheme = runtime.NewScheme()
				Expect(rabbitmqv1beta1.AddToScheme(scheme)).To(Succeed())
				Expect(defaultscheme.AddToScheme(scheme)).To(Succeed())

				builder = &resource.RabbitmqResourceBuilder{
					Instance: &instance,
					Scheme:   scheme,
				}
			})

			It("restores the default labels", func() {
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				labels := statefulSet.Spec.Template.Labels
				Expect(labels["app.kubernetes.io/name"]).To(Equal(instance.Name))
				Expect(labels["app.kubernetes.io/component"]).To(Equal("rabbitmq"))
				Expect(labels["app.kubernetes.io/part-of"]).To(Equal("rabbitmq"))
			})

			It("deletes the labels that are removed from the CR", func() {
				existingLabels := map[string]string{
					"app.kubernetes.io/name":      instance.Name,
					"app.kubernetes.io/part-of":   "rabbitmq",
					"this-was-the-previous-label": "should-be-deleted",
				}

				statefulSet.Labels = existingLabels
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				Expect(statefulSet.Spec.Template.Labels).NotTo(HaveKey("this-was-the-previous-label"))
			})

			It("has the labels from the instance on the statefulset", func() {
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				testLabels(statefulSet.Labels)
			})

			It("adds default labels to pods but does not populate labels from the instance onto pods", func() {
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				Expect(statefulSet.Spec.Template.ObjectMeta.Labels).To(SatisfyAll(
					HaveLen(3),
					HaveKeyWithValue("app.kubernetes.io/name", instance.Name),
					HaveKeyWithValue("app.kubernetes.io/component", "rabbitmq"),
					HaveKeyWithValue("app.kubernetes.io/part-of", "rabbitmq"),
					Not(HaveKey("foo")),
					Not(HaveKey("rabbitmq")),
					Not(HaveKey("foo/app.kubernetes.io")),
					Not(HaveKey("app.kubernetes.io/foo")),
				))
			})

			It("adds the correct labels on the statefulset", func() {
				stsBuilder.Instance.Labels = map[string]string{
					"app.kubernetes.io/foo": "bar",
					"foo":                   "bar",
					"rabbitmq":              "is-great",
					"foo/app.kubernetes.io": "edgecase",
				}

				existingLabels := map[string]string{
					"app.kubernetes.io/name":      instance.Name,
					"app.kubernetes.io/part-of":   "rabbitmq",
					"this-was-the-previous-label": "should-be-deleted",
				}
				statefulSet.Labels = existingLabels

				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				By("updating labels from the CR to the statefulset")
				testLabels(statefulSet.Labels)

				By("restoring the default labels")
				labels := statefulSet.Labels
				Expect(labels["app.kubernetes.io/name"]).To(Equal("foo"))
				Expect(labels["app.kubernetes.io/component"]).To(Equal("rabbitmq"))
				Expect(labels["app.kubernetes.io/part-of"]).To(Equal("rabbitmq"))

				By("deleting the labels that are removed from the CR")
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				Expect(statefulSet.Labels).NotTo(HaveKey("this-was-the-previous-label"))
			})
		})

		Context("annotations", func() {
			Context("default annotations", func() {

				BeforeEach(func() {
					statefulSet.Spec.Template.Annotations = nil
				})

				It("Adds the default annotations to the pod template", func() {
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				})
			})

			When("TLS is enabled", func() {
				It("updates Prometheus port", func() {
					stsBuilder.Instance.Spec.TLS.SecretName = "tls-secret"
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					expectedPodAnnotations := make(map[string]string)
					Expect(statefulSet.Spec.Template.Annotations).To(Equal(expectedPodAnnotations))
				})
			})

			Context("annotation inheritance", func() {
				var (
					existingAnnotations            map[string]string
					existingPodTemplateAnnotations map[string]string
					existingPvcTemplateAnnotations map[string]string
				)

				BeforeEach(func() {
					existingAnnotations = map[string]string{
						"this-was-the-previous-annotation": "should-be-preserved",
						"app.kubernetes.io/part-of":        "rabbitmq",
						"app.k8s.io/something":             "something-amazing",
					}

					existingPodTemplateAnnotations = map[string]string{
						"prometheus.io/scrape":           "true",
						"prometheus.io/port":             "15692",
						"this-was-the-previous-pod-anno": "should-be-preserved",
					}

					existingPvcTemplateAnnotations = map[string]string{
						"this-was-the-previous-pod-anno": "should-be-preserved-here",
						"app.kubernetes.io/part-of":      "rabbitmq-pvc",
						"app.k8s.io/something":           "something-amazing-on-pvc",
					}

					statefulSet.Annotations = existingAnnotations
					statefulSet.Spec.Template.Annotations = existingPodTemplateAnnotations
					statefulSet.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{
						{},
					}
					statefulSet.Spec.VolumeClaimTemplates[0].Annotations = existingPvcTemplateAnnotations
				})

				It("updates sts annotations", func() {
					stsBuilder.Instance.Annotations = map[string]string{
						"kubernetes.io/name":          "i-do-not-like-this",
						"kubectl.kubernetes.io/name":  "i-do-not-like-this",
						"k8s.io/name":                 "i-do-not-like-this",
						"kubernetes.io/other":         "i-do-not-like-this",
						"kubectl.kubernetes.io/other": "i-do-not-like-this",
						"k8s.io/other":                "i-do-not-like-this",
						"my-annotation":               "i-like-this",
					}
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					expectedAnnotations := map[string]string{
						"my-annotation":                    "i-like-this",
						"this-was-the-previous-annotation": "should-be-preserved",
						"app.kubernetes.io/part-of":        "rabbitmq",
						"app.k8s.io/something":             "something-amazing",
					}

					Expect(statefulSet.Annotations).To(Equal(expectedAnnotations))
				})

				It("adds default annotations but does not populate annotations from the instance to the pod", func() {
					stsBuilder.Instance.Annotations = map[string]string{
						"my-annotation": "my-annotation",
						"k8s.io/other":  "i-do-not-like-this",
					}

					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					Expect(statefulSet.Spec.Template.Annotations).To(SatisfyAll(
						HaveLen(3),
						HaveKeyWithValue("prometheus.io/scrape", "true"),
						HaveKeyWithValue("prometheus.io/port", "15692"),
						HaveKeyWithValue("this-was-the-previous-pod-anno", "should-be-preserved"),
						Not(HaveKey("app.kubernetes.io/part-of")),
						Not(HaveKey("app.k8s.io/something")),
						Not(HaveKey("my-annotation")),
						Not(HaveKey("k8s.io/other")),
					))
				})

				It("does not update annotations from the instance to the pvc template", func() {
					stsBuilder.Instance.Annotations = map[string]string{
						"kubernetes.io/name":          "i-do-not-like-this",
						"kubectl.kubernetes.io/name":  "i-do-not-like-this",
						"k8s.io/name":                 "i-do-not-like-this",
						"kubernetes.io/other":         "i-do-not-like-this",
						"kubectl.kubernetes.io/other": "i-do-not-like-this",
						"k8s.io/other":                "i-do-not-like-this",
						"my-annotation":               "i-do-not-like-this",
					}

					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					expectedAnnotations := map[string]string{
						"app.kubernetes.io/part-of":      "rabbitmq-pvc",
						"this-was-the-previous-pod-anno": "should-be-preserved-here",
						"app.k8s.io/something":           "something-amazing-on-pvc",
					}

					Expect(statefulSet.Spec.VolumeClaimTemplates[0].Annotations).To(Equal(expectedAnnotations))
				})
			})
		})

		Context("TLS", func() {
			It("adds a TLS projected volume to the pod template spec", func() {
				instance.Spec.TLS.SecretName = "tls-secret"
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				Expect(statefulSet.Spec.Template.Spec.Volumes).To(ContainElement(corev1.Volume{
					Name: "rabbitmq-tls",
					Projected: &corev1.ProjectedVolumeSource{
						Sources: []corev1.VolumeProjection{
							{
								Secret: &corev1.SecretProjection{
									Name:     "tls-secret",
									Optional: new(true),
									Items: []corev1.KeyToPath{
										{Key: "tls.crt", Path: "tls.crt"},
										{Key: "tls.key", Path: "tls.key"},
									},
								},
							},
						},
						DefaultMode: new(int32(400)),
					},
				}))
			})

			It("adds a TLS volume mount to the rabbitmq container", func() {
				instance.Spec.TLS.SecretName = "tls-secret"
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				rabbitmqContainerSpec := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(rabbitmqContainerSpec.VolumeMounts).To(ContainElement(corev1.VolumeMount{
					Name:      "rabbitmq-tls",
					MountPath: "/etc/rabbitmq-tls/",
					ReadOnly:  true,
				}))
			})

			It("opens tls ports for amqps and management-tls on the rabbitmq container", func() {
				instance.Spec.TLS.SecretName = "tls-secret"
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				rabbitmqContainerSpec := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(rabbitmqContainerSpec.Ports).To(ContainElements([]corev1.ContainerPort{
					{
						Name:          "amqps",
						ContainerPort: 5671,
					},
					{
						Name:          "management-tls",
						ContainerPort: 15671,
					},
				}))
			})

			It("opens tls ports when mqtt, stomp and stream are configured", func() {
				instance.Spec.TLS.SecretName = "tls-secret"
				instance.Spec.Rabbitmq.AdditionalPlugins = []rabbitmqv1beta1.Plugin{"rabbitmq_mqtt", "rabbitmq_stomp", "rabbitmq_stream"}
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				rabbitmqContainerSpec := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")

				Expect(rabbitmqContainerSpec.Ports).To(ContainElements([]corev1.ContainerPort{
					{
						Name:          "mqtts",
						ContainerPort: 8883,
					},
					{
						Name:          "stomps",
						ContainerPort: 61614,
					},
					{
						Name:          "streams",
						ContainerPort: 5551,
					},
				}))
			})

			It("opens tls ports when web-mqtt, web-stomp and web-amqp are configured", func() {
				instance.Spec.TLS.SecretName = "tls-secret"
				instance.Spec.Rabbitmq.AdditionalPlugins = []rabbitmqv1beta1.Plugin{"rabbitmq_web_mqtt", "rabbitmq_web_stomp", "rabbitmq_web_amqp"}
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				rabbitmqContainerSpec := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")

				Expect(rabbitmqContainerSpec.Ports).To(ContainElements([]corev1.ContainerPort{
					{
						Name:          "web-mqtt-tls",
						ContainerPort: 15676,
					},
					{
						Name:          "web-stomp-tls",
						ContainerPort: 15673,
					},
					{
						Name:          "web-amqp-tls",
						ContainerPort: 15677,
					},
				}))
			})

			It("opens tls port for stream when rabbitmq_multi_dc_replication is enabled", func() {
				instance.Spec.TLS.SecretName = "tls-secret"
				instance.Spec.Rabbitmq.AdditionalPlugins = []rabbitmqv1beta1.Plugin{"rabbitmq_multi_dc_replication"}
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				rabbitmqContainerSpec := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")

				Expect(rabbitmqContainerSpec.Ports).To(ContainElements([]corev1.ContainerPort{
					{
						Name:          "streams",
						ContainerPort: 5551,
					},
				}))
			})

			It("opens tls port for stream when rabbitmq_stream_management is enabled", func() {
				instance.Spec.TLS.SecretName = "tls-secret"
				instance.Spec.Rabbitmq.AdditionalPlugins = []rabbitmqv1beta1.Plugin{"rabbitmq_stream_management"}
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				rabbitmqContainerSpec := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")

				Expect(rabbitmqContainerSpec.Ports).To(ContainElements([]corev1.ContainerPort{
					{
						Name:          "streams",
						ContainerPort: 5551,
					},
				}))
			})

			When("Mutual TLS (different secret) is enabled", func() {
				It("adds the CA cert secret to tls project volume", func() {
					instance.Spec.TLS.SecretName = "tls-secret"
					instance.Spec.TLS.CaSecretName = "mutual-tls-secret"
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					Expect(statefulSet.Spec.Template.Spec.Volumes).To(ContainElement(corev1.Volume{
						Name: "rabbitmq-tls",
						Projected: &corev1.ProjectedVolumeSource{
							Sources: []corev1.VolumeProjection{
								{
									Secret: &corev1.SecretProjection{
										Name:     "tls-secret",
										Optional: new(true),
										Items: []corev1.KeyToPath{
											{Key: "tls.crt", Path: "tls.crt"},
											{Key: "tls.key", Path: "tls.key"},
										},
									},
								},
								{
									Secret: &corev1.SecretProjection{
										Name:     "mutual-tls-secret",
										Optional: new(true),
										Items: []corev1.KeyToPath{
											{Key: "ca.crt", Path: "ca.crt"},
										},
									},
								},
							},
							DefaultMode: new(int32(400)),
						},
					}))
				})
			})

			When("DisableNonTLSListeners is set to true", func() {
				BeforeEach(func() {
					instance.Spec.TLS.SecretName = "tls-secret"
					instance.Spec.TLS.DisableNonTLSListeners = true
				})
				It("disables non tls ports for amqp and management in statefulSet", func() {
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					rabbitmqContainerSpec := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(rabbitmqContainerSpec.Ports).To(ConsistOf([]corev1.ContainerPort{
						{
							Name:          "epmd",
							ContainerPort: 4369,
						},
						{
							Name:          "prometheus-tls",
							ContainerPort: 15691,
						},
						{
							Name:          "amqps",
							ContainerPort: 5671,
						},
						{
							Name:          "management-tls",
							ContainerPort: 15671,
						},
					}))
				})

				It("disables non tls ports for mqtt, stomp and stream if enabled", func() {
					instance.Spec.Rabbitmq.AdditionalPlugins = []rabbitmqv1beta1.Plugin{"rabbitmq_mqtt", "rabbitmq_stomp",
						"rabbitmq_stream", "rabbitmq_multi_dc_replication", "rabbitmq_stream_management"}
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					rabbitmqContainerSpec := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(rabbitmqContainerSpec.Ports).To(ConsistOf([]corev1.ContainerPort{
						{
							Name:          "epmd",
							ContainerPort: 4369,
						},
						{
							Name:          "prometheus-tls",
							ContainerPort: 15691,
						},
						{
							Name:          "amqps",
							ContainerPort: 5671,
						},
						{
							Name:          "management-tls",
							ContainerPort: 15671,
						},
						{
							Name:          "mqtts",
							ContainerPort: 8883,
						},
						{
							Name:          "stomps",
							ContainerPort: 61614,
						},
						{
							Name:          "streams",
							ContainerPort: 5551,
						},
					}))
				})

				It("sets tcp readiness probe to use port amqps", func() {
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					TCPProbe := container.ReadinessProbe.TCPSocket
					Expect(TCPProbe.Port.Type).To(Equal(intstr.String))
					Expect(TCPProbe.Port.StrVal).To(Equal("amqps"))
				})

				It("sets StartupProbe to use HTTPS on management-tls port", func() {
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(container.StartupProbe.ProbeHandler.HTTPGet).NotTo(BeNil())
					Expect(container.StartupProbe.ProbeHandler.HTTPGet.Path).To(Equal("/api/health/checks/reached-target-cluster-size"))
					Expect(container.StartupProbe.ProbeHandler.HTTPGet.Port).To(Equal(intstr.FromString("management-tls")))
					Expect(container.StartupProbe.ProbeHandler.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTPS))
				})
			})
		})

		It("updates the imagePullSecrets list; sets it back to empty list after deleting the configuration", func() {
			stsBuilder.Instance.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "my-shiny-new-secret"}}
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())
			Expect(statefulSet.Spec.Template.Spec.ImagePullSecrets).To(ConsistOf(corev1.LocalObjectReference{Name: "my-shiny-new-secret"}))

			stsBuilder.Instance.Spec.ImagePullSecrets = nil
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())
			Expect(statefulSet.Spec.Template.Spec.ImagePullSecrets).To(BeEmpty())
		})

		It("sets replicas", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			Expect(*statefulSet.Spec.Replicas).To(Equal(int32(1)))
		})

		It("sets a TopologySpreadConstraint", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			Expect(statefulSet.Spec.Template.Spec.TopologySpreadConstraints).To(ConsistOf(
				corev1.TopologySpreadConstraint{
					MaxSkew:           1,
					TopologyKey:       "topology.kubernetes.io/zone",
					WhenUnsatisfiable: corev1.ScheduleAnyway,
					LabelSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{
							"app.kubernetes.io/name": instance.Name,
						},
					},
				}))
		})

		It("has resources requirements on the init container", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			resources := statefulSet.Spec.Template.Spec.InitContainers[0].Resources
			Expect(resources.Requests["cpu"]).To(Equal(k8sresource.MustParse("20m")))
			Expect(resources.Requests["memory"]).To(Equal(k8sresource.MustParse("64Mi")))
			Expect(resources.Limits["cpu"]).To(Equal(k8sresource.MustParse("20m")))
			Expect(resources.Limits["memory"]).To(Equal(k8sresource.MustParse("64Mi")))
		})

		It("exposes required Container Ports", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			requiredContainerPorts := []int32{4369, 5672, 15672, 15692}
			var actualContainerPorts []int32

			container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
			for _, port := range container.Ports {
				actualContainerPorts = append(actualContainerPorts, port.ContainerPort)
			}

			Expect(actualContainerPorts).To(ConsistOf(requiredContainerPorts))
		})

		DescribeTable("plugins exposing ports",
			func(plugin, containerPortName string, port int) {
				instance.Spec.Rabbitmq.AdditionalPlugins = []rabbitmqv1beta1.Plugin{rabbitmqv1beta1.Plugin(plugin)}
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				expectedPort := corev1.ContainerPort{
					Name:          containerPortName,
					ContainerPort: int32(port),
				}
				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.Ports).To(ContainElement(expectedPort))
			},
			func(plugin, _ string, _ int) string { return plugin + " plugin is enabled" },
			Entry(nil, "rabbitmq_mqtt", "mqtt", 1883),
			Entry(nil, "rabbitmq_web_mqtt", "web-mqtt", 15675),
			Entry(nil, "rabbitmq_stomp", "stomp", 61613),
			Entry(nil, "rabbitmq_web_stomp", "web-stomp", 15674),
			Entry(nil, "rabbitmq_web_amqp", "web-amqp", 15678),
			Entry(nil, "rabbitmq_stream", "stream", 5552),
			Entry(nil, "rabbitmq_multi_dc_replication", "stream", 5552),
			Entry(nil, "rabbitmq_stream_management", "stream", 5552),
		)

		It("uses required Environment Variables", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			requiredEnvVariables := []corev1.EnvVar{
				{
					Name: "MY_POD_NAME",
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							FieldPath:  "metadata.name",
							APIVersion: "v1",
						},
					},
				},
				{
					Name: "MY_POD_NAMESPACE",
					ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{
							FieldPath:  "metadata.namespace",
							APIVersion: "v1",
						},
					},
				},
				{
					Name:  "RABBITMQ_ENABLED_PLUGINS_FILE",
					Value: "/operator/enabled_plugins",
				},
				{
					Name:  "K8S_SERVICE_NAME",
					Value: instance.ChildResourceName("nodes"),
				},
				{
					Name:  "RABBITMQ_USE_LONGNAME",
					Value: "true",
				},
				{
					Name:  "RABBITMQ_NODENAME",
					Value: "rabbit@$(MY_POD_NAME).$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
				},
				{
					Name:  "K8S_HOSTNAME_SUFFIX",
					Value: ".$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
				},
			}

			container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
			Expect(container.Env).To(ConsistOf(requiredEnvVariables))
		})

		It("sets default StartupProbe using HTTP management API", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
			Expect(container.StartupProbe).NotTo(BeNil())
			Expect(container.StartupProbe.ProbeHandler.HTTPGet).NotTo(BeNil())
			Expect(container.StartupProbe.ProbeHandler.HTTPGet.Path).To(Equal("/api/health/checks/reached-target-cluster-size"))
			Expect(container.StartupProbe.ProbeHandler.HTTPGet.Port).To(Equal(intstr.FromString("management")))
			Expect(container.StartupProbe.ProbeHandler.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTP))
			Expect(container.StartupProbe.InitialDelaySeconds).To(BeEquivalentTo(10))
			Expect(container.StartupProbe.TimeoutSeconds).To(BeEquivalentTo(5))
			Expect(container.StartupProbe.PeriodSeconds).To(BeEquivalentTo(10))
			Expect(container.StartupProbe.FailureThreshold).To(BeEquivalentTo(30))
		})

		When("annotation rabbitmq.com/legacy-startup-probe is present", func() {
			BeforeEach(func() {
				instance.Annotations = map[string]string{
					rabbitmqv1beta1.LegacyStartupProbeAnnotation: "true",
				}
			})

			It("uses legacy exec StartupProbe with rabbitmqctl eval command", func() {
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.StartupProbe).NotTo(BeNil())
				Expect(container.StartupProbe.ProbeHandler.Exec).NotTo(BeNil())
				Expect(container.StartupProbe.ProbeHandler.Exec.Command).To(Equal([]string{
					"/bin/bash", "-c",
					"[[ \"true\" == \"$(rabbitmqctl eval 'rabbit_nodes:reached_target_cluster_size().')\" ]]",
				}))
				Expect(container.StartupProbe.InitialDelaySeconds).To(BeEquivalentTo(10))
				Expect(container.StartupProbe.TimeoutSeconds).To(BeEquivalentTo(5))
				Expect(container.StartupProbe.PeriodSeconds).To(BeEquivalentTo(10))
				Expect(container.StartupProbe.FailureThreshold).To(BeEquivalentTo(30))
			})
		})

		Context("management.path_prefix in additionalConfig", func() {
			DescribeTable("prepends the configured path prefix to the startup probe HTTP path",
				func(pathPrefix, expectedPath string) {
					instance.Spec.Rabbitmq.AdditionalConfig = fmt.Sprintf("management.path_prefix = %s", pathPrefix)
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(container.StartupProbe.ProbeHandler.HTTPGet).NotTo(BeNil())
					Expect(container.StartupProbe.ProbeHandler.HTTPGet.Path).To(Equal(expectedPath))
				},
				Entry("prefix with leading slash", "/custom-prefix", "/custom-prefix/api/health/checks/reached-target-cluster-size"),
				Entry("prefix without leading slash", "custom-prefix", "/custom-prefix/api/health/checks/reached-target-cluster-size"),
				Entry("prefix with trailing slash", "/custom-prefix/", "/custom-prefix/api/health/checks/reached-target-cluster-size"),
				Entry("prefix with redundant leading and trailing slashes", "//custom-prefix//", "/custom-prefix/api/health/checks/reached-target-cluster-size"),
				Entry("prefix that is only a slash", "/", "/api/health/checks/reached-target-cluster-size"),
				Entry("empty prefix value", "", "/api/health/checks/reached-target-cluster-size"),
			)

			It("does not alter the startup probe path when management.path_prefix is not set", func() {
				instance.Spec.Rabbitmq.AdditionalConfig = "some_other_key = some_value"
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.StartupProbe.ProbeHandler.HTTPGet.Path).To(Equal("/api/health/checks/reached-target-cluster-size"))
			})

			It("finds management.path_prefix among unrelated additionalConfig keys", func() {
				instance.Spec.Rabbitmq.AdditionalConfig = "some_key = 1\nmanagement.path_prefix = /custom-prefix\nother_key = 2"
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.StartupProbe.ProbeHandler.HTTPGet.Path).To(Equal("/custom-prefix/api/health/checks/reached-target-cluster-size"))
			})

			It("combines the path prefix with the management-tls port and HTTPS scheme when TLS is enabled", func() {
				instance.Spec.Rabbitmq.AdditionalConfig = "management.path_prefix = /custom-prefix"
				instance.Spec.TLS.SecretName = "tls-secret"
				instance.Spec.TLS.DisableNonTLSListeners = true
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.StartupProbe.ProbeHandler.HTTPGet.Path).To(Equal("/custom-prefix/api/health/checks/reached-target-cluster-size"))
				Expect(container.StartupProbe.ProbeHandler.HTTPGet.Port).To(Equal(intstr.FromString("management-tls")))
				Expect(container.StartupProbe.ProbeHandler.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTPS))
			})

			It("does not affect the legacy exec startup probe", func() {
				instance.Annotations = map[string]string{
					rabbitmqv1beta1.LegacyStartupProbeAnnotation: "true",
				}
				instance.Spec.Rabbitmq.AdditionalConfig = "management.path_prefix = /custom-prefix"
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.StartupProbe.ProbeHandler.Exec).NotTo(BeNil())
				Expect(container.StartupProbe.ProbeHandler.HTTPGet).To(BeNil())
			})

			It("errors when additionalConfig cannot be parsed", func() {
				instance.Spec.Rabbitmq.AdditionalConfig = " = invalid"
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).NotTo(Succeed())
			})
		})

		Context("management ports in additionalConfig", func() {
			findPort := func(ports []corev1.ContainerPort, name string) corev1.ContainerPort {
				for _, port := range ports {
					if port.Name == name {
						return port
					}
				}
				return corev1.ContainerPort{}
			}

			It("uses management.tcp.port for the management container port", func() {
				instance.Spec.Rabbitmq.AdditionalConfig = customManagementTCPPortConfig
				Expect(builder.StatefulSet().Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(findPort(container.Ports, "management").ContainerPort).To(Equal(int32(15679)))
				Expect(container.StartupProbe.ProbeHandler.HTTPGet.Port).To(Equal(intstr.FromString("management")))
			})

			It("uses management.ssl.port for the management-tls container port when TLS is enabled", func() {
				instance.Spec.Rabbitmq.AdditionalConfig = customManagementPortsConfig
				instance.Spec.TLS.SecretName = "tls-secret"
				Expect(builder.StatefulSet().Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(findPort(container.Ports, "management").ContainerPort).To(Equal(int32(15679)))
				Expect(findPort(container.Ports, "management-tls").ContainerPort).To(Equal(int32(15680)))
			})

			It("uses management.ssl.port when only TLS listeners are enabled", func() {
				instance.Spec.Rabbitmq.AdditionalConfig = "management.ssl.port = 15680"
				instance.Spec.TLS.SecretName = "tls-secret"
				instance.Spec.TLS.DisableNonTLSListeners = true
				Expect(builder.StatefulSet().Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(findPort(container.Ports, "management-tls").ContainerPort).To(Equal(int32(15680)))
				Expect(container.StartupProbe.ProbeHandler.HTTPGet.Port).To(Equal(intstr.FromString("management-tls")))
			})

			It("ignores management.tcp.port when only TLS listeners are enabled", func() {
				instance.Spec.Rabbitmq.AdditionalConfig = customManagementTCPPortConfig
				instance.Spec.TLS.SecretName = "tls-secret"
				instance.Spec.TLS.DisableNonTLSListeners = true
				Expect(builder.StatefulSet().Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(findPort(container.Ports, "management-tls").ContainerPort).To(Equal(int32(15671)))
				Expect(findPort(container.Ports, "management")).To(Equal(corev1.ContainerPort{}))
			})

			DescribeTable("ManagementPorts parses additionalConfig",
				func(additionalConfig string, expectedTCP, expectedTLS int32) {
					tcpPort, tlsPort, err := resource.ManagementPorts(additionalConfig)
					Expect(err).NotTo(HaveOccurred())
					Expect(tcpPort).To(Equal(expectedTCP))
					Expect(tlsPort).To(Equal(expectedTLS))
				},
				Entry("empty config uses the defaults", "", int32(15672), int32(15671)),
				Entry("tcp port only", customManagementTCPPortConfig, int32(15679), int32(15671)),
				Entry("ssl port only", "management.ssl.port = 15680", int32(15672), int32(15680)),
				Entry("both ports", customManagementPortsConfig, int32(15679), int32(15680)),
				Entry("last duplicate wins", "management.tcp.port = 15678\nmanagement.tcp.port = 15679", int32(15679), int32(15671)),
				Entry("commented out key is ignored", "# management.tcp.port = 15679", int32(15672), int32(15671)),
			)

			It("ManagementPorts errors on an empty port value", func() {
				_, _, err := resource.ManagementPorts("management.tcp.port =")
				Expect(err).To(MatchError(ContainSubstring("invalid management.tcp.port")))
			})

			It("keeps the default management ports when they are not set", func() {
				instance.Spec.Rabbitmq.AdditionalConfig = "some_other_key = some_value"
				instance.Spec.TLS.SecretName = "tls-secret"
				Expect(builder.StatefulSet().Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(findPort(container.Ports, "management").ContainerPort).To(Equal(int32(15672)))
				Expect(findPort(container.Ports, "management-tls").ContainerPort).To(Equal(int32(15671)))
			})

			DescribeTable("errors when a management port is not a valid port number",
				func(additionalConfig string) {
					instance.Spec.Rabbitmq.AdditionalConfig = additionalConfig
					Expect(builder.StatefulSet().Update(statefulSet)).To(MatchError(ContainSubstring("invalid management.")))
				},
				Entry("not a number", "management.tcp.port = abc"),
				Entry("zero", "management.tcp.port = 0"),
				Entry("too large", "management.ssl.port = 70000"),
			)
		})

		Context("inter-node TLS", func() {
			It("does not add the CSI volume or mount when disabled", func() {
				instance.Spec.TLS.InterNode = nil
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				Expect(statefulSet.Spec.Template.Spec.Volumes).ToNot(ContainElement(HaveField("Name", "rabbitmq-inter-node-tls")))

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.VolumeMounts).ToNot(ContainElement(HaveField("Name", "rabbitmq-inter-node-tls")))
			})

			When("inter-node TLS is enabled", func() {
				BeforeEach(func() {
					instance.Spec.TLS.InterNode = &rabbitmqv1beta1.InterNodeTLSSpec{
						Enabled: true,
						IssuerRef: rabbitmqv1beta1.CertManagerIssuerReference{
							Name:  "some-ca",
							Kind:  "ClusterIssuer",
							Group: "cert-manager.io",
						},
					}
				})

				It("adds the cert-manager CSI volume with every volumeAttributes entry sourced from the CR", func() {
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					Expect(statefulSet.Spec.Template.Spec.Volumes).To(ContainElement(corev1.Volume{
						Name: "rabbitmq-inter-node-tls",
						CSI: &corev1.CSIVolumeSource{
							Driver:   "csi.cert-manager.io",
							ReadOnly: new(true),
							VolumeAttributes: map[string]string{
								"csi.cert-manager.io/issuer-name":  "some-ca",
								"csi.cert-manager.io/issuer-kind":  "ClusterIssuer",
								"csi.cert-manager.io/issuer-group": "cert-manager.io",
								"csi.cert-manager.io/common-name":  "${POD_NAME}",
								"csi.cert-manager.io/dns-names":    "${POD_NAME}.foo-nodes.${POD_NAMESPACE},${POD_NAME}.foo-nodes.${POD_NAMESPACE}.svc,${POD_NAME}.foo-nodes.${POD_NAMESPACE}.svc.cluster.local",
								"csi.cert-manager.io/key-usages":   "digital signature,key encipherment,server auth,client auth",
								"csi.cert-manager.io/fs-group":     "999",
							},
						},
					}))

					// "fs-group" must be present and positive: see the comment at the volume's
					// construction site in statefulset.go. Omitting it does not fall back to some
					// readable default -- cert-manager-csi-driver wires this attribute key into
					// csi-lib's fsGroupForMetadata check, which otherwise falls through to the CSI
					// VolumeMountGroup field (sourced from the pod's securityContext.fsGroup, which
					// statefulset.go's podTemplateSpec fixes to 0) and rejects any value <= 0, failing
					// the mount outright. "999" matches the RabbitMQ image's own gid for uid 999
					// (rabbitmqImageGID), which the container process already has as its primary gid.
				})

				It("mounts the CSI volume read-only at /etc/rabbitmq-inter-node-tls/", func() {
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(container.VolumeMounts).To(ContainElement(corev1.VolumeMount{
						Name:      "rabbitmq-inter-node-tls",
						MountPath: "/etc/rabbitmq-inter-node-tls/",
						ReadOnly:  true,
					}))
				})

				It("subPath-mounts the generated Erlang terms from server-conf", func() {
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(container.VolumeMounts).To(ContainElement(corev1.VolumeMount{
						Name:      "server-conf",
						MountPath: resource.InterNodeTLSConfigPath,
						SubPath:   resource.InterNodeTLSConfigKey,
					}))
				})

				It("lets spec.override.statefulSet merge into the generated CSI volume and add a second mount", func() {
					// The override is applied as a strategic merge patch, which merges struct/map
					// fields keyed by name/key rather than replacing them outright. corev1.Volume's
					// patchMergeKey is "name", so an override volume with the same name merges into
					// the generated CSI volume's VolumeAttributes map, overwriting keys the override
					// sets (key-usages below) while leaving other generated keys (issuer-name)
					// untouched. But corev1.VolumeMount's patchMergeKey is "mountPath", not "name" --
					// so an override mount for the same volume name at a *different* mountPath does
					// not relocate the generated mount, it adds a second, independent mount entry.
					// The generated mount at interNodeTLSCertDir therefore still exists after the
					// override is applied, and is asserted below alongside the new one.
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									Containers: []corev1.Container{
										{
											Name: "rabbitmq",
											VolumeMounts: []corev1.VolumeMount{
												{Name: "rabbitmq-inter-node-tls", MountPath: "/overridden/"},
											},
										},
									},
									Volumes: []corev1.Volume{
										{
											Name: "rabbitmq-inter-node-tls",
											CSI: &corev1.CSIVolumeSource{
												VolumeAttributes: map[string]string{
													"csi.cert-manager.io/key-usages": "digital signature",
												},
											},
										},
									},
								},
							},
						},
					}
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					var volume corev1.Volume
					for _, v := range statefulSet.Spec.Template.Spec.Volumes {
						if v.Name == "rabbitmq-inter-node-tls" {
							volume = v
							break
						}
					}
					Expect(volume.CSI).NotTo(BeNil())
					Expect(volume.CSI.VolumeAttributes).To(HaveKeyWithValue("csi.cert-manager.io/key-usages", "digital signature"))
					Expect(volume.CSI.VolumeAttributes).To(HaveKeyWithValue("csi.cert-manager.io/issuer-name", "some-ca"))

					container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(container.VolumeMounts).To(ContainElement(corev1.VolumeMount{
						Name: "rabbitmq-inter-node-tls", MountPath: "/overridden/",
					}))
					// The generated mount is not replaced -- it survives alongside the override's
					// mount, because corev1.VolumeMount merges by mountPath, not by volume name.
					Expect(container.VolumeMounts).To(ContainElement(corev1.VolumeMount{
						Name:      "rabbitmq-inter-node-tls",
						MountPath: "/etc/rabbitmq-inter-node-tls/",
						ReadOnly:  true,
					}))
				})
			})
		})

		Context("ExternalSecret", func() {
			When("SecretBackend.ExternalSecret is set", func() {
				JustBeforeEach(func() {
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				})
				BeforeEach(func() {
					instance.Spec.SecretBackend.ExternalSecret.Name = "my-secret"
				})

				It("does not project default user secret to rabbitmq-confd volume", func() {
					rabbitmqConfdVolume := extractVolume(statefulSet.Spec.Template.Spec.Volumes, "rabbitmq-confd")
					defaultUserSecret := extractProjectedSecret(rabbitmqConfdVolume, "foo-default-user")
					Expect(defaultUserSecret.Secret).To(BeNil())
				})

			})

		})

		Context("Vault", func() {
			BeforeEach(func() {
				instance.Spec.SecretBackend.Vault = &rabbitmqv1beta1.VaultSpec{
					Role: "test-role",
				}
			})
			When("secretBackend.vault.defaultUserPath is set", func() {
				JustBeforeEach(func() {
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				})
				BeforeEach(func() {
					instance.Spec.SecretBackend.Vault.DefaultUserPath = "secret/myrabbit/config"
				})

				It("adds general Vault annotations", func() {
					a := statefulSet.Spec.Template.Annotations
					Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject", "true"))
					Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-init-first", "true"))
					Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/role", instance.Spec.SecretBackend.Vault.Role))
				})

				It("adds Vault annotations to fetch the default user", func() {
					a := statefulSet.Spec.Template.Annotations
					Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/secret-volume-path-11-default_user.conf", "/etc/rabbitmq/conf.d"))
					Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-perms-11-default_user.conf", "0640"))
					Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-secret-11-default_user.conf", instance.Spec.SecretBackend.Vault.DefaultUserPath))
					Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-template-11-default_user.conf", `
{{- with secret "secret/myrabbit/config" -}}
default_user = {{ .Data.data.username }}
default_pass = {{ .Data.data.password }}
{{- end }}`))
				})

				When("secretBackend.vault.Annotations is set", func() {
					BeforeEach(func() {
						instance.Spec.SecretBackend.Vault.Annotations = map[string]string{
							"vault.hashicorp.com/agent-init-first": "false",
							"mykey":                                "myval",
						}
					})
					It("overrides operator-set Vault annotations", func() {
						a := statefulSet.Spec.Template.Annotations
						// user overridden annotations
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-init-first", "false"))
						Expect(a).To(HaveKeyWithValue("mykey", "myval"))
						// opererator-set annotations
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject", "true"))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/role", instance.Spec.SecretBackend.Vault.Role))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/secret-volume-path-11-default_user.conf", "/etc/rabbitmq/conf.d"))
					})
				})

				It("does not project default user secret to rabbitmq-confd volume", func() {
					rabbitmqConfdVolume := extractVolume(statefulSet.Spec.Template.Spec.Volumes, "rabbitmq-confd")
					defaultUserSecret := extractProjectedSecret(rabbitmqConfdVolume, "foo-default-user")
					Expect(defaultUserSecret.Secret).To(BeNil())
				})

				It("configures setup-container to render rabbitmqadmin.conf from Vault mounted 11-default-user.conf file", func() {
					setupContainer := extractContainer(statefulSet.Spec.Template.Spec.InitContainers, "setup-container")
					Expect(setupContainer).To(MatchFields(IgnoreExtras, Fields{
						"Command": ConsistOf(
							"sh", "-c", "cp /tmp/erlang-cookie-secret/.erlang.cookie /var/lib/rabbitmq/.erlang.cookie "+
								"&& chmod 600 /var/lib/rabbitmq/.erlang.cookie ; "+
								"cp /tmp/rabbitmq-plugins/enabled_plugins /operator/enabled_plugins ; "+
								"echo '[default]' > /var/lib/rabbitmq/.rabbitmqadmin.conf "+
								"&& sed -e 's/default_user/username/' -e 's/default_pass/password/' /etc/rabbitmq/conf.d/11-default_user.conf >> /var/lib/rabbitmq/.rabbitmqadmin.conf "+
								"&& chmod 600 /var/lib/rabbitmq/.rabbitmqadmin.conf ; sleep 30",
						),
						"VolumeMounts": Not(ContainElement([]corev1.VolumeMount{
							{
								Name:      "rabbitmq-confd",
								MountPath: "/tmp/default_user.conf",
								SubPath:   "default_user.conf",
							},
						})),
					}))
				})
				Context("credential updater sidecar container", func() {
					var sidecar corev1.Container
					JustBeforeEach(func() {
						Expect(stsBuilder.Update(statefulSet)).To(Succeed())
						sidecar = extractContainer(
							statefulSet.Spec.Template.Spec.Containers,
							"default-user-credential-updater")
					})
					When("disabled", func() {
						BeforeEach(func() {
							instance.Spec.SecretBackend.Vault.DefaultUserUpdaterImage = new("")
						})
						It("does not deploy sidecar container", func() {
							Expect(sidecar).To(Equal(corev1.Container{}))
						})
					})

					When("enabled", func() {
						BeforeEach(func() {
							instance.Spec.SecretBackend.Vault.DefaultUserUpdaterImage = new("updater-img")
						})
						When("a custom management port is set", func() {
							BeforeEach(func() {
								instance.Spec.Rabbitmq.AdditionalConfig = customManagementTCPPortConfig
							})
							It("points the sidecar at that port", func() {
								Expect(sidecar.Args).To(ContainElement("http://127.0.0.1:15679"))
							})
						})
						When("TLS is enabled and a custom management.ssl.port is set", func() {
							BeforeEach(func() {
								instance.Spec.TLS.SecretName = "tls-secret"
								instance.Spec.Rabbitmq.AdditionalConfig = customManagementPortsConfig
							})
							It("points the sidecar at the TLS port", func() {
								Expect(sidecar.Args).To(ContainElement("https://$(HOSTNAME_DOMAIN):15680"))
							})
						})

						It("configures default credential updater sidecar container", func() {
							expectedContainer := corev1.Container{
								Name: "default-user-credential-updater",
								Resources: corev1.ResourceRequirements{
									Limits: corev1.ResourceList{
										"cpu":    k8sresource.MustParse("500m"),
										"memory": k8sresource.MustParse("128Mi"),
									},
									Requests: corev1.ResourceList{
										"cpu":    k8sresource.MustParse("10m"),
										"memory": k8sresource.MustParse("512Ki"),
									},
								},
								Image: "updater-img",
								Args: []string{
									"--management-uri", "http://127.0.0.1:15672",
									"-v", "4"},
								VolumeMounts: []corev1.VolumeMount{
									{
										Name:      "rabbitmq-erlang-cookie",
										MountPath: "/var/lib/rabbitmq/",
									},
								},
								Env: []corev1.EnvVar{
									{
										Name: "MY_POD_NAME",
										ValueFrom: &corev1.EnvVarSource{
											FieldRef: &corev1.ObjectFieldSelector{
												FieldPath:  "metadata.name",
												APIVersion: "v1",
											},
										},
									},
									{
										Name: "MY_POD_NAMESPACE",
										ValueFrom: &corev1.EnvVarSource{
											FieldRef: &corev1.ObjectFieldSelector{
												FieldPath:  "metadata.namespace",
												APIVersion: "v1",
											},
										},
									},
									{
										Name:  "K8S_SERVICE_NAME",
										Value: "foo-nodes",
									},
									{
										Name:  "HOSTNAME_DOMAIN",
										Value: "$(MY_POD_NAME).$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
									},
								},
							}
							Expect(sidecar).To(Equal(expectedContainer))
						})
						When("TLS is enabled with certs from K8s secret", func() {
							BeforeEach(func() {
								instance.Spec.TLS.SecretName = "my-certs"
							})
							It("mounts rabbitmq-tls volume", func() {
								Expect(sidecar.VolumeMounts).To(ContainElement(corev1.VolumeMount{
									Name:      "rabbitmq-tls",
									MountPath: "/etc/rabbitmq-tls/",
									ReadOnly:  true,
								}))
							})
							It("configures sidecar to talk to RabbitMQ Management API via TLS", func() {
								Expect(sidecar.Args).To(ContainElement(Equal("https://$(HOSTNAME_DOMAIN):15671")))
							})
						})
					})
				})
			})

			When("secretBackend.vault.tls is set", func() {
				BeforeEach(func() {
					instance.Spec.SecretBackend.Vault.TLS.PKIIssuerPath = "pki/issue/vmware-com"
					instance.Name = "myrabbit"
				})
				Context("with only required config", func() {
					BeforeEach(func() {
						Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					})

					It("adds Vault annnotations requesting new leaf certs", func() {
						a := statefulSet.Spec.Template.Annotations
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/secret-volume-path-tls.crt", "/etc/rabbitmq-tls"))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/secret-volume-path-tls.key", "/etc/rabbitmq-tls"))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/secret-volume-path-ca.crt", "/etc/rabbitmq-tls"))

						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-secret-tls.crt", instance.Spec.SecretBackend.Vault.TLS.PKIIssuerPath))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-secret-tls.key", instance.Spec.SecretBackend.Vault.TLS.PKIIssuerPath))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-secret-ca.crt", instance.Spec.SecretBackend.Vault.TLS.PKIIssuerPath))

						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-template-tls.crt", `
{{- with secret "pki/issue/vmware-com" "common_name=myrabbit.foo-namespace.svc" "alt_names=myrabbit-server-0.myrabbit-nodes.foo-namespace" "ip_sans=" -}}
{{ .Data.certificate }}
{{- if .Data.ca_chain -}}
{{- $lastintermediatecertindex := len .Data.ca_chain | subtract 1 -}}
{{ range $index, $cacert := .Data.ca_chain }}
{{ if (lt $index $lastintermediatecertindex) }}
{{ $cacert }}
{{ end }}
{{ end }}
{{- end -}}
{{- end -}}`))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-template-tls.key", `
{{- with secret "pki/issue/vmware-com" "common_name=myrabbit.foo-namespace.svc" "alt_names=myrabbit-server-0.myrabbit-nodes.foo-namespace" "ip_sans=" -}}
{{ .Data.private_key }}
{{- end }}`))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-template-ca.crt", `
{{- with secret "pki/issue/vmware-com" "common_name=myrabbit.foo-namespace.svc" "alt_names=myrabbit-server-0.myrabbit-nodes.foo-namespace" "ip_sans=" -}}
{{ .Data.issuing_ca }}
{{- end }}`))
					})
				})
				Context("with all optional config", func() {
					BeforeEach(func() {
						instance.Spec.SecretBackend.Vault.TLS.CommonName = "myrabbit.com"
						instance.Spec.SecretBackend.Vault.TLS.AltNames = "alt1,alt2"
						instance.Spec.SecretBackend.Vault.TLS.IpSans = "9.9.9.9"
						instance.Spec.SecretBackend.Vault.TLS.PKIRootPath = "pki-root/certs/ca"
						Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					})

					It("adds Vault annnotations requesting new leaf certs", func() {
						a := statefulSet.Spec.Template.Annotations
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-template-tls.crt", `
{{- with secret "pki/issue/vmware-com" "common_name=myrabbit.com" "alt_names=myrabbit-server-0.myrabbit-nodes.foo-namespace,alt1,alt2" "ip_sans=9.9.9.9" -}}
{{ .Data.certificate }}
{{- if .Data.ca_chain -}}
{{- $lastintermediatecertindex := len .Data.ca_chain | subtract 1 -}}
{{ range $index, $cacert := .Data.ca_chain }}
{{ if (lt $index $lastintermediatecertindex) }}
{{ $cacert }}
{{ end }}
{{ end }}
{{- end -}}
{{- end -}}`))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-template-tls.key", `
{{- with secret "pki/issue/vmware-com" "common_name=myrabbit.com" "alt_names=myrabbit-server-0.myrabbit-nodes.foo-namespace,alt1,alt2" "ip_sans=9.9.9.9" -}}
{{ .Data.private_key }}
{{- end }}`))
						Expect(a).To(HaveKeyWithValue("vault.hashicorp.com/agent-inject-template-ca.crt", `
{{- with secret "pki-root/certs/ca" -}}
{{ .Data.certificate }}
{{- end }}`))
					})
				})
			})
		})

		Context("Rabbitmq container volume mounts", func() {
			DescribeTable("Volume mounts depending on spec configuration and '/var/lib/rabbitmq/' always mounts before '/var/lib/rabbitmq/mnesia/' ",
				func(rabbitmqEnv, advancedConfig, erlInet string, interNodeTLS bool) {
					stsBuilder := builder.StatefulSet()
					stsBuilder.Instance.Spec.Rabbitmq.EnvConfig = rabbitmqEnv
					stsBuilder.Instance.Spec.Rabbitmq.AdvancedConfig = advancedConfig
					stsBuilder.Instance.Spec.Rabbitmq.ErlangInetConfig = erlInet
					if interNodeTLS {
						stsBuilder.Instance.Spec.TLS.InterNode = &rabbitmqv1beta1.InterNodeTLSSpec{
							Enabled:   true,
							IssuerRef: rabbitmqv1beta1.CertManagerIssuerReference{Name: "some-ca"},
						}
					}
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					expectedVolumeMounts := []corev1.VolumeMount{
						{Name: "persistence", MountPath: "/var/lib/rabbitmq/mnesia/"},
						{Name: "rabbitmq-erlang-cookie", MountPath: "/var/lib/rabbitmq/"},
						{Name: "pod-info", MountPath: "/etc/pod-info/"},
						{Name: "rabbitmq-confd", MountPath: "/etc/rabbitmq/conf.d/10-operatorDefaults.conf", SubPath: "operatorDefaults.conf"},
						{Name: "rabbitmq-confd", MountPath: "/etc/rabbitmq/conf.d/11-default_user.conf", SubPath: "default_user.conf"},
						{Name: "rabbitmq-confd", MountPath: "/etc/rabbitmq/conf.d/90-userDefinedConfiguration.conf", SubPath: "userDefinedConfiguration.conf"},
						{Name: "rabbitmq-plugins", MountPath: "/operator"},
					}

					if rabbitmqEnv != "" || interNodeTLS {
						expectedVolumeMounts = append(expectedVolumeMounts, corev1.VolumeMount{
							Name: "server-conf", MountPath: "/etc/rabbitmq/rabbitmq-env.conf", SubPath: "rabbitmq-env.conf"})
					}

					if advancedConfig != "" {
						expectedVolumeMounts = append(expectedVolumeMounts, corev1.VolumeMount{
							Name: "server-conf", MountPath: "/etc/rabbitmq/advanced.config", SubPath: "advanced.config"})
					}

					if erlInet != "" {
						expectedVolumeMounts = append(expectedVolumeMounts, corev1.VolumeMount{
							Name: "server-conf", MountPath: "/etc/rabbitmq/erl_inetrc", SubPath: "erl_inetrc"})
					}

					if interNodeTLS {
						expectedVolumeMounts = append(expectedVolumeMounts,
							corev1.VolumeMount{
								Name: "server-conf", MountPath: resource.InterNodeTLSConfigPath, SubPath: resource.InterNodeTLSConfigKey},
							corev1.VolumeMount{
								Name: "rabbitmq-inter-node-tls", MountPath: "/etc/rabbitmq-inter-node-tls/", ReadOnly: true},
						)
					}

					container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(container.VolumeMounts).To(ConsistOf(expectedVolumeMounts))
					Expect(container.VolumeMounts[0]).To(Equal(corev1.VolumeMount{
						Name:      "rabbitmq-erlang-cookie",
						MountPath: "/var/lib/rabbitmq/",
					}))
					Expect(container.VolumeMounts[1]).To(Equal(corev1.VolumeMount{
						Name:      "persistence",
						MountPath: "/var/lib/rabbitmq/mnesia/",
					}))
				},
				Entry("All env + advanced + erl-inet configs are set", "rabbitmq-env-is-set", "advanced-config-is-set", "erl-inet-rc-is-set", false),
				Entry("Both env and advanced configs are set", "rabbitmq-env-is-set", "advanced-config-is-set", "", false),
				Entry("Both advanced and erl-inet configs are set", "", "advanced-config-is-set", "erl-inet-rc-is-set", false),
				Entry("Both env and erl-inet configs are set", "rabbitmq-env-is-set", "", "erl-inet-rc-is-set", false),
				Entry("Only env config is set", "rabbitmq-env-is-set", "", "", false),
				Entry("Only advanced config is set", "", "advanced-config-is-set", "", false),
				Entry("Only erl-inet config is set", "", "", "erl-inet-rc-is-set", false),
				Entry("No configs are set", "", "", "", false),
				Entry("All env + advanced + erl-inet configs are set, inter-node TLS enabled", "rabbitmq-env-is-set", "advanced-config-is-set", "erl-inet-rc-is-set", true),
				Entry("Both env and advanced configs are set, inter-node TLS enabled", "rabbitmq-env-is-set", "advanced-config-is-set", "", true),
				Entry("Both advanced and erl-inet configs are set, inter-node TLS enabled", "", "advanced-config-is-set", "erl-inet-rc-is-set", true),
				Entry("Both env and erl-inet configs are set, inter-node TLS enabled", "rabbitmq-env-is-set", "", "erl-inet-rc-is-set", true),
				Entry("Only env config is set, inter-node TLS enabled", "rabbitmq-env-is-set", "", "", true),
				Entry("Only advanced config is set, inter-node TLS enabled", "", "advanced-config-is-set", "", true),
				Entry("Only erl-inet config is set, inter-node TLS enabled", "", "", "erl-inet-rc-is-set", true),
				Entry("No configs are set, only inter-node TLS enabled", "", "", "", true),
			)
		})

		Context("Volumes", func() {
			DescribeTable("Volumes based on user configuration", func(rabbitmqEnv, advancedConfig, erlInetRc string, interNodeTLS bool) {
				stsBuilder := builder.StatefulSet()
				stsBuilder.Instance.Spec.Rabbitmq.EnvConfig = rabbitmqEnv
				stsBuilder.Instance.Spec.Rabbitmq.AdvancedConfig = advancedConfig
				stsBuilder.Instance.Spec.Rabbitmq.ErlangInetConfig = erlInetRc
				if interNodeTLS {
					stsBuilder.Instance.Spec.TLS.InterNode = &rabbitmqv1beta1.InterNodeTLSSpec{
						Enabled:   true,
						IssuerRef: rabbitmqv1beta1.CertManagerIssuerReference{Name: "some-ca"},
					}
				}
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				expectedVolumes := []corev1.Volume{
					{
						Name: "plugins-conf",
						ConfigMap: &corev1.ConfigMapVolumeSource{
							Name: instance.ChildResourceName("plugins-conf"),
						},
					},
					{
						Name: "rabbitmq-confd",
						Projected: &corev1.ProjectedVolumeSource{
							Sources: []corev1.VolumeProjection{

								{
									ConfigMap: &corev1.ConfigMapProjection{
										Name: builder.Instance.ChildResourceName("server-conf"),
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
										Name: builder.Instance.ChildResourceName("default-user"),
										Items: []corev1.KeyToPath{
											{
												Key:  "default_user.conf",
												Path: "default_user.conf",
											},
										},
									},
								},
							},
						},
					},
					{
						Name:     "rabbitmq-erlang-cookie",
						EmptyDir: &corev1.EmptyDirVolumeSource{},
					},
					{
						Name: "erlang-cookie-secret",
						Secret: &corev1.SecretVolumeSource{
							SecretName: instance.ChildResourceName("erlang-cookie"),
						},
					},
					{
						Name:     "rabbitmq-plugins",
						EmptyDir: &corev1.EmptyDirVolumeSource{},
					},
					{
						Name: "pod-info",
						DownwardAPI: &corev1.DownwardAPIVolumeSource{
							Items: []corev1.DownwardAPIVolumeFile{
								{
									Path: "skipPreStopChecks",
									FieldRef: &corev1.ObjectFieldSelector{
										FieldPath: "metadata.labels['skipPreStopChecks']",
									},
								},
							},
						},
					},
				}

				if rabbitmqEnv != "" || advancedConfig != "" || erlInetRc != "" || interNodeTLS {
					expectedVolumes = append(expectedVolumes, corev1.Volume{
						Name: "server-conf",
						ConfigMap: &corev1.ConfigMapVolumeSource{
							Name: instance.ChildResourceName("server-conf")}})
				}

				if interNodeTLS {
					expectedVolumes = append(expectedVolumes, corev1.Volume{
						Name: "rabbitmq-inter-node-tls",
						CSI: &corev1.CSIVolumeSource{
							Driver:   "csi.cert-manager.io",
							ReadOnly: new(true),
							VolumeAttributes: map[string]string{
								"csi.cert-manager.io/issuer-name":  "some-ca",
								"csi.cert-manager.io/issuer-kind":  "",
								"csi.cert-manager.io/issuer-group": "",
								"csi.cert-manager.io/common-name":  "${POD_NAME}",
								"csi.cert-manager.io/dns-names":    "${POD_NAME}.foo-nodes.${POD_NAMESPACE},${POD_NAME}.foo-nodes.${POD_NAMESPACE}.svc,${POD_NAME}.foo-nodes.${POD_NAMESPACE}.svc.cluster.local",
								"csi.cert-manager.io/key-usages":   "digital signature,key encipherment,server auth,client auth",
								"csi.cert-manager.io/fs-group":     "999",
							},
						},
					})
				}

				Expect(statefulSet.Spec.Template.Spec.Volumes).To(ConsistOf(expectedVolumes))

			},
				Entry("All env + advanced + erl-inet configs are set", "rabbitmq-env-is-set", "advanced-config-is-set", "erl-inet-rc-is-set", false),
				Entry("Both env and advanced configs are set", "rabbitmq-env-is-set", "advanced-config-is-set", "", false),
				Entry("Both advanced and erl-inet configs are set", "", "advanced-config-is-set", "erl-inet-rc-is-set", false),
				Entry("Both env and erl-inet configs are set", "rabbitmq-env-is-set", "", "erl-inet-rc-is-set", false),
				Entry("Only env config is set", "rabbitmq-env-is-set", "", "", false),
				Entry("Only advanced config is set", "", "advanced-config-is-set", "", false),
				Entry("Only erl-inet config is set", "", "", "erl-inet-rc-is-set", false),
				Entry("No configs are set", "", "", "", false),
				Entry("All env + advanced + erl-inet configs are set, inter-node TLS enabled", "rabbitmq-env-is-set", "advanced-config-is-set", "erl-inet-rc-is-set", true),
				Entry("Both env and advanced configs are set, inter-node TLS enabled", "rabbitmq-env-is-set", "advanced-config-is-set", "", true),
				Entry("Both advanced and erl-inet configs are set, inter-node TLS enabled", "", "advanced-config-is-set", "erl-inet-rc-is-set", true),
				Entry("Both env and erl-inet configs are set, inter-node TLS enabled", "rabbitmq-env-is-set", "", "erl-inet-rc-is-set", true),
				Entry("Only env config is set, inter-node TLS enabled", "rabbitmq-env-is-set", "", "", true),
				Entry("Only advanced config is set, inter-node TLS enabled", "", "advanced-config-is-set", "", true),
				Entry("Only erl-inet config is set, inter-node TLS enabled", "", "", "erl-inet-rc-is-set", true),
				Entry("No configs are set, only inter-node TLS enabled", "", "", "", true),
			)

			It("defines an emptyDir volume when storage == 0", func() {
				zero, _ := k8sresource.ParseQuantity("0")

				stsBuilder := builder.StatefulSet()
				stsBuilder.Instance.Spec.Persistence.Storage = &zero
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				expectedVolume := corev1.Volume{
					Name:     "persistence",
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				}

				Expect(statefulSet.Spec.Template.Spec.Volumes).To(ContainElement(expectedVolume))
			})

			It("defines an emptyDir volume with sizeLimit and medium when storage == 0 and emptyDir config received", func() {
				zero, _ := k8sresource.ParseQuantity("0")

				stsBuilder := builder.StatefulSet()
				stsBuilder.Instance.Spec.Persistence.Storage = &zero
				stsBuilder.Instance.Spec.Persistence.EmptyDir = &rabbitmqv1beta1.RabbitmqClusterEmptyDirSpec{
					SizeLimit: new(k8sresource.MustParse("500Mi")),
					Medium:    corev1.StorageMediumMemory,
				}
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				expectedVolume := corev1.Volume{
					Name: "persistence",
					EmptyDir: &corev1.EmptyDirVolumeSource{
						SizeLimit: new(k8sresource.MustParse("500Mi")),
						Medium:    corev1.StorageMediumMemory,
					},
				}

				Expect(statefulSet.Spec.Template.Spec.Volumes).To(ContainElement(expectedVolume))
			})
		})

		It("uses the correct service account", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			Expect(statefulSet.Spec.Template.Spec.ServiceAccountName).To(Equal(instance.ChildResourceName("server")))
		})

		It("mounts the service account in its pods", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			Expect(*statefulSet.Spec.Template.Spec.AutomountServiceAccountToken).To(BeTrue())
		})

		When("RabbitMQ version is 4.1.0 or greater", func() {
			BeforeEach(func() {
				instance.Annotations = map[string]string{
					rabbitmqv1beta1.RabbitmqVersionAnnotation: "4.1.0",
				}
			})

			It("still uses the correct service account", func() {
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				Expect(statefulSet.Spec.Template.Spec.ServiceAccountName).To(Equal(instance.ChildResourceName("server")))
			})

			It("still mounts the service account token in its pods", func() {
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				Expect(*statefulSet.Spec.Template.Spec.AutomountServiceAccountToken).To(BeTrue())
			})
		})

		It("creates the required SecurityContext", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			rmqUID := int64(999)

			expectedPodSecurityContext := &corev1.PodSecurityContext{
				FSGroup:      new(int64(0)),
				RunAsUser:    &rmqUID,
				RunAsNonRoot: new(bool(true)),
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			}

			Expect(statefulSet.Spec.Template.Spec.SecurityContext).To(Equal(expectedPodSecurityContext))
		})

		It("defines a Readiness Probe", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
			TCPProbe := container.ReadinessProbe.TCPSocket
			Expect(TCPProbe.Port.Type).To(Equal(intstr.String))
			Expect(TCPProbe.Port.StrVal).To(Equal("amqp"))
		})

		It("templates the correct InitContainer", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			initContainers := statefulSet.Spec.Template.Spec.InitContainers
			Expect(initContainers).To(HaveLen(1))

			initContainer := extractContainer(initContainers, "setup-container")
			Expect(initContainer).To(MatchFields(IgnoreExtras, Fields{
				"Image": Equal("rabbitmq-image-from-cr"),
				"Command": ConsistOf(
					"sh", "-c", "cp /tmp/erlang-cookie-secret/.erlang.cookie /var/lib/rabbitmq/.erlang.cookie "+
						"&& chmod 600 /var/lib/rabbitmq/.erlang.cookie ; "+
						"cp /tmp/rabbitmq-plugins/enabled_plugins /operator/enabled_plugins ; "+
						"echo '[default]' > /var/lib/rabbitmq/.rabbitmqadmin.conf "+
						"&& sed -e 's/default_user/username/' -e 's/default_pass/password/' /tmp/default_user.conf >> /var/lib/rabbitmq/.rabbitmqadmin.conf "+
						"&& chmod 600 /var/lib/rabbitmq/.rabbitmqadmin.conf ; sleep 30",
				),
				"VolumeMounts": ConsistOf([]corev1.VolumeMount{
					{
						Name:      "plugins-conf",
						MountPath: "/tmp/rabbitmq-plugins/",
					},
					{
						Name:      "rabbitmq-erlang-cookie",
						MountPath: "/var/lib/rabbitmq/",
					},
					{
						Name:      "erlang-cookie-secret",
						MountPath: "/tmp/erlang-cookie-secret/",
					},
					{
						Name:      "rabbitmq-plugins",
						MountPath: "/operator",
					},
					{
						Name:      "persistence",
						MountPath: "/var/lib/rabbitmq/mnesia/",
					},
					{
						Name:      "rabbitmq-confd",
						MountPath: "/tmp/default_user.conf",
						SubPath:   "default_user.conf",
					},
				}),
				"SecurityContext": BeEquivalentTo(&corev1.SecurityContext{
					AllowPrivilegeEscalation: new(bool(false)),
					Capabilities: &corev1.Capabilities{
						Drop: []corev1.Capability{"ALL"},
					},
					Privileged:             new(bool(false)),
					ReadOnlyRootFilesystem: new(bool(true)),
					RunAsNonRoot:           new(bool(true)),
					SeccompProfile: &corev1.SeccompProfile{
						Type: corev1.SeccompProfileTypeRuntimeDefault,
					},
				}),
			}))
		})

		It("sets TerminationGracePeriodSeconds in podTemplate as provided in instance spec", func() {
			instance.Spec.TerminationGracePeriodSeconds = new(int64(10))
			builder = &resource.RabbitmqResourceBuilder{
				Instance: &instance,
				Scheme:   scheme,
			}

			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			gracePeriodSeconds := statefulSet.Spec.Template.Spec.TerminationGracePeriodSeconds
			Expect(gracePeriodSeconds).To(Equal(new(int64(10))))

			// TerminationGracePeriodSeconds is used to set commands timeouts in the preStop hook
			expectedPreStopCommand := []string{"/bin/bash", "-c", "if [ ! -z \"$(cat /etc/pod-info/skipPreStopChecks)\" ]; then exit 0; fi; rabbitmq-upgrade await_online_quorum_plus_one -t 10 && (rabbitmq-upgrade await_online_synchronized_mirror -t 10 || true) && rabbitmq-upgrade drain -t 10"}
			Expect(statefulSet.Spec.Template.Spec.Containers[0].Lifecycle.PreStop.Exec.Command).To(Equal(expectedPreStopCommand))
		})

		It("checks mirror and quorum queue status in preStop hook", func() {
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			expectedPreStopCommand := []string{"/bin/bash", "-c", "if [ ! -z \"$(cat /etc/pod-info/skipPreStopChecks)\" ]; then exit 0; fi; rabbitmq-upgrade await_online_quorum_plus_one -t 604800 && (rabbitmq-upgrade await_online_synchronized_mirror -t 604800 || true) && rabbitmq-upgrade drain -t 604800"}

			Expect(statefulSet.Spec.Template.Spec.Containers[0].Lifecycle.PreStop.Exec.Command).To(Equal(expectedPreStopCommand))
		})

		Context("resources requirements", func() {
			It("sets StatefulSet resource requirements", func() {
				instance.Spec.Resources = &corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    k8sresource.MustParse("10m"),
						corev1.ResourceMemory: k8sresource.MustParse("3Gi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    k8sresource.MustParse("11m"),
						corev1.ResourceMemory: k8sresource.MustParse("4Gi"),
					},
				}

				builder = &resource.RabbitmqResourceBuilder{
					Instance: &instance,
					Scheme:   scheme,
				}

				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				expectedCPURequest, _ := k8sresource.ParseQuantity("10m")
				expectedMemoryRequest, _ := k8sresource.ParseQuantity("3Gi")
				expectedCPULimit, _ := k8sresource.ParseQuantity("11m")
				expectedMemoryLimit, _ := k8sresource.ParseQuantity("4Gi")

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.Resources.Requests[corev1.ResourceCPU]).To(Equal(expectedCPURequest))
				Expect(container.Resources.Requests[corev1.ResourceMemory]).To(Equal(expectedMemoryRequest))
				Expect(container.Resources.Limits[corev1.ResourceCPU]).To(Equal(expectedCPULimit))
				Expect(container.Resources.Limits[corev1.ResourceMemory]).To(Equal(expectedMemoryLimit))
			})

			It("does not set any resource requirements if empty maps are provided in the CR", func() {
				instance.Spec.Resources = &corev1.ResourceRequirements{
					Requests: corev1.ResourceList{},
					Limits:   corev1.ResourceList{},
				}

				builder = &resource.RabbitmqResourceBuilder{
					Instance: &instance,
					Scheme:   scheme,
				}

				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.Resources.Requests).To(BeEmpty())
				Expect(container.Resources.Limits).To(BeEmpty())
			})
		})

		When("configures private image", func() {
			It("uses the instance ImagePullSecrets and image reference when provided", func() {
				instance.Spec.Image = "my-private-repo/rabbitmq:latest"
				instance.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "my-great-secret"}}
				builder = &resource.RabbitmqResourceBuilder{
					Instance: &instance,
					Scheme:   scheme,
				}

				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
				Expect(container.Image).To(Equal("my-private-repo/rabbitmq:latest"))
				Expect(statefulSet.Spec.Template.Spec.ImagePullSecrets).To(ConsistOf(corev1.LocalObjectReference{Name: "my-great-secret"}))
			})
		})

		It("sets the container security context", func() {
			instance.Spec.Resources = &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{},
				Limits:   corev1.ResourceList{},
			}

			builder = &resource.RabbitmqResourceBuilder{
				Instance: &instance,
				Scheme:   scheme,
			}

			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())

			container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
			Expect(container.SecurityContext).To(BeEquivalentTo(&corev1.SecurityContext{
				AllowPrivilegeEscalation: new(bool(false)),
				Capabilities: &corev1.Capabilities{
					Drop: []corev1.Capability{"ALL"},
				},
				Privileged:             new(bool(false)),
				ReadOnlyRootFilesystem: new(bool(true)),
				RunAsNonRoot:           new(bool(true)),
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			}))
		})

		It("sets the replica count of the StatefulSet to the instance value", func() {
			instance.Spec.Replicas = new(int32(3))
			builder = &resource.RabbitmqResourceBuilder{
				Instance: &instance,
				Scheme:   scheme,
			}
			stsBuilder := builder.StatefulSet()
			Expect(stsBuilder.Update(statefulSet)).To(Succeed())
			Expect(*statefulSet.Spec.Replicas).To(Equal(int32(3)))
		})

		Context("Persistent Volume Claim template", func() {
			It("updates the PersistentVolumeClaim storage capacity", func() {
				defaultCapacity, _ := k8sresource.ParseQuantity("10Gi")

				statefulSet.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{
					{
						Name:      "persistence",
						Namespace: instance.Namespace,
						Spec: corev1.PersistentVolumeClaimSpec{
							AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
							Resources: corev1.VolumeResourceRequirements{
								Requests: map[corev1.ResourceName]k8sresource.Quantity{
									corev1.ResourceStorage: defaultCapacity,
								},
							},
						},
					},
				}

				newCapacity, _ := k8sresource.ParseQuantity("21Gi")
				stsBuilder.Instance.Spec.Persistence.Storage = &newCapacity
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				Expect(statefulSet.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests["storage"]).To(Equal(newCapacity))
			})

			When("spec.persistence.storage is provided and the default pvc is also configured in override", func() {
				It("sets the default pvc to what's provided in override", func() {
					seven := k8sresource.MustParse("7Gi")
					builder.Instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							VolumeClaimTemplates: []rabbitmqv1beta1.PersistentVolumeClaim{
								{
									Name:      "persistence",
									Namespace: instance.Namespace,
									Spec: corev1.PersistentVolumeClaimSpec{
										Resources: corev1.VolumeResourceRequirements{
											Requests: corev1.ResourceList{
												corev1.ResourceStorage: seven,
											},
										},
										StorageClassName: nil,
									},
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					obj, err := stsBuilder.Build()
					Expect(err).NotTo(HaveOccurred())
					statefulSet := obj.(*appsv1.StatefulSet)

					newCapacity, _ := k8sresource.ParseQuantity("21Gi")
					stsBuilder.Instance.Spec.Persistence.Storage = &newCapacity
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					Expect(statefulSet.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests["storage"]).To(Equal(seven))
				})
			})
		})

		When("stateful set override are provided", func() {
			It("overrides statefulSet.ObjectMeta.Annotations", func() {
				instance.Annotations = map[string]string{
					"key1":    "value1",
					"keep-me": "keep-me",
				}
				instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					EmbeddedLabelsAnnotations: &rabbitmqv1beta1.EmbeddedLabelsAnnotations{
						Annotations: map[string]string{
							"new-key": "new-value",
							"key1":    "new-value",
						},
					},
				}
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				Expect(statefulSet.ObjectMeta.Name).To(Equal(instance.Name))
				Expect(statefulSet.ObjectMeta.Namespace).To(Equal(instance.Namespace))
				Expect(statefulSet.ObjectMeta.Labels).To(Equal(map[string]string{
					"app.kubernetes.io/name":      instance.Name,
					"app.kubernetes.io/component": "rabbitmq",
					"app.kubernetes.io/part-of":   "rabbitmq",
				}))

				Expect(statefulSet.ObjectMeta.Annotations).To(Equal(map[string]string{
					"new-key": "new-value",
					"key1":    "new-value",
					"keep-me": "keep-me",
				}))
			})

			It("overrides statefulSet.ObjectMeta.Labels", func() {
				instance.Annotations = map[string]string{"my-key": "my-value"}
				instance.Labels = map[string]string{
					"key1":    "value1",
					"keep-me": "keep-me",
				}
				instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					EmbeddedLabelsAnnotations: &rabbitmqv1beta1.EmbeddedLabelsAnnotations{
						Labels: map[string]string{
							"new-label-key": "new-label-value",
							"key1":          "new-value",
						},
					},
				}
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				Expect(statefulSet.ObjectMeta.Name).To(Equal(instance.Name))
				Expect(statefulSet.ObjectMeta.Namespace).To(Equal(instance.Namespace))
				Expect(statefulSet.ObjectMeta.Annotations).To(Equal(map[string]string{"my-key": "my-value"}))
				Expect(statefulSet.ObjectMeta.Labels).To(Equal(map[string]string{
					"new-label-key":               "new-label-value",
					"key1":                        "new-value",
					"keep-me":                     "keep-me",
					"app.kubernetes.io/component": "rabbitmq",
					"app.kubernetes.io/part-of":   "rabbitmq",
					"app.kubernetes.io/name":      "foo",
				}))
			})

			It("overrides statefulSet.spec.replicas", func() {
				instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						Replicas: new(int32(10)),
					},
				}

				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				Expect(*statefulSet.Spec.Replicas).To(Equal(int32(10)))
			})

			It("overrides statefulSet.spec.MinReadySeconds", func() {
				instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						MinReadySeconds: 10,
					},
				}

				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				Expect(statefulSet.Spec.MinReadySeconds).To(Equal(int32(10)))
			})

			It("overrides statefulSet.spec.podManagementPolicy", func() {
				instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						PodManagementPolicy: "my-policy",
					},
				}

				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				Expect(string(statefulSet.Spec.PodManagementPolicy)).To(Equal("my-policy"))
			})

			It("overrides statefulSet.spec.UpdateStrategy", func() {
				instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						UpdateStrategy: &appsv1.StatefulSetUpdateStrategy{
							Type: "OnDelete",
							RollingUpdate: &appsv1.RollingUpdateStatefulSetStrategy{
								Partition: new(int32(1)),
							},
						},
					},
				}

				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				Expect(string(statefulSet.Spec.UpdateStrategy.Type)).To(Equal("OnDelete"))
				Expect(*statefulSet.Spec.UpdateStrategy.RollingUpdate.Partition).To(Equal(int32(1)))
			})

			It("overrides statefulSet.spec.persistentVolumeClaimRetentionPolicy", func() {
				instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						PersistentVolumeClaimRetentionPolicy: &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{
							WhenDeleted: "Retain",
							WhenScaled:  "Delete",
						},
					},
				}

				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())
				Expect(string(statefulSet.Spec.PersistentVolumeClaimRetentionPolicy.WhenScaled)).To(Equal("Delete"))
				Expect(string(statefulSet.Spec.PersistentVolumeClaimRetentionPolicy.WhenDeleted)).To(Equal("Retain"))
			})

			It("overrides the PVC list", func() {
				storageClass := "my-storage-class"
				builder.Instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						VolumeClaimTemplates: []rabbitmqv1beta1.PersistentVolumeClaim{
							{
								Name:      "pert-1",
								Namespace: instance.Namespace,
								Spec: corev1.PersistentVolumeClaimSpec{
									Resources: corev1.VolumeResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceStorage: *instance.Spec.Persistence.Storage,
										},
									},
									StorageClassName: &storageClass,
								},
							},
							{
								Name:      "pert-2",
								Namespace: instance.Namespace,
								Spec: corev1.PersistentVolumeClaimSpec{
									Resources: corev1.VolumeResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceStorage: *instance.Spec.Persistence.Storage,
										},
									},
									StorageClassName: &storageClass,
								},
							},
						},
					},
				}
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				Expect(statefulSet.Spec.VolumeClaimTemplates).To(ConsistOf(
					corev1.PersistentVolumeClaim{
						Name:      "pert-1",
						Namespace: "foo-namespace",
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion:         "rabbitmq.com/v1beta1",
								Kind:               "RabbitmqCluster",
								Name:               instance.Name,
								UID:                "",
								Controller:         new(true),
								BlockOwnerDeletion: new(false),
							},
						},
						Spec: corev1.PersistentVolumeClaimSpec{
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceStorage: *instance.Spec.Persistence.Storage,
								},
							},
							StorageClassName: &storageClass,
						},
					},
					corev1.PersistentVolumeClaim{
						Name:      "pert-2",
						Namespace: "foo-namespace",
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion:         "rabbitmq.com/v1beta1",
								Kind:               "RabbitmqCluster",
								Name:               instance.Name,
								UID:                "",
								Controller:         new(true),
								BlockOwnerDeletion: new(false),
							},
						},
						Spec: corev1.PersistentVolumeClaimSpec{
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceStorage: *instance.Spec.Persistence.Storage,
								},
							},
							StorageClassName: &storageClass,
						},
					},
				))
			})

			It("successfully overrides PVC list even when namespace not specified", func() {
				storageClass := "my-storage-class"
				builder.Instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						VolumeClaimTemplates: []rabbitmqv1beta1.PersistentVolumeClaim{
							{
								Name: "pert-1",
								Spec: corev1.PersistentVolumeClaimSpec{
									Resources: corev1.VolumeResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceStorage: *instance.Spec.Persistence.Storage,
										},
									},
									StorageClassName: &storageClass,
								},
							},
							{
								Name: "pert-2",
								Spec: corev1.PersistentVolumeClaimSpec{
									Resources: corev1.VolumeResourceRequirements{
										Requests: corev1.ResourceList{
											corev1.ResourceStorage: *instance.Spec.Persistence.Storage,
										},
									},
									StorageClassName: &storageClass,
								},
							},
						},
					},
				}
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				Expect(statefulSet.Spec.VolumeClaimTemplates).To(ConsistOf(
					corev1.PersistentVolumeClaim{
						Name:      "pert-1",
						Namespace: "foo-namespace",
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion:         "rabbitmq.com/v1beta1",
								Kind:               "RabbitmqCluster",
								Name:               instance.Name,
								UID:                "",
								Controller:         new(true),
								BlockOwnerDeletion: new(false),
							},
						},
						Spec: corev1.PersistentVolumeClaimSpec{
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceStorage: *instance.Spec.Persistence.Storage,
								},
							},
							StorageClassName: &storageClass,
						},
					},
					corev1.PersistentVolumeClaim{
						Name:      "pert-2",
						Namespace: "foo-namespace",
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion:         "rabbitmq.com/v1beta1",
								Kind:               "RabbitmqCluster",
								Name:               instance.Name,
								UID:                "",
								Controller:         new(true),
								BlockOwnerDeletion: new(false),
							},
						},
						Spec: corev1.PersistentVolumeClaimSpec{
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceStorage: *instance.Spec.Persistence.Storage,
								},
							},
							StorageClassName: &storageClass,
						},
					},
				))
			})

			Context("PodTemplateSpec", func() {
				It("Overrides PodTemplateSpec objectMeta", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								EmbeddedObjectMeta: &rabbitmqv1beta1.EmbeddedObjectMeta{
									Name: "my-name",
									Labels: map[string]string{
										"my-label": "my-label",
									},
									Annotations: map[string]string{
										"my-key": "my-value",
									},
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					Expect(statefulSet.Spec.Template.ObjectMeta.Name).To(Equal("my-name"))
					Expect(statefulSet.Spec.Template.ObjectMeta.Labels).To(Equal(map[string]string{
						"my-label":                    "my-label",
						"app.kubernetes.io/component": "rabbitmq",
						"app.kubernetes.io/part-of":   "rabbitmq",
						"app.kubernetes.io/name":      "foo",
					}))
					Expect(statefulSet.Spec.Template.ObjectMeta.Annotations).To(Equal(map[string]string{
						"my-key": "my-value",
					}))
				})

				It("Overrides PodSpec", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									TopologySpreadConstraints: []corev1.TopologySpreadConstraint{
										{
											MaxSkew:           1,
											TopologyKey:       "my-topology",
											WhenUnsatisfiable: corev1.DoNotSchedule,
											LabelSelector: &metav1.LabelSelector{
												MatchLabels: map[string]string{
													"key": "value",
												},
											},
										},
									},
									Containers: []corev1.Container{
										{
											Name: "rabbitmq",
											Env: []corev1.EnvVar{
												{
													Name:  "test1",
													Value: "test1",
												},
											},
											VolumeMounts: []corev1.VolumeMount{
												{
													Name:      "test",
													MountPath: "test-path",
												},
											},
										},
										{
											Name:  "new-container-0",
											Image: "my-image-0",
										},
										{
											Name:  "new-container-1",
											Image: "my-image-1",
										},
									},
								},
							},
						},
					}

					builder = &resource.RabbitmqResourceBuilder{
						Instance: &instance,
						Scheme:   scheme,
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					Expect(statefulSet.Spec.Template.Spec.TopologySpreadConstraints).To(ConsistOf(
						corev1.TopologySpreadConstraint{
							MaxSkew:           1,
							TopologyKey:       "my-topology",
							WhenUnsatisfiable: corev1.DoNotSchedule,
							LabelSelector: &metav1.LabelSelector{
								MatchLabels: map[string]string{
									"key": "value",
								},
							},
						},
						corev1.TopologySpreadConstraint{
							MaxSkew:           1,
							TopologyKey:       "topology.kubernetes.io/zone",
							WhenUnsatisfiable: corev1.ScheduleAnyway,
							LabelSelector: &metav1.LabelSelector{
								MatchLabels: map[string]string{
									"app.kubernetes.io/name": instance.Name,
								},
							},
						},
					))

					Expect(extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq").Env).To(
						ConsistOf([]corev1.EnvVar{
							{
								Name:  "test1",
								Value: "test1",
							},
							{
								Name: "MY_POD_NAME",
								ValueFrom: &corev1.EnvVarSource{
									FieldRef: &corev1.ObjectFieldSelector{
										FieldPath:  "metadata.name",
										APIVersion: "v1",
									},
								},
							},
							{
								Name: "MY_POD_NAMESPACE",
								ValueFrom: &corev1.EnvVarSource{
									FieldRef: &corev1.ObjectFieldSelector{
										FieldPath:  "metadata.namespace",
										APIVersion: "v1",
									},
								},
							},
							{
								Name:  "K8S_SERVICE_NAME",
								Value: instance.ChildResourceName("nodes"),
							},
							{
								Name:  "RABBITMQ_USE_LONGNAME",
								Value: "true",
							},
							{
								Name:  "RABBITMQ_ENABLED_PLUGINS_FILE",
								Value: "/operator/enabled_plugins",
							},
							{
								Name:  "RABBITMQ_NODENAME",
								Value: "rabbit@$(MY_POD_NAME).$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
							},
							{
								Name:  "K8S_HOSTNAME_SUFFIX",
								Value: ".$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
							}}))
					Expect(extractContainer(statefulSet.Spec.Template.Spec.Containers, "new-container-0")).To(Equal(
						corev1.Container{Name: "new-container-0", Image: "my-image-0"}))
					Expect(extractContainer(statefulSet.Spec.Template.Spec.Containers, "new-container-1")).To(Equal(
						corev1.Container{Name: "new-container-1", Image: "my-image-1"}))
					Expect(extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq").VolumeMounts).To(
						ConsistOf([]corev1.VolumeMount{
							{
								Name:      "test",
								MountPath: "test-path",
							},
							{
								Name:      "persistence",
								MountPath: "/var/lib/rabbitmq/mnesia/",
							},
							{
								Name:      "rabbitmq-confd",
								MountPath: "/etc/rabbitmq/conf.d/10-operatorDefaults.conf",
								SubPath:   "operatorDefaults.conf",
							},
							{
								Name:      "rabbitmq-confd",
								MountPath: "/etc/rabbitmq/conf.d/11-default_user.conf",
								SubPath:   "default_user.conf",
							},
							{
								Name:      "rabbitmq-confd",
								MountPath: "/etc/rabbitmq/conf.d/90-userDefinedConfiguration.conf",
								SubPath:   "userDefinedConfiguration.conf",
							},
							{
								Name:      "rabbitmq-erlang-cookie",
								MountPath: "/var/lib/rabbitmq/",
							},
							{
								Name:      "pod-info",
								MountPath: "/etc/pod-info/",
							},
							{
								Name:      "rabbitmq-plugins",
								MountPath: "/operator",
							},
						}))
				})
				It("can reset securityContext to default", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									SecurityContext: &corev1.PodSecurityContext{},
									InitContainers: []corev1.Container{
										{
											Name:            "setup-container",
											SecurityContext: &corev1.SecurityContext{},
										},
									},
									Containers: []corev1.Container{
										{
											Name:            "rabbitmq",
											SecurityContext: &corev1.SecurityContext{},
										},
									},
								},
							},
						},
					}

					builder = &resource.RabbitmqResourceBuilder{
						Instance: &instance,
						Scheme:   scheme,
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					Expect(statefulSet.Spec.Template.Spec.SecurityContext).To(BeNil())
					Expect(statefulSet.Spec.Template.Spec.InitContainers[0].SecurityContext).To(BeNil())
					Expect(statefulSet.Spec.Template.Spec.Containers[0].SecurityContext).To(BeNil())

				})

				Context("RabbitMQ overrides with sidecars", func() {
					var podSpecOverride *corev1.PodSpec

					BeforeEach(func() {
						podSpecOverride = &corev1.PodSpec{}
						instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
							Spec: &rabbitmqv1beta1.StatefulSetSpec{
								Template: &rabbitmqv1beta1.PodTemplateSpec{Spec: podSpecOverride},
							},
						}
					})

					DescribeTable("replaces only RabbitMQ probes regardless of container order", func(names []string) {
						rabbitmq := corev1.Container{
							Name: "rabbitmq",
							ReadinessProbe: &corev1.Probe{
								Exec: &corev1.ExecAction{Command: []string{"custom-readiness-probe"}},
							},
							LivenessProbe: &corev1.Probe{
								Exec: &corev1.ExecAction{Command: []string{"custom-liveness-probe"}},
							},
							StartupProbe: &corev1.Probe{
								Exec: &corev1.ExecAction{Command: []string{"custom-startup-probe"}},
							},
						}
						sidecar := corev1.Container{
							Image: "sidecar:latest",
							ReadinessProbe: &corev1.Probe{
								HTTPGet: &corev1.HTTPGetAction{Path: "/ready", Port: intstr.FromInt(8080)},
							},
							LivenessProbe: &corev1.Probe{
								HTTPGet: &corev1.HTTPGetAction{Path: "/live", Port: intstr.FromInt(8080)},
							},
							StartupProbe: &corev1.Probe{
								HTTPGet: &corev1.HTTPGetAction{Path: "/started", Port: intstr.FromInt(8080)},
							},
						}
						for _, name := range names {
							container := *sidecar.DeepCopy()
							container.Name = name
							if name == "rabbitmq" {
								container = rabbitmq
							}
							podSpecOverride.Containers = append(podSpecOverride.Containers, container)
						}

						Expect(stsBuilder.Update(statefulSet)).To(Succeed())
						containers := statefulSet.Spec.Template.Spec.Containers
						Expect(containers).To(HaveLen(len(names)))
						for i, name := range names {
							Expect(containers[i].Name).To(Equal(name))
						}
						actualRabbitmq := extractContainer(containers, "rabbitmq")
						Expect(actualRabbitmq.ReadinessProbe).To(Equal(rabbitmq.ReadinessProbe))
						Expect(actualRabbitmq.LivenessProbe).To(Equal(rabbitmq.LivenessProbe))
						Expect(actualRabbitmq.StartupProbe).To(Equal(rabbitmq.StartupProbe))
						for _, name := range names {
							if name != "rabbitmq" {
								sidecar.Name = name
								Expect(extractContainer(containers, name)).To(Equal(sidecar))
							}
						}
					},
						Entry("RabbitMQ first", []string{"rabbitmq", "sidecar"}),
						Entry("sidecar first", []string{"sidecar", "rabbitmq"}),
						Entry("RabbitMQ between sidecars", []string{"sidecar-1", "rabbitmq", "sidecar-2"}),
					)

					It("orders RabbitMQ environment dependencies without changing sidecar environment", func() {
						sidecar := corev1.Container{
							Name: "sidecar", Image: "sidecar:latest",
							Env: []corev1.EnvVar{
								{Name: "SIDECAR_CONFIG", Value: "value"},
								{Name: "MY_POD_NAME", Value: "sidecar-pod"},
								{Name: "MY_POD_NAMESPACE", Value: "sidecar-namespace"},
								{Name: "K8S_SERVICE_NAME", Value: "sidecar-service"},
							},
						}
						dependent := corev1.EnvVar{Name: "CUSTOM_NODENAME", Value: "$(MY_POD_NAME).$(MY_POD_NAMESPACE).$(K8S_SERVICE_NAME)"}
						podSpecOverride.Containers = []corev1.Container{
							sidecar,
							{Name: "rabbitmq", Env: []corev1.EnvVar{dependent}},
						}

						Expect(stsBuilder.Update(statefulSet)).To(Succeed())
						containers := statefulSet.Spec.Template.Spec.Containers
						env := extractContainer(containers, "rabbitmq").Env
						Expect(len(env)).To(BeNumerically(">=", 4))
						Expect(env[:3]).To(HaveExactElements(
							HaveField("Name", "MY_POD_NAME"),
							HaveField("Name", "MY_POD_NAMESPACE"),
							HaveField("Name", "K8S_SERVICE_NAME"),
						))
						Expect(env[3:]).To(ContainElement(dependent))
						Expect(extractContainer(containers, "sidecar")).To(Equal(sidecar))
					})

					It("orders RabbitMQ mounts without changing sidecar mounts", func() {
						sidecar := corev1.Container{
							Name: "sidecar", Image: "sidecar:latest",
							VolumeMounts: []corev1.VolumeMount{
								{Name: "persistence", MountPath: "/sidecar/data"},
								{Name: "rabbitmq-erlang-cookie", MountPath: "/sidecar/cookie"},
							},
						}
						customMount := corev1.VolumeMount{Name: "rabbitmq-confd", MountPath: "/etc/rabbitmq/conf.d/custom.conf", SubPath: "custom.conf"}
						podSpecOverride.Containers = []corev1.Container{
							sidecar,
							{Name: "rabbitmq", VolumeMounts: []corev1.VolumeMount{customMount}},
						}

						Expect(stsBuilder.Update(statefulSet)).To(Succeed())
						containers := statefulSet.Spec.Template.Spec.Containers
						mounts := extractContainer(containers, "rabbitmq").VolumeMounts
						Expect(mounts).To(ContainElement(customMount))
						Expect(mounts[:2]).To(Equal([]corev1.VolumeMount{
							{Name: "rabbitmq-erlang-cookie", MountPath: "/var/lib/rabbitmq/"},
							{Name: "persistence", MountPath: "/var/lib/rabbitmq/mnesia/"},
						}))
						Expect(extractContainer(containers, "sidecar")).To(Equal(sidecar))
					})
				})

				It("can replace the default readinessProbe", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									Containers: []corev1.Container{
										{
											Name: "rabbitmq",
											ReadinessProbe: &corev1.Probe{
												Exec: &corev1.ExecAction{
													Command: []string{"custom-readiness-probe", "arg1"},
												},
											},
										},
									},
								},
							},
						},
					}

					builder = &resource.RabbitmqResourceBuilder{
						Instance: &instance,
						Scheme:   scheme,
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					Expect(statefulSet.Spec.Template.Spec.Containers[0].ReadinessProbe.ProbeHandler).To(Equal(
						corev1.ProbeHandler{
							Exec: &corev1.ExecAction{
								Command: []string{"custom-readiness-probe", "arg1"},
							},
						},
					))
				})

				It("can add/replace a LivenessProbe", func() {
					// note: we currently don't have a default LivenessProbe
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									Containers: []corev1.Container{
										{
											Name: "rabbitmq",
											LivenessProbe: &corev1.Probe{
												Exec: &corev1.ExecAction{
													Command: []string{"custom-liveness-probe", "arg1"},
												},
											},
										},
									},
								},
							},
						},
					}

					builder = &resource.RabbitmqResourceBuilder{
						Instance: &instance,
						Scheme:   scheme,
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					Expect(statefulSet.Spec.Template.Spec.Containers[0].LivenessProbe.ProbeHandler).To(Equal(
						corev1.ProbeHandler{
							Exec: &corev1.ExecAction{
								Command: []string{"custom-liveness-probe", "arg1"},
							},
						},
					))

				})

				It("can add/replace a StartupProbe", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									Containers: []corev1.Container{
										{
											Name: "rabbitmq",
											StartupProbe: &corev1.Probe{
												Exec: &corev1.ExecAction{
													Command: []string{"custom-startup-probe", "arg1"},
												},
											},
										},
									},
								},
							},
						},
					}

					builder = &resource.RabbitmqResourceBuilder{
						Instance: &instance,
						Scheme:   scheme,
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					Expect(statefulSet.Spec.Template.Spec.Containers[0].StartupProbe.ProbeHandler).To(Equal(
						corev1.ProbeHandler{
							Exec: &corev1.ExecAction{
								Command: []string{"custom-startup-probe", "arg1"},
							},
						},
					))

				})

				Context("TopologySpreadConstraints composition", func() {
					BeforeEach(func() {
						instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
							Spec: &rabbitmqv1beta1.StatefulSetSpec{
								Template: &rabbitmqv1beta1.PodTemplateSpec{
									Spec: &corev1.PodSpec{},
								},
							},
						}
						builder = &resource.RabbitmqResourceBuilder{
							Instance: &instance,
							Scheme:   scheme,
						}
					})
					When("Default TopologySpreadConstraints", func() {
						It("uses the default", func() {
							stsBuilder := builder.StatefulSet()
							Expect(stsBuilder.Update(statefulSet)).To(Succeed())
							Expect(statefulSet.Spec.Template.Spec.TopologySpreadConstraints).To(ConsistOf(
								corev1.TopologySpreadConstraint{
									MaxSkew:           1,
									TopologyKey:       "topology.kubernetes.io/zone",
									WhenUnsatisfiable: corev1.ScheduleAnyway,
									LabelSelector: &metav1.LabelSelector{
										MatchLabels: map[string]string{
											"app.kubernetes.io/name": instance.Name,
										},
									},
								},
							))
						})
					})
					When("Disable Default TopologySpreadConstraints", func() {
						It("does not have any constraint", func() {
							instance.Annotations = map[string]string{rabbitmqv1beta1.DisableDefaultTopologySpreadAnnotation: "true"}
							stsBuilder := builder.StatefulSet()
							Expect(stsBuilder.Update(statefulSet)).To(Succeed())
							Expect(statefulSet.Spec.Template.Spec.TopologySpreadConstraints).To(BeEmpty())
						})
					})
					When("Disable Default TopologySpreadConstraints and override has a value", func() {
						It("overrides the default", func() {
							instance.Annotations = map[string]string{rabbitmqv1beta1.DisableDefaultTopologySpreadAnnotation: "true"}
							instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
								Spec: &rabbitmqv1beta1.StatefulSetSpec{
									Template: &rabbitmqv1beta1.PodTemplateSpec{
										Spec: &corev1.PodSpec{
											TopologySpreadConstraints: []corev1.TopologySpreadConstraint{
												{
													MaxSkew:           1,
													TopologyKey:       "my-topology",
													WhenUnsatisfiable: corev1.DoNotSchedule,
													LabelSelector: &metav1.LabelSelector{
														MatchLabels: map[string]string{
															"key": "value",
														},
													},
												},
											},
										},
									},
								},
							}
							stsBuilder := builder.StatefulSet()
							Expect(stsBuilder.Update(statefulSet)).To(Succeed())
							Expect(statefulSet.Spec.Template.Spec.TopologySpreadConstraints).To(ConsistOf(
								corev1.TopologySpreadConstraint{
									MaxSkew:           1,
									TopologyKey:       "my-topology",
									WhenUnsatisfiable: corev1.DoNotSchedule,
									LabelSelector: &metav1.LabelSelector{
										MatchLabels: map[string]string{
											"key": "value",
										},
									},
								},
							))
						})
					})
				})

				Context("Rabbitmq Container volume mounts", func() {
					It("Overrides the volume mounts list while making sure that '/var/lib/rabbitmq/' mounts before '/var/lib/rabbitmq/mnesia/' ", func() {
						instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
							Spec: &rabbitmqv1beta1.StatefulSetSpec{
								Template: &rabbitmqv1beta1.PodTemplateSpec{
									Spec: &corev1.PodSpec{
										Containers: []corev1.Container{
											{
												Name: "rabbitmq",
												VolumeMounts: []corev1.VolumeMount{
													{
														Name:      "test",
														MountPath: "test",
													},
												},
											},
										},
									},
								},
							},
						}

						builder = &resource.RabbitmqResourceBuilder{
							Instance: &instance,
							Scheme:   scheme,
						}
						stsBuilder := builder.StatefulSet()
						Expect(stsBuilder.Update(statefulSet)).To(Succeed())
						expectedVolumeMounts := []corev1.VolumeMount{
							{Name: "persistence", MountPath: "/var/lib/rabbitmq/mnesia/"},
							{Name: "rabbitmq-erlang-cookie", MountPath: "/var/lib/rabbitmq/"},
							{Name: "pod-info", MountPath: "/etc/pod-info/"},
							{Name: "rabbitmq-confd", MountPath: "/etc/rabbitmq/conf.d/10-operatorDefaults.conf", SubPath: "operatorDefaults.conf"},
							{Name: "rabbitmq-confd", MountPath: "/etc/rabbitmq/conf.d/11-default_user.conf", SubPath: "default_user.conf"},
							{Name: "rabbitmq-confd", MountPath: "/etc/rabbitmq/conf.d/90-userDefinedConfiguration.conf", SubPath: "userDefinedConfiguration.conf"},
							{Name: "rabbitmq-plugins", MountPath: "/operator"},
							{Name: "test", MountPath: "test"},
						}

						container := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
						Expect(container.VolumeMounts).To(ConsistOf(expectedVolumeMounts))
						Expect(container.VolumeMounts[0]).To(Equal(corev1.VolumeMount{
							Name:      "rabbitmq-erlang-cookie",
							MountPath: "/var/lib/rabbitmq/",
						}))
						Expect(container.VolumeMounts[1]).To(Equal(corev1.VolumeMount{
							Name:      "persistence",
							MountPath: "/var/lib/rabbitmq/mnesia/",
						}))
					})
				})

				Context("Rabbitmq Container EnvVar", func() {
					It("Overrides the envVar list while making sure that 'MY_POD_NAME', 'MY_POD_NAMESPACE' and 'K8S_SERVICE_NAME' are always defined first", func() {
						instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
							Spec: &rabbitmqv1beta1.StatefulSetSpec{
								Template: &rabbitmqv1beta1.PodTemplateSpec{
									Spec: &corev1.PodSpec{
										Containers: []corev1.Container{
											{
												Name: "rabbitmq",
												Env: []corev1.EnvVar{
													{
														Name:  "test1",
														Value: "test1",
													},
													{
														Name:  "RABBITMQ_USE_LONGNAME",
														Value: "false",
													},
													{
														Name:  "RABBITMQ_STREAM_ADVERTISED_HOST",
														Value: "$(MY_POD_NAME).$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
													},
												},
											},
										},
									},
								},
							},
						}

						builder = &resource.RabbitmqResourceBuilder{
							Instance: &instance,
							Scheme:   scheme,
						}
						stsBuilder := builder.StatefulSet()
						Expect(stsBuilder.Update(statefulSet)).To(Succeed())
						Expect(extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq").Env[0]).To(Equal(
							corev1.EnvVar{
								Name: "MY_POD_NAME",
								ValueFrom: &corev1.EnvVarSource{
									FieldRef: &corev1.ObjectFieldSelector{
										FieldPath:  "metadata.name",
										APIVersion: "v1",
									},
								},
							}))
						Expect(extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq").Env[1]).To(Equal(
							corev1.EnvVar{
								Name: "MY_POD_NAMESPACE",
								ValueFrom: &corev1.EnvVarSource{
									FieldRef: &corev1.ObjectFieldSelector{
										FieldPath:  "metadata.namespace",
										APIVersion: "v1",
									},
								},
							}))
						Expect(extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq").Env[2]).To(Equal(
							corev1.EnvVar{
								Name:  "K8S_SERVICE_NAME",
								Value: "foo-nodes",
							}))
						Expect(extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq").Env).To(ConsistOf([]corev1.EnvVar{
							{
								Name: "MY_POD_NAME",
								ValueFrom: &corev1.EnvVarSource{
									FieldRef: &corev1.ObjectFieldSelector{
										FieldPath:  "metadata.name",
										APIVersion: "v1",
									},
								},
							},
							{
								Name: "MY_POD_NAMESPACE",
								ValueFrom: &corev1.EnvVarSource{
									FieldRef: &corev1.ObjectFieldSelector{
										FieldPath:  "metadata.namespace",
										APIVersion: "v1",
									},
								},
							},
							{
								Name:  "test1",
								Value: "test1",
							},
							{
								Name:  "K8S_SERVICE_NAME",
								Value: instance.ChildResourceName("nodes"),
							},
							{
								Name:  "RABBITMQ_USE_LONGNAME",
								Value: "false",
							},
							{
								Name:  "RABBITMQ_ENABLED_PLUGINS_FILE",
								Value: "/operator/enabled_plugins",
							},
							{
								Name:  "RABBITMQ_NODENAME",
								Value: "rabbit@$(MY_POD_NAME).$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
							},
							{
								Name:  "K8S_HOSTNAME_SUFFIX",
								Value: ".$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
							},
							{
								Name:  "RABBITMQ_STREAM_ADVERTISED_HOST",
								Value: "$(MY_POD_NAME).$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
							}}))
					})
				})
			})

			It("ensures override takes precedence when same property is set both at the top level and at the override level", func() {
				instance.Spec.Image = "should-be-replaced-image"
				instance.Spec.Replicas = new(int32(2))

				instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
					Spec: &rabbitmqv1beta1.StatefulSetSpec{
						Replicas: new(int32(4)),
						Template: &rabbitmqv1beta1.PodTemplateSpec{
							Spec: &corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name:  "rabbitmq",
										Image: "override-image",
									},
								},
							},
						},
					},
				}

				builder = &resource.RabbitmqResourceBuilder{
					Instance: &instance,
					Scheme:   scheme,
				}
				stsBuilder := builder.StatefulSet()
				Expect(stsBuilder.Update(statefulSet)).To(Succeed())

				Expect(*statefulSet.Spec.Replicas).To(Equal(int32(4)))
				Expect(extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq").Image).To(Equal("override-image"))
			})
		})

		Context("override security sanitization", func() {
			When("hostPID, hostNetwork, or hostIPC are added to the override spec", func() {
				It("strips hostPID, hostNetwork, hostIPC from the override before patching", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									HostPID:     true,
									HostNetwork: true,
									HostIPC:     true,
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					Expect(statefulSet.Spec.Template.Spec.HostPID).To(BeFalse())
					Expect(statefulSet.Spec.Template.Spec.HostNetwork).To(BeFalse())
					Expect(statefulSet.Spec.Template.Spec.HostIPC).To(BeFalse())
				})
			})

			When("a different serviceAccount is used in the override", func() {
				It("restores the operator-assigned serviceAccountName", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									ServiceAccountName: "attacker-sa",
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					Expect(statefulSet.Spec.Template.Spec.ServiceAccountName).To(Equal(instance.ChildResourceName("server")))
				})

			})

			When("overrides do not set a pod spec", func() {
				It("preserves operator serviceAccountName when no pod spec override is set", func() {
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					Expect(statefulSet.Spec.Template.Spec.ServiceAccountName).To(Equal(instance.ChildResourceName("server")))
				})
			})

			When("hostPath volumes are added in the override", func() {
				It("removes hostPath volumes from the override", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									Volumes: []corev1.Volume{
										{
											Name:     "host-root",
											HostPath: &corev1.HostPathVolumeSource{Path: "/"},
										},
									},
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					for _, v := range statefulSet.Spec.Template.Spec.Volumes {
						Expect(v.HostPath).To(BeNil(), "no hostPath volume should survive sanitization")
					}
				})
			})

			When("overrides set privilege escalation", func() {
				It("forces privileged=false", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									Containers: []corev1.Container{
										{
											Name: "rabbitmq",
											SecurityContext: &corev1.SecurityContext{
												Privileged: new(true),
											},
										},
									},
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					rmq := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(rmq.SecurityContext).NotTo(BeNil())
					Expect(rmq.SecurityContext.Privileged).To(PointTo(BeFalse()))
				})

				It("sets allowPrivilegeEscalation=false for initContainer", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									InitContainers: []corev1.Container{
										{
											Name: "setup",
											SecurityContext: &corev1.SecurityContext{
												AllowPrivilegeEscalation: new(true),
											},
										},
									},
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					init := extractContainer(statefulSet.Spec.Template.Spec.InitContainers, "setup")
					Expect(init.SecurityContext).NotTo(BeNil())
					Expect(init.SecurityContext.AllowPrivilegeEscalation).To(PointTo(BeFalse()))
				})
			})

			When("override sets runAsUser=0", func() {
				It("does not let the container run as root", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									Containers: []corev1.Container{
										{
											Name: "rabbitmq",
											SecurityContext: &corev1.SecurityContext{
												RunAsUser:    new(int64(0)),
												RunAsNonRoot: new(false),
											},
										},
									},
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					rmq := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(rmq.SecurityContext.RunAsUser).NotTo(PointTo(BeNumerically("==", 0)),
						"override does not let a CR author force the container to run as root")
				})
			})

			When("override unsets readOnlyRootFilesystem", func() {
				It("sets readOnlyRootFilesystem=true for initContainer", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									InitContainers: []corev1.Container{
										{
											Name: "setup",
											SecurityContext: &corev1.SecurityContext{
												ReadOnlyRootFilesystem: new(false),
											},
										},
									},
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					init := extractContainer(statefulSet.Spec.Template.Spec.InitContainers, "setup")
					Expect(init.SecurityContext).NotTo(BeNil())
					Expect(init.SecurityContext.ReadOnlyRootFilesystem).To(PointTo(BeTrue()))
				})

				It("sets readOnlyRootFilesystem=true for container", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									Containers: []corev1.Container{
										{
											Name: "setup",
											SecurityContext: &corev1.SecurityContext{
												ReadOnlyRootFilesystem: new(false),
											},
										},
									},
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())
					containers := extractContainer(statefulSet.Spec.Template.Spec.Containers, "setup")
					Expect(containers.SecurityContext).NotTo(BeNil())
					Expect(containers.SecurityContext.ReadOnlyRootFilesystem).To(PointTo(BeTrue()))
				})
			})

			When("override adds capabilities", func() {
				It("does not add those capabilities", func() {
					instance.Spec.Override.StatefulSet = &rabbitmqv1beta1.StatefulSet{
						Spec: &rabbitmqv1beta1.StatefulSetSpec{
							Template: &rabbitmqv1beta1.PodTemplateSpec{
								Spec: &corev1.PodSpec{
									Containers: []corev1.Container{
										{
											Name: "rabbitmq",
											SecurityContext: &corev1.SecurityContext{
												Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"SYS_ADMIN"}},
											},
										},
									},
								},
							},
						},
					}
					stsBuilder := builder.StatefulSet()
					Expect(stsBuilder.Update(statefulSet)).To(Succeed())

					rmq := extractContainer(statefulSet.Spec.Template.Spec.Containers, "rabbitmq")
					Expect(rmq.SecurityContext.Capabilities.Add).To(BeEmpty(),
						"override does not let a CR author add SYS_ADMIN to the container's capability set")
				})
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
func extractVolume(volumes []corev1.Volume, name string) corev1.Volume {
	for _, volume := range volumes {
		if volume.Name == name {
			return volume
		}
	}
	return corev1.Volume{}
}
func extractProjectedSecret(volume corev1.Volume, secretName string) corev1.VolumeProjection {
	for _, volumeProjection := range volume.Projected.Sources {
		if volumeProjection.Secret != nil && volumeProjection.Secret.Name == secretName {
			return volumeProjection
		}
	}
	return corev1.VolumeProjection{}
}
func generateRabbitmqCluster() rabbitmqv1beta1.RabbitmqCluster {
	storage := k8sresource.MustParse("10Gi")
	return rabbitmqv1beta1.RabbitmqCluster{
		Name:      "foo",
		Namespace: "foo-namespace",
		Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
			Replicas:                      new(int32(1)),
			Image:                         "rabbitmq-image-from-cr",
			ImagePullSecrets:              []corev1.LocalObjectReference{{Name: "my-super-secret"}},
			TerminationGracePeriodSeconds: new(int64(604800)),
			DelayStartSeconds:             new(int32(30)),
			Service: rabbitmqv1beta1.RabbitmqClusterServiceSpec{
				Type:        "this-is-a-service",
				Annotations: map[string]string{},
			},
			Persistence: rabbitmqv1beta1.RabbitmqClusterPersistenceSpec{
				StorageClassName: nil,
				Storage:          &storage,
			},
			Resources: &corev1.ResourceRequirements{
				Limits: map[corev1.ResourceName]k8sresource.Quantity{
					"cpu":    k8sresource.MustParse("16"),
					"memory": k8sresource.MustParse("16Gi"),
				},
				Requests: map[corev1.ResourceName]k8sresource.Quantity{
					"cpu":    k8sresource.MustParse("15"),
					"memory": k8sresource.MustParse("15Gi"),
				},
			},
			Affinity: &corev1.Affinity{
				NodeAffinity: &corev1.NodeAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
						NodeSelectorTerms: []corev1.NodeSelectorTerm{
							{
								MatchExpressions: []corev1.NodeSelectorRequirement{
									{
										Key:      "somekey",
										Operator: "Equal",
										Values:   []string{"this-value"},
									},
								},
								MatchFields: nil,
							},
						},
					},
				},
			},
			Tolerations: []corev1.Toleration{
				{
					Key:      "mykey",
					Operator: "NotEqual",
					Value:    "myvalue",
					Effect:   "NoSchedule",
				},
			},
		},
	}
}
