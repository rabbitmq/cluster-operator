/*
RabbitMQ Cluster Operator

Copyright 2020-2022 VMware, Inc. All Rights Reserved.
Copyright 2022-2026 Broadcom. All Rights Reserved.

This product is licensed to you under the Mozilla Public license,
Version 2.0 (the "License").  You may not use this product except in
compliance with the Mozilla Public License.

This product may include a number of subcomponents with separate
copyright notices and license terms. Your use of these subcomponents
is subject to the terms and conditions of the subcomponent's license,
as noted in the LICENSE file.
*/

package v1beta1

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rabbitmqcomv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
)

var _ = Describe("RabbitmqCluster Webhook", func() {
	var (
		obj       *rabbitmqcomv1beta1.RabbitmqCluster
		defaulter RabbitmqClusterCustomDefaulter
	)

	BeforeEach(func() {
		obj = &rabbitmqcomv1beta1.RabbitmqCluster{
			Name: "test-cluster", Namespace: "default",
		}
		defaulter = RabbitmqClusterCustomDefaulter{
			DefaultRabbitmqImage:    "rabbitmq:default",
			DefaultImagePullSecrets: "secret-1,secret-2",
			DefaultUserUpdaterImage: "credential-updater:default",
		}
	})

	Context("image defaulting", func() {
		It("sets the default image when spec.image is empty", func() {
			Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
			Expect(obj.Spec.Image).To(Equal("rabbitmq:default"))
		})

		It("does not override an image the user has already set", func() {
			obj.Spec.Image = "rabbitmq:custom"
			Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
			Expect(obj.Spec.Image).To(Equal("rabbitmq:custom"))
		})
	})

	Context("imagePullSecrets defaulting", func() {
		It("sets imagePullSecrets from the comma-separated default when spec.imagePullSecrets is nil", func() {
			Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
			Expect(obj.Spec.ImagePullSecrets).To(ConsistOf(
				corev1.LocalObjectReference{Name: "secret-1"},
				corev1.LocalObjectReference{Name: "secret-2"},
			))
		})

		It("does not override imagePullSecrets the user has already set", func() {
			obj.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "user-secret"}}
			Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
			Expect(obj.Spec.ImagePullSecrets).To(ConsistOf(corev1.LocalObjectReference{Name: "user-secret"}))
		})

		It("does not set imagePullSecrets when DefaultImagePullSecrets is empty", func() {
			defaulter.DefaultImagePullSecrets = ""
			Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
			Expect(obj.Spec.ImagePullSecrets).To(BeNil())
		})

		It("ignores empty entries in the comma-separated list", func() {
			defaulter.DefaultImagePullSecrets = "secret-1,,secret-2"
			Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
			Expect(obj.Spec.ImagePullSecrets).To(ConsistOf(
				corev1.LocalObjectReference{Name: "secret-1"},
				corev1.LocalObjectReference{Name: "secret-2"},
			))
		})
	})

	Context("default user updater image defaulting", func() {
		It("sets the default user updater image when vault is enabled and the field is nil", func() {
			obj.Spec.SecretBackend.Vault = &rabbitmqcomv1beta1.VaultSpec{DefaultUserPath: "some-path"}
			Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
			Expect(obj.Spec.SecretBackend.Vault.DefaultUserUpdaterImage).To(PointTo(Equal("credential-updater:default")))
		})

		It("does not override a user updater image the user has already set", func() {
			custom := "credential-updater:custom"
			obj.Spec.SecretBackend.Vault = &rabbitmqcomv1beta1.VaultSpec{
				DefaultUserPath:         "some-path",
				DefaultUserUpdaterImage: &custom,
			}
			Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
			Expect(obj.Spec.SecretBackend.Vault.DefaultUserUpdaterImage).To(PointTo(Equal("credential-updater:custom")))
		})

		It("does not set the user updater image when vault is not enabled", func() {
			Expect(defaulter.Default(context.Background(), obj)).To(Succeed())
			Expect(obj.Spec.SecretBackend.Vault).To(BeNil())
		})
	})

	Context("override validation", func() {
		var validator RabbitmqClusterCustomValidator

		BeforeEach(func() {
			validator = RabbitmqClusterCustomValidator{}
		})

		It("allows a cluster with no override", func() {
			_, err := validator.ValidateCreate(context.Background(), obj)
			Expect(err).NotTo(HaveOccurred())
		})

		It("allows a cluster with a safe pod spec override", func() {
			obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
				Spec: &rabbitmqcomv1beta1.StatefulSetSpec{
					Template: &rabbitmqcomv1beta1.PodTemplateSpec{
						Spec: &corev1.PodSpec{
							Containers: []corev1.Container{
								{Name: "rabbitmq", Image: "rabbitmq:custom"},
							},
						},
					},
				},
			}
			_, err := validator.ValidateCreate(context.Background(), obj)
			Expect(err).NotTo(HaveOccurred())
		})

		DescribeTableSubtree("rejecting forbidden fields",
			func(podSpec *corev1.PodSpec, expectedFragment string) {
				BeforeEach(func() {
					obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
						Spec: &rabbitmqcomv1beta1.StatefulSetSpec{
							Template: &rabbitmqcomv1beta1.PodTemplateSpec{Spec: podSpec},
						},
					}
				})

				It("rejects forbidden fields in create", func() {
					_, err := validator.ValidateCreate(context.Background(), obj)
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring(expectedFragment))
				})

				It("rejects forbidden fields in update", func() {
					_, err := validator.ValidateUpdate(context.Background(), obj, obj)
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring(expectedFragment))
				})
			},
			Entry("hostPID", &corev1.PodSpec{HostPID: true}, "hostPID"),
			Entry("hostNetwork", &corev1.PodSpec{HostNetwork: true}, "hostNetwork"),
			Entry("hostIPC", &corev1.PodSpec{HostIPC: true}, "hostIPC"),
			Entry("serviceAccountName", &corev1.PodSpec{ServiceAccountName: "other-sa"}, "serviceAccountName"),
			Entry("hostPath volume", &corev1.PodSpec{
				Volumes: []corev1.Volume{
					{Name: "host-vol",
						HostPath: &corev1.HostPathVolumeSource{Path: "/"}},
				},
			}, "hostPath"),
			Entry("privileged container", &corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "evil", SecurityContext: &corev1.SecurityContext{Privileged: new(true)}},
				},
			}, "privileged"),
			Entry("privileged initContainer", &corev1.PodSpec{
				InitContainers: []corev1.Container{
					{Name: "evil-init", SecurityContext: &corev1.SecurityContext{Privileged: new(true)}},
				},
			}, "privileged"),
			Entry("allowPrivilegeEscalation container", &corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "esc", SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: new(true)}},
				},
			}, "allowPrivilegeEscalation"),
			Entry("root runAsUser", &corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "evil-user", SecurityContext: &corev1.SecurityContext{RunAsUser: new(int64(0))}},
				},
			}, "runAsUser"),
			Entry("root runAsUser initContainer", &corev1.PodSpec{
				InitContainers: []corev1.Container{
					{Name: "evil-init-user", SecurityContext: &corev1.SecurityContext{RunAsUser: new(int64(0))}},
				},
			}, "runAsUser"),
			Entry("runAsNonRoot", &corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "evil-runAsRoot", SecurityContext: &corev1.SecurityContext{RunAsNonRoot: new(false)}},
				},
			}, "runAsNonRoot"),
			Entry("init runAsNonRoot", &corev1.PodSpec{
				InitContainers: []corev1.Container{
					{Name: "evil-runAsRoot-init", SecurityContext: &corev1.SecurityContext{RunAsNonRoot: new(false)}},
				},
			}, "runAsNonRoot"),
			Entry("capabilities", &corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "evil-capabilities", SecurityContext: &corev1.SecurityContext{
						Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"SYS_ADMIN"}},
					}},
				},
			}, "capabilities"),
			Entry("init capabilities", &corev1.PodSpec{
				InitContainers: []corev1.Container{
					{Name: "evil-capabilities", SecurityContext: &corev1.SecurityContext{
						Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"SYS_ADMIN"}},
					}},
				},
			}, "capabilities"),
			Entry("readOnlyRootFilesystem", &corev1.PodSpec{
				InitContainers: []corev1.Container{
					{Name: "evil-writeRootFs-init", SecurityContext: &corev1.SecurityContext{ReadOnlyRootFilesystem: new(false)}},
				},
			}, "readOnlyRootFilesystem"),
			Entry("readOnlyRootFilesystem", &corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "evil-writeRootFs-init", SecurityContext: &corev1.SecurityContext{ReadOnlyRootFilesystem: new(false)}},
				},
			}, "readOnlyRootFilesystem"),
		)

		Context("selector override", func() {
			It("allows a selector override that matches the operator's default labels", func() {
				obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
					Spec: &rabbitmqcomv1beta1.StatefulSetSpec{
						Selector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"app.kubernetes.io/name": obj.Name},
						},
					},
				}
				_, err := validator.ValidateCreate(context.Background(), obj)
				Expect(err).NotTo(HaveOccurred())
			})

			It("allows a selector override matched by an added pod template label", func() {
				obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
					Spec: &rabbitmqcomv1beta1.StatefulSetSpec{
						Selector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"my-label": "my-value"},
						},
						Template: &rabbitmqcomv1beta1.PodTemplateSpec{
							EmbeddedObjectMeta: &rabbitmqcomv1beta1.EmbeddedObjectMeta{
								Labels: map[string]string{"my-label": "my-value"},
							},
						},
					},
				}
				_, err := validator.ValidateCreate(context.Background(), obj)
				Expect(err).NotTo(HaveOccurred())
			})

			It("rejects a selector override that doesn't match the pod template labels on create", func() {
				obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
					Spec: &rabbitmqcomv1beta1.StatefulSetSpec{
						Selector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"my-label": "my-value"},
						},
					},
				}
				_, err := validator.ValidateCreate(context.Background(), obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("selector does not match"))
			})

			It("rejects a selector override that doesn't match the pod template labels on update", func() {
				obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
					Spec: &rabbitmqcomv1beta1.StatefulSetSpec{
						Selector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"my-label": "my-value"},
						},
					},
				}
				_, err := validator.ValidateUpdate(context.Background(), obj, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("selector does not match"))
			})

			It("rejects changing the podManagementPolicy override on update", func() {
				oldObj := obj.DeepCopy()
				obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
					Spec: &rabbitmqcomv1beta1.StatefulSetSpec{PodManagementPolicy: appsv1.OrderedReadyPodManagement},
				}
				_, err := validator.ValidateUpdate(context.Background(), oldObj, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("podManagementPolicy is immutable"))
			})

			It("allows an unchanged podManagementPolicy override on update", func() {
				obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
					Spec: &rabbitmqcomv1beta1.StatefulSetSpec{PodManagementPolicy: appsv1.OrderedReadyPodManagement},
				}
				_, err := validator.ValidateUpdate(context.Background(), obj.DeepCopy(), obj)
				Expect(err).NotTo(HaveOccurred())
			})

			It("rejects a pod template label override that breaks the default selector match, even with no explicit selector override", func() {
				obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
					Spec: &rabbitmqcomv1beta1.StatefulSetSpec{
						Template: &rabbitmqcomv1beta1.PodTemplateSpec{
							EmbeddedObjectMeta: &rabbitmqcomv1beta1.EmbeddedObjectMeta{
								Labels: map[string]string{"app.kubernetes.io/name": "renamed"},
							},
						},
					},
				}
				_, err := validator.ValidateCreate(context.Background(), obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("selector does not match"))
			})

			It("allows a pod template label override that doesn't touch the default selector label", func() {
				obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
					Spec: &rabbitmqcomv1beta1.StatefulSetSpec{
						Template: &rabbitmqcomv1beta1.PodTemplateSpec{
							EmbeddedObjectMeta: &rabbitmqcomv1beta1.EmbeddedObjectMeta{
								Labels: map[string]string{"extra": "label"},
							},
						},
					},
				}
				_, err := validator.ValidateCreate(context.Background(), obj)
				Expect(err).NotTo(HaveOccurred())
			})

			It("rejects an explicit empty selector override, since it would match every pod in the namespace", func() {
				obj.Spec.Override.StatefulSet = &rabbitmqcomv1beta1.StatefulSet{
					Spec: &rabbitmqcomv1beta1.StatefulSetSpec{
						Selector: &metav1.LabelSelector{},
					},
				}
				_, err := validator.ValidateCreate(context.Background(), obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("must not be empty"))
			})
		})
	})
})
