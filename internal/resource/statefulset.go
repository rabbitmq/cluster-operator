// RabbitMQ Cluster Operator
//
// Copyright 2020 VMware, Inc. All Rights Reserved.
//
// This product is licensed to you under the Mozilla Public license, Version 2.0 (the "License").  You may not use this product except in compliance with the Mozilla Public License.
//
// This product may include a number of subcomponents with separate copyright notices and license terms. Your use of these subcomponents is subject to the terms and conditions of the subcomponent's license, as noted in the LICENSE file.
//

package resource

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"k8s.io/apimachinery/pkg/util/intstr"

	"maps"

	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"github.com/rabbitmq/cluster-operator/v2/internal/metadata"
	"gopkg.in/ini.v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8sresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	stsSuffix           string = "server"
	initContainerCPU    string = "20m"
	initContainerMemory string = "64Mi"
	defaultPVCName      string = "persistence"
	DeletionMarker      string = "skipPreStopChecks"

	// rabbitmqImageUID is the uid the official RabbitMQ image runs the rabbitmq-server
	// process as, used unconditionally for the pod's RunAsUser.
	rabbitmqImageUID int64 = 999

	// rabbitmqImageGID is the primary gid of that same uid in the official image's /etc/passwd
	// (`rabbitmq:x:999:999::/var/lib/rabbitmq:/bin/sh`), confirmed by `docker run --user 999
	// rabbitmq:<tag> id` -> "uid=999(rabbitmq) gid=999(rabbitmq) groups=999(rabbitmq)". Because the
	// pod sets RunAsUser without RunAsGroup, the container runtime resolves the process's primary
	// gid from this passwd entry, independent of the pod-wide securityContext.fsGroup. Used as the
	// inter-node TLS CSI volume's "fs-group" attribute value -- see the comment at that volume.
	rabbitmqImageGID int64 = 999
)

// ErrInvalidStatefulSetSelectorOverride wraps a spec.override.statefulSet.spec.selector that
// doesn't match the StatefulSet's pod template labels, so callers can distinguish this failure
// class from other errors returned by StatefulSetBuilder.Build().
var ErrInvalidStatefulSetSelectorOverride = errors.New("invalid statefulset selector override")

type StatefulSetBuilder struct {
	*RabbitmqResourceBuilder
}

func (builder *RabbitmqResourceBuilder) StatefulSet() *StatefulSetBuilder {
	return &StatefulSetBuilder{builder}
}

func (builder *StatefulSetBuilder) Build() (client.Object, error) {
	// PVC, ServiceName & Selector: can't be updated without deleting the statefulset
	pvc, err := persistentVolumeClaim(builder.Instance, builder.Scheme)
	if err != nil {
		return nil, err
	}

	sts := &appsv1.StatefulSet{
		Name:      builder.Instance.ChildResourceName(stsSuffix),
		Namespace: builder.Instance.Namespace,
		Spec: appsv1.StatefulSetSpec{
			ServiceName: builder.Instance.ChildResourceName(headlessServiceSuffix),
			Selector: &metav1.LabelSelector{
				MatchLabels: metadata.LabelSelector(builder.Instance.Name),
			},
			VolumeClaimTemplates: pvc,
			PodManagementPolicy:  appsv1.ParallelPodManagement,
			PersistentVolumeClaimRetentionPolicy: &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{
				WhenDeleted: appsv1.DeletePersistentVolumeClaimRetentionPolicyType,
				WhenScaled:  appsv1.RetainPersistentVolumeClaimRetentionPolicyType,
			},
		},
	}

	// StatefulSet Override
	// override is applied to PVC, ServiceName & Selector
	// other fields are handled in Update()
	overrideSts := builder.Instance.Spec.Override.StatefulSet
	if overrideSts != nil && overrideSts.Spec != nil {
		if overrideSts.Spec.Selector != nil {
			sts.Spec.Selector = overrideSts.Spec.Selector
		}

		if overrideSts.Spec.ServiceName != "" {
			sts.Spec.ServiceName = overrideSts.Spec.ServiceName
		}

		// The selector must match the pod template's labels or the API server rejects the
		// StatefulSet outright; since this same override is regenerated on every reconcile,
		// an inconsistent selector would otherwise fail forever.
		var templateLabelOverrides map[string]string
		if overrideSts.Spec.Template != nil && overrideSts.Spec.Template.EmbeddedObjectMeta != nil {
			templateLabelOverrides = overrideSts.Spec.Template.Labels
		}
		if err := metadata.ValidateStatefulSetSelector(overrideSts.Spec.Selector, builder.Instance.Name, templateLabelOverrides); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidStatefulSetSelectorOverride, err)
		}
	}

	return sts, nil
}

// updates to storage capacity will recreate sts
func (builder *StatefulSetBuilder) UpdateMayRequireStsRecreate() bool {
	return true
}

func (builder *StatefulSetBuilder) Update(object client.Object) error {
	sts := object.(*appsv1.StatefulSet)

	//Replicas
	sts.Spec.Replicas = builder.Instance.Spec.Replicas

	//Update Strategy
	sts.Spec.UpdateStrategy = appsv1.StatefulSetUpdateStrategy{
		RollingUpdate: &appsv1.RollingUpdateStatefulSetStrategy{
			Partition: new(int32(0)),
		},
		Type: appsv1.RollingUpdateStatefulSetStrategyType,
	}

	//Annotations
	sts.Annotations = metadata.ReconcileAndFilterAnnotations(sts.Annotations, builder.Instance.Annotations)

	//Labels
	sts.Labels = metadata.GetLabels(builder.Instance.Name, builder.Instance.Labels)

	// PVC storage capacity
	updatePersistenceStorageCapacity(&sts.Spec.VolumeClaimTemplates, builder.Instance.Spec.Persistence.Storage)

	// pod template
	podTemplate, err := builder.podTemplateSpec(sts.Spec.Template.Annotations)
	if err != nil {
		return fmt.Errorf("failed to build pod template spec: %w", err)
	}
	sts.Spec.Template = podTemplate

	if !sts.Spec.Template.Spec.Containers[0].Resources.Limits.Memory().Equal(*sts.Spec.Template.Spec.Containers[0].Resources.Requests.Memory()) {
		logger := ctrl.Log.WithName("statefulset").WithName("RabbitmqCluster")
		logger.Info(fmt.Sprintf("Warning: Memory request and limit are not equal for \"%s\". It is recommended that they be set to the same value", sts.GetName()))
	}

	if builder.Instance.Spec.Override.StatefulSet != nil {
		if err := applyStsOverride(builder.Instance, builder.Scheme, sts, builder.Instance.Spec.Override.StatefulSet); err != nil {
			return fmt.Errorf("failed applying StatefulSet override: %w", err)
		}
	}

	if err := controllerutil.SetControllerReference(builder.Instance, sts, builder.Scheme); err != nil {
		return fmt.Errorf("failed setting controller reference: %w", err)
	}
	return nil
}

func updatePersistenceStorageCapacity(templates *[]corev1.PersistentVolumeClaim, capacity *k8sresource.Quantity) {
	for _, t := range *templates {
		if t.Name == defaultPVCName {
			t.Spec.Resources.Requests[corev1.ResourceStorage] = *capacity
		}
	}
}

func applyStsOverride(instance *rabbitmqv1beta1.RabbitmqCluster, scheme *runtime.Scheme, sts *appsv1.StatefulSet, stsOverride *rabbitmqv1beta1.StatefulSet) error {
	if stsOverride.EmbeddedLabelsAnnotations != nil {
		copyLabelsAnnotations(&sts.ObjectMeta, *stsOverride.EmbeddedLabelsAnnotations)
	}

	if stsOverride.Spec == nil {
		return nil
	}
	if stsOverride.Spec.Replicas != nil {
		sts.Spec.Replicas = stsOverride.Spec.Replicas
	}
	if stsOverride.Spec.UpdateStrategy != nil {
		sts.Spec.UpdateStrategy = *stsOverride.Spec.UpdateStrategy
	}
	if stsOverride.Spec.PodManagementPolicy != "" {
		sts.Spec.PodManagementPolicy = stsOverride.Spec.PodManagementPolicy
	}

	if stsOverride.Spec.MinReadySeconds != 0 {
		sts.Spec.MinReadySeconds = stsOverride.Spec.MinReadySeconds
	}

	if len(stsOverride.Spec.VolumeClaimTemplates) != 0 {
		// If spec.persistence.storage == 0, ignore PVC overrides.
		// Main reason for that is that there is no default PVC in such case (emptyDir is used instead)
		// other PVCs could technically be still overridden/added but we would be entering a very confusing territory
		// where storage is set to 0 and yet there are PVCs with data
		if instance.Spec.Persistence.Storage.Cmp(k8sresource.MustParse("0Gi")) == 0 {
			logger := ctrl.Log.WithName("statefulset").WithName("RabbitmqCluster")
			logger.Info(fmt.Sprintf("Warning: persistentVolumeClaim overrides are ignored for cluster \"%s\", because spec.persistence.storage is set to zero.", sts.GetName()))
		} else {
			volumeClaimTemplatesOverride := stsOverride.Spec.VolumeClaimTemplates
			pvcOverride := make([]corev1.PersistentVolumeClaim, len(volumeClaimTemplatesOverride))
			for i := range volumeClaimTemplatesOverride {
				copyObjectMeta(&pvcOverride[i].ObjectMeta, volumeClaimTemplatesOverride[i].EmbeddedObjectMeta)
				pvcOverride[i].Namespace = sts.Namespace // PVC should always be in the same namespace as the Stateful Set
				pvcOverride[i].Spec = volumeClaimTemplatesOverride[i].Spec
				if err := controllerutil.SetControllerReference(instance, &pvcOverride[i], scheme); err != nil {
					return fmt.Errorf("failed setting controller reference: %w", err)
				}
				disableBlockOwnerDeletion(pvcOverride[i])
			}
			sts.Spec.VolumeClaimTemplates = pvcOverride
		}
	}

	if stsOverride.Spec.PersistentVolumeClaimRetentionPolicy != nil {
		sts.Spec.PersistentVolumeClaimRetentionPolicy = stsOverride.Spec.PersistentVolumeClaimRetentionPolicy
	}

	if stsOverride.Spec.Template == nil {
		return nil
	}
	if stsOverride.Spec.Template.EmbeddedObjectMeta != nil {
		copyObjectMeta(&sts.Spec.Template.ObjectMeta, *stsOverride.Spec.Template.EmbeddedObjectMeta)
	}
	if stsOverride.Spec.Template.Spec != nil {
		sanitizePodSpecOverride(stsOverride.Spec.Template.Spec)
		patchedPodSpec, err := patchPodSpec(&sts.Spec.Template.Spec, stsOverride.Spec.Template.Spec)
		if err != nil {
			return err
		}
		sts.Spec.Template.Spec = patchedPodSpec
	}

	// Unconditionally restore operator-controlled identity fields that must not be overridden.
	sts.Spec.Template.Spec.ServiceAccountName = instance.ChildResourceName(serviceAccountName)
	sts.Spec.Template.Spec.AutomountServiceAccountToken = new(true)

	return nil
}

// sanitizePodSpecOverride removes fields from a pod spec override that would grant
// host-level or privileged access. This is a reconcile-time defense-in-depth layer;
// the admission webhook is the primary enforcement point.
func sanitizePodSpecOverride(podSpecOverride *corev1.PodSpec) {
	logger := ctrl.Log.WithName("statefulset").WithName("RabbitmqCluster")

	podSpecOverride.HostPID = false
	podSpecOverride.HostNetwork = false
	podSpecOverride.HostIPC = false
	podSpecOverride.ServiceAccountName = ""

	filtered := podSpecOverride.Volumes[:0]
	for _, vol := range podSpecOverride.Volumes {
		if vol.HostPath != nil {
			logger.Info("ignoring hostPath volume in override", "volume", vol.Name)
			continue
		}
		filtered = append(filtered, vol)
	}
	podSpecOverride.Volumes = filtered

	for i := range podSpecOverride.Containers {
		sc := podSpecOverride.Containers[i].SecurityContext
		if sc == nil {
			continue
		}
		if sc.Privileged != nil && *sc.Privileged {
			sc.Privileged = new(false)
		}
		if sc.AllowPrivilegeEscalation != nil && *sc.AllowPrivilegeEscalation {
			sc.AllowPrivilegeEscalation = new(false)
		}
		if sc.RunAsUser != nil && *sc.RunAsUser == 0 {
			sc.RunAsUser = nil
		}
		if sc.RunAsNonRoot != nil && !*sc.RunAsNonRoot {
			sc.RunAsNonRoot = new(true)
		}
		if sc.Capabilities != nil {
			sc.Capabilities.Add = nil
		}
		if sc.ReadOnlyRootFilesystem != nil {
			sc.ReadOnlyRootFilesystem = new(true)
		}
	}
	for i := range podSpecOverride.InitContainers {
		sc := podSpecOverride.InitContainers[i].SecurityContext
		if sc == nil {
			continue
		}
		if sc.Privileged != nil && *sc.Privileged {
			sc.Privileged = new(false)
		}
		if sc.AllowPrivilegeEscalation != nil && *sc.AllowPrivilegeEscalation {
			sc.AllowPrivilegeEscalation = new(false)
		}
		if sc.RunAsUser != nil && *sc.RunAsUser == 0 {
			sc.RunAsUser = nil
		}
		if sc.RunAsNonRoot != nil && !*sc.RunAsNonRoot {
			sc.RunAsNonRoot = new(true)
		}
		if sc.Capabilities != nil {
			sc.Capabilities.Add = nil
		}
		if sc.ReadOnlyRootFilesystem != nil {
			sc.ReadOnlyRootFilesystem = new(true)
		}
	}
}

func persistentVolumeClaim(instance *rabbitmqv1beta1.RabbitmqCluster, scheme *runtime.Scheme) ([]corev1.PersistentVolumeClaim, error) {
	zero := k8sresource.MustParse("0Gi")
	if instance.Spec.Persistence.Storage.Cmp(zero) == 0 {
		return []corev1.PersistentVolumeClaim{}, nil
	}

	pvc := corev1.PersistentVolumeClaim{
		Name:        defaultPVCName,
		Namespace:   instance.GetNamespace(),
		Labels:      metadata.Label(instance.Name),
		Annotations: metadata.ReconcileAndFilterAnnotations(map[string]string{}, instance.Annotations),
		Spec: corev1.PersistentVolumeClaimSpec{
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: *instance.Spec.Persistence.Storage,
				},
			},
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: instance.Spec.Persistence.StorageClassName,
		},
	}

	return []corev1.PersistentVolumeClaim{pvc}, nil
}

// required for OpenShift compatibility, see https://github.com/rabbitmq/cluster-operator/issues/234
func disableBlockOwnerDeletion(pvc corev1.PersistentVolumeClaim) {
	refs := pvc.OwnerReferences
	for i := range refs {
		refs[i].BlockOwnerDeletion = new(false)
	}
}

func patchPodSpec(podSpec, podSpecOverride *corev1.PodSpec) (corev1.PodSpec, error) {
	originalPodSpec, err := json.Marshal(podSpec)
	if err != nil {
		return corev1.PodSpec{}, fmt.Errorf("error marshalling statefulSet podSpec: %w", err)
	}

	patch, err := json.Marshal(podSpecOverride)
	if err != nil {
		return corev1.PodSpec{}, fmt.Errorf("error marshalling statefulSet podSpec override: %w", err)
	}

	patchedJSON, err := strategicpatch.StrategicMergePatch(originalPodSpec, patch, corev1.PodSpec{})
	if err != nil {
		return corev1.PodSpec{}, fmt.Errorf("error patching podSpec: %w", err)
	}

	patchedPodSpec := corev1.PodSpec{}
	err = json.Unmarshal(patchedJSON, &patchedPodSpec)
	if err != nil {
		return corev1.PodSpec{}, fmt.Errorf("error unmarshalling patched Stateful Set: %w", err)
	}

	index, rmqContainer := containerRabbitmq(podSpecOverride.Containers)

	// Index should never be -1, because container `rabbitmq` must always be present. Add this safeguard just in case.
	if index != -1 {
		// handle the rabbitmq container envVar list as a special case if it's overwritten
		// we need to ensure that MY_POD_NAME, MY_POD_NAMESPACE and K8S_SERVICE_NAME are defined first so other envVars values can reference them
		if rmqContainer.Env != nil {
			sortEnvVar(patchedPodSpec.Containers[index].Env)
		}
		// handle the rabbitmq container volumeMounts list as a special case if it's overwritten
		// we need to ensure that '/var/lib/rabbitmq/' always mounts before '/var/lib/rabbitmq/mnesia/' to avoid shadowing
		if rmqContainer.VolumeMounts != nil {
			sortVolumeMounts(patchedPodSpec.Containers[index].VolumeMounts)
		}

		// allow overriding the liveness and readiness probes
		// note: as of 2024, we don't set a default LivenessProbe
		if rmqContainer.LivenessProbe != nil {
			patchedPodSpec.Containers[index].LivenessProbe = rmqContainer.LivenessProbe
		}
		if rmqContainer.ReadinessProbe != nil {
			patchedPodSpec.Containers[index].ReadinessProbe = rmqContainer.ReadinessProbe
		}
		if rmqContainer.StartupProbe != nil {
			patchedPodSpec.Containers[index].StartupProbe = rmqContainer.StartupProbe
		}
	}

	// A user may wish to override the controller-set securityContext for the RabbitMQ, init containers, and containers so that the
	// container runtime can override them. If the securityContext has been set to an empty struct, `strategicpatch.StrategicMergePatch`
	// won't pick this up, so manually override it here.
	if podSpecOverride.SecurityContext != nil && reflect.DeepEqual(*podSpecOverride.SecurityContext, corev1.PodSecurityContext{}) {
		patchedPodSpec.SecurityContext = nil
	}
	for i := range podSpecOverride.InitContainers {
		if podSpecOverride.InitContainers[i].SecurityContext != nil && reflect.DeepEqual(*podSpecOverride.InitContainers[i].SecurityContext, corev1.SecurityContext{}) {
			patchedPodSpec.InitContainers[i].SecurityContext = nil
		}
	}
	for i := range podSpecOverride.Containers {
		if podSpecOverride.Containers[i].SecurityContext != nil && reflect.DeepEqual(*podSpecOverride.Containers[i].SecurityContext, corev1.SecurityContext{}) {
			patchedPodSpec.Containers[i].SecurityContext = nil
		}
	}

	return patchedPodSpec, nil
}

// sortEnvVar ensures that 'MY_POD_NAME', 'MY_POD_NAMESPACE' and 'K8S_SERVICE_NAME' envVars are defined first in the list
// this is to enable other envVars to reference them as variables successfully
func sortEnvVar(envVar []corev1.EnvVar) {
	for i, e := range envVar {
		if e.Name == "MY_POD_NAME" {
			envVar[0], envVar[i] = envVar[i], envVar[0]
			continue
		}
		if e.Name == "MY_POD_NAMESPACE" {
			envVar[1], envVar[i] = envVar[i], envVar[1]
			continue
		}
		if e.Name == "K8S_SERVICE_NAME" {
			envVar[2], envVar[i] = envVar[i], envVar[2]
		}
	}
}

// sortVolumeMounts always returns '/var/lib/rabbitmq/' and '/var/lib/rabbitmq/mnesia/' first in the list.
// this is to ensure '/var/lib/rabbitmq/' always mounts before '/var/lib/rabbitmq/mnesia/' to avoid shadowing
// popular open-sourced container runtimes like docker and containerD will sort mounts in alphabetical order to
// avoid this issue, but there's no guarantee that all container runtime would do so
func sortVolumeMounts(mounts []corev1.VolumeMount) {
	for i, m := range mounts {
		if m.Name == "rabbitmq-erlang-cookie" {
			mounts[0], mounts[i] = mounts[i], mounts[0]
			continue
		}
		if m.Name == defaultPVCName {
			mounts[1], mounts[i] = mounts[i], mounts[1]
		}
	}
}

func (builder *StatefulSetBuilder) podTemplateSpec(previousPodAnnotations map[string]string) (corev1.PodTemplateSpec, error) {
	// default pod annotations
	defaultPodAnnotations := make(map[string]string)

	if builder.Instance.VaultEnabled() {
		defaultPodAnnotations = appendVaultAnnotations(defaultPodAnnotations, builder.Instance)
	}

	readinessProbePort := "amqp"
	if builder.Instance.DisableNonTLSListeners() {
		readinessProbePort = "amqps"
	}

	startupProbe, err := builder.startupProbe()
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}

	managementPort, managementTLSPort, err := ManagementPorts(builder.Instance.Spec.Rabbitmq.AdditionalConfig)
	if err != nil {
		return corev1.PodTemplateSpec{}, err
	}

	volumes := []corev1.Volume{
		{
			Name: "plugins-conf",
			ConfigMap: &corev1.ConfigMapVolumeSource{
				Name: builder.Instance.ChildResourceName(PluginsConfigName),
			},
		},
		{
			Name: "rabbitmq-confd",
			Projected: &corev1.ProjectedVolumeSource{
				Sources: []corev1.VolumeProjection{

					{
						ConfigMap: &corev1.ConfigMapProjection{
							Name: builder.Instance.ChildResourceName(ServerConfigMapName),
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
				SecretName: builder.Instance.ChildResourceName(erlangCookieName),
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
						Path: DeletionMarker,
						FieldRef: &corev1.ObjectFieldSelector{
							FieldPath: fmt.Sprintf("metadata.labels['%s']", DeletionMarker),
						},
					},
				},
			},
		},
	}

	if !builder.Instance.VaultDefaultUserSecretEnabled() && !builder.Instance.ExternalSecretEnabled() {
		appendDefaultUserSecretVolumeProjection(volumes, builder.Instance, "")
	} else if builder.Instance.ExternalSecretEnabled() {
		appendDefaultUserSecretVolumeProjection(volumes, builder.Instance, builder.Instance.Spec.SecretBackend.ExternalSecret.Name)
	}

	if builder.rabbitmqConfigurationIsSet() {
		volumes = append(volumes, corev1.Volume{
			Name: "server-conf",
			ConfigMap: &corev1.ConfigMapVolumeSource{
				Name: builder.Instance.ChildResourceName(ServerConfigMapName)}})
	}

	zero := k8sresource.MustParse("0Gi")
	if builder.Instance.Spec.Persistence.Storage.Cmp(zero) == 0 {
		volume := corev1.Volume{
			Name:     "persistence",
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		}
		if builder.Instance.Spec.Persistence.EmptyDir != nil {
			volume.EmptyDir.SizeLimit = builder.Instance.Spec.Persistence.EmptyDir.SizeLimit
			volume.EmptyDir.Medium = builder.Instance.Spec.Persistence.EmptyDir.Medium
		}
		volumes = append(volumes, volume)
	}

	rabbitmqContainerVolumeMounts := []corev1.VolumeMount{
		{
			Name:      "rabbitmq-erlang-cookie",
			MountPath: "/var/lib/rabbitmq/",
		},
		{
			Name:      "persistence",
			MountPath: "/var/lib/rabbitmq/mnesia/",
		},
		{
			Name:      "rabbitmq-plugins",
			MountPath: "/operator",
		},
		{
			Name:      "rabbitmq-confd",
			MountPath: "/etc/rabbitmq/conf.d/10-operatorDefaults.conf",
			SubPath:   "operatorDefaults.conf",
		},
		{
			Name:      "rabbitmq-confd",
			MountPath: "/etc/rabbitmq/conf.d/90-userDefinedConfiguration.conf",
			SubPath:   "userDefinedConfiguration.conf",
		},
		{
			Name:      "pod-info",
			MountPath: "/etc/pod-info/",
		},
	}

	if !builder.Instance.VaultDefaultUserSecretEnabled() {
		rabbitmqContainerVolumeMounts = append(rabbitmqContainerVolumeMounts, corev1.VolumeMount{
			Name: "rabbitmq-confd", MountPath: "/etc/rabbitmq/conf.d/11-default_user.conf", SubPath: "default_user.conf",
		})
	}

	if builder.Instance.Spec.Rabbitmq.EnvConfig != "" || builder.Instance.InterNodeTLSEnabled() {
		rabbitmqContainerVolumeMounts = append(rabbitmqContainerVolumeMounts, corev1.VolumeMount{
			Name: "server-conf", MountPath: "/etc/rabbitmq/rabbitmq-env.conf", SubPath: "rabbitmq-env.conf",
		})
	}

	if builder.Instance.Spec.Rabbitmq.AdvancedConfig != "" {
		rabbitmqContainerVolumeMounts = append(rabbitmqContainerVolumeMounts, corev1.VolumeMount{
			Name: "server-conf", MountPath: "/etc/rabbitmq/advanced.config", SubPath: "advanced.config",
		})
	}

	if builder.Instance.Spec.Rabbitmq.ErlangInetConfig != "" {
		rabbitmqContainerVolumeMounts = append(rabbitmqContainerVolumeMounts, corev1.VolumeMount{
			Name: "server-conf", MountPath: "/etc/rabbitmq/erl_inetrc", SubPath: "erl_inetrc",
		})
	}

	if builder.Instance.InterNodeTLSEnabled() {
		rabbitmqContainerVolumeMounts = append(rabbitmqContainerVolumeMounts, corev1.VolumeMount{
			Name: "server-conf", MountPath: InterNodeTLSConfigPath, SubPath: InterNodeTLSConfigKey,
		})
	}

	tlsSpec := builder.Instance.Spec.TLS
	if builder.Instance.SecretTLSEnabled() {
		rabbitmqContainerVolumeMounts = append(rabbitmqContainerVolumeMounts, corev1.VolumeMount{
			Name:      "rabbitmq-tls",
			MountPath: "/etc/rabbitmq-tls/",
			ReadOnly:  true,
		})

		secretEnforced := true
		filePermissions := new(int32(400))
		tlsProjectedVolume := corev1.Volume{
			Name: "rabbitmq-tls",
			Projected: &corev1.ProjectedVolumeSource{
				Sources: []corev1.VolumeProjection{
					{
						Secret: &corev1.SecretProjection{
							Name:     tlsSpec.SecretName,
							Optional: &secretEnforced,
							Items: []corev1.KeyToPath{
								{Key: "tls.crt", Path: "tls.crt"},
								{Key: "tls.key", Path: "tls.key"},
							},
						},
					},
				},
				DefaultMode: filePermissions,
			},
		}

		if builder.Instance.MutualTLSEnabled() {
			caSecretProjection := corev1.VolumeProjection{
				Secret: &corev1.SecretProjection{
					Name:     tlsSpec.CaSecretName,
					Optional: &secretEnforced,
					Items: []corev1.KeyToPath{
						{Key: "ca.crt", Path: "ca.crt"},
					},
				},
			}
			tlsProjectedVolume.Projected.Sources = append(tlsProjectedVolume.Projected.Sources, caSecretProjection)
		}

		volumes = append(volumes, tlsProjectedVolume)
	}

	if builder.Instance.InterNodeTLSEnabled() {
		rabbitmqContainerVolumeMounts = append(rabbitmqContainerVolumeMounts, corev1.VolumeMount{
			Name:      "rabbitmq-inter-node-tls",
			MountPath: interNodeTLSCertDir,
			ReadOnly:  true,
		})

		issuerRef := builder.Instance.Spec.TLS.InterNode.IssuerRef
		headlessServiceName := builder.Instance.ChildResourceName(headlessServiceSuffix)
		dnsNames := strings.Join([]string{
			fmt.Sprintf("${POD_NAME}.%s.${POD_NAMESPACE}", headlessServiceName),
			fmt.Sprintf("${POD_NAME}.%s.${POD_NAMESPACE}.svc", headlessServiceName),
			fmt.Sprintf("${POD_NAME}.%s.${POD_NAMESPACE}.svc.cluster.local", headlessServiceName),
		}, ",")

		// The "csi.cert-manager.io/fs-group" attribute must be set, and to a value > 0.
		//
		// cert-manager-csi-driver wires this attribute key into csi-lib's
		// storage.Filesystem.FSGroupVolumeAttributeKey (cmd/app/app.go), which csi-lib's
		// fsGroupForMetadata checks *before* falling back to the CSI VolumeMountGroup field that
		// kubelet populates from the pod's securityContext.fsGroup. The operator fixes that pod-wide
		// fsGroup to 0 in the pod template (for OpenShift-style arbitrary-uid compatibility -- see
		// commit da92f69c), and fsGroupForMetadata rejects any value <= 0 outright
		// (github.com/cert-manager/csi-lib storage/filesystem.go: WriteFiles/fsGroupForMetadata). So
		// *omitting* this attribute does not leave the files world-readable by some fallback group --
		// it makes csi-lib consult VolumeMountGroup, get "0", and fail NodePublishVolume outright,
		// leaving the pod stuck in ContainerCreating. The attribute must be positive to avoid that
		// path entirely.
		//
		// csi-lib chowns the written cert/key files (mode 0440, owner untouched) to whatever gid is
		// resolved this way. rabbitmqImageGID (999) is used so the RabbitMQ container process -- which
		// runs with RunAsUser 999 and no RunAsGroup, so the runtime resolves its primary gid from the
		// image's own passwd entry rather than from the pod-wide fsGroup -- already has that gid
		// without needing any pod-level securityContext change. This breaks down only if a
		// spec.override.statefulSet replaces the operator's explicit RunAsUser: 999 with a uid that
		// has no matching /etc/passwd entry -- not the out-of-the-box behavior of a restricted SCC,
		// which validates an explicitly-set RunAsUser against its allocated range rather than silently
		// rewriting it. When that override is present, the process's primary gid falls back to 0 and
		// these files become unreadable; the fix is to add supplementalGroups: [999] to the same
		// override, not to touch the pod-wide fsGroup (the operator fixes it to 0 in the pod template)
		// or clear securityContext to {} -- see docs/examples/mtls-inter-node/README.md's
		// Troubleshooting section for why both of those alternatives are dead ends.
		volumes = append(volumes, corev1.Volume{
			Name: "rabbitmq-inter-node-tls",
			CSI: &corev1.CSIVolumeSource{
				Driver:   "csi.cert-manager.io",
				ReadOnly: new(true),
				VolumeAttributes: map[string]string{
					"csi.cert-manager.io/issuer-name":  issuerRef.Name,
					"csi.cert-manager.io/issuer-kind":  issuerRef.Kind,
					"csi.cert-manager.io/issuer-group": issuerRef.Group,
					"csi.cert-manager.io/common-name":  "${POD_NAME}",
					"csi.cert-manager.io/dns-names":    dnsNames,
					"csi.cert-manager.io/key-usages":   "digital signature,key encipherment,server auth,client auth",
					"csi.cert-manager.io/fs-group":     strconv.FormatInt(rabbitmqImageGID, 10),
				},
			},
		})
	}

	podTemplateSpec := corev1.PodTemplateSpec{
		Annotations: metadata.ReconcileAnnotations(previousPodAnnotations, defaultPodAnnotations),
		Labels:      metadata.Label(builder.Instance.Name),
		Spec: corev1.PodSpec{
			TopologySpreadConstraints: builder.defaultTopologySpreadConstraints(),
			SecurityContext: &corev1.PodSecurityContext{
				FSGroup:      new(int64(0)),
				RunAsUser:    new(rabbitmqImageUID),
				RunAsNonRoot: new(bool(true)),
				SeccompProfile: &corev1.SeccompProfile{
					Type: corev1.SeccompProfileTypeRuntimeDefault,
				},
			},
			ImagePullSecrets:              builder.Instance.Spec.ImagePullSecrets,
			TerminationGracePeriodSeconds: builder.Instance.Spec.TerminationGracePeriodSeconds,
			Affinity:                      builder.Instance.Spec.Affinity,
			Tolerations:                   builder.Instance.Spec.Tolerations,
			InitContainers:                []corev1.Container{setupContainer(builder.Instance)},
			Volumes:                       volumes,
			Containers: []corev1.Container{
				{
					Name:      "rabbitmq",
					Resources: *builder.Instance.Spec.Resources,
					Image:     builder.Instance.Spec.Image,
					Env: append(envVarsK8sObjects(builder.Instance),
						corev1.EnvVar{
							Name:  "RABBITMQ_ENABLED_PLUGINS_FILE",
							Value: "/operator/enabled_plugins",
						},
						corev1.EnvVar{
							Name:  "RABBITMQ_USE_LONGNAME",
							Value: "true",
						},
						corev1.EnvVar{
							Name:  "RABBITMQ_NODENAME",
							Value: "rabbit@$(MY_POD_NAME).$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
						},
						corev1.EnvVar{
							Name:  "K8S_HOSTNAME_SUFFIX",
							Value: ".$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
						},
					),
					Ports:        builder.updateContainerPorts(managementPort, managementTLSPort),
					VolumeMounts: rabbitmqContainerVolumeMounts,
					// Why using a tcp readiness probe instead of running `rabbitmq-diagnostics check_port_connectivity`?
					// Using rabbitmq-diagnostics command as the probe could cause context deadline exceeded errors
					// Pods could be stuck at terminating at deletion as a result of that
					// More details see issue: https://github.com/rabbitmq/cluster-operator/issues/409
					ReadinessProbe: &corev1.Probe{
						TCPSocket: &corev1.TCPSocketAction{
							Port: intstr.IntOrString{
								Type:   intstr.String,
								StrVal: readinessProbePort,
							},
						},
						InitialDelaySeconds: 10,
						TimeoutSeconds:      5,
						PeriodSeconds:       10,
						SuccessThreshold:    1,
						FailureThreshold:    3,
					},
					StartupProbe: startupProbe,
					Lifecycle: &corev1.Lifecycle{
						PreStop: &corev1.LifecycleHandler{
							Exec: &corev1.ExecAction{
								Command: []string{"/bin/bash", "-c",
									fmt.Sprintf("if [ ! -z \"$(cat /etc/pod-info/%s)\" ]; then exit 0; fi;", DeletionMarker) +
										fmt.Sprintf(" rabbitmq-upgrade await_online_quorum_plus_one -t %d &&"+
											" (rabbitmq-upgrade await_online_synchronized_mirror -t %d || true) &&"+
											" rabbitmq-upgrade drain -t %d",
											*builder.Instance.Spec.TerminationGracePeriodSeconds,
											*builder.Instance.Spec.TerminationGracePeriodSeconds,
											*builder.Instance.Spec.TerminationGracePeriodSeconds),
								},
							},
						},
					},
					SecurityContext: &corev1.SecurityContext{
						AllowPrivilegeEscalation: new(bool(false)),
						Capabilities: &corev1.Capabilities{
							Drop: []corev1.Capability{"ALL"},
						},
						ReadOnlyRootFilesystem: new(bool(true)),
						RunAsNonRoot:           new((bool(true))),
						Privileged:             new(bool(false)),
						SeccompProfile: &corev1.SeccompProfile{
							Type: corev1.SeccompProfileTypeRuntimeDefault,
						},
					},
				},
			},
		},
	}
	if builder.Instance.VaultDefaultUserSecretEnabled() &&
		builder.Instance.Spec.SecretBackend.Vault.DefaultUserUpdaterImage != nil &&
		*builder.Instance.Spec.SecretBackend.Vault.DefaultUserUpdaterImage != "" {
		podTemplateSpec.Spec.Containers = append(podTemplateSpec.Spec.Containers,
			defaultUserCredentialUpdater(builder.Instance, managementPort, managementTLSPort))
	}

	podTemplateSpec.Spec.ServiceAccountName = builder.Instance.ChildResourceName(serviceAccountName)
	podTemplateSpec.Spec.AutomountServiceAccountToken = new(true)

	return podTemplateSpec, nil
}

func (builder *StatefulSetBuilder) rabbitmqConfigurationIsSet() bool {
	return builder.Instance.Spec.Rabbitmq.AdvancedConfig != "" ||
		builder.Instance.Spec.Rabbitmq.EnvConfig != "" ||
		builder.Instance.Spec.Rabbitmq.ErlangInetConfig != "" ||
		builder.Instance.InterNodeTLSEnabled()
}

func (builder *StatefulSetBuilder) startupProbe() (*corev1.Probe, error) {
	if _, ok := builder.Instance.Annotations[rabbitmqv1beta1.LegacyStartupProbeAnnotation]; ok {
		return &corev1.Probe{
			Exec: &corev1.ExecAction{
				Command: []string{"/bin/bash", "-c",
					"[[ \"true\" == \"$(rabbitmqctl eval 'rabbit_nodes:reached_target_cluster_size().')\" ]]"},
			},
			InitialDelaySeconds: 10,
			TimeoutSeconds:      5,
			PeriodSeconds:       10,
			FailureThreshold:    30,
		}, nil
	}

	port := intstr.FromString("management")
	scheme := corev1.URISchemeHTTP
	if builder.Instance.DisableNonTLSListeners() {
		port = intstr.FromString("management-tls")
		scheme = corev1.URISchemeHTTPS
	}

	pathPrefix, err := ManagementPathPrefix(builder.Instance.Spec.Rabbitmq.AdditionalConfig)
	if err != nil {
		return nil, err
	}

	return &corev1.Probe{
		HTTPGet: &corev1.HTTPGetAction{
			Path:   pathPrefix + "/api/health/checks/reached-target-cluster-size",
			Port:   port,
			Scheme: scheme,
		},
		InitialDelaySeconds: 10,
		TimeoutSeconds:      5,
		PeriodSeconds:       10,
		FailureThreshold:    30,
	}, nil
}

// ManagementPathPrefix returns management.path_prefix from additionalConfig with a leading slash
// and no trailing slash, or an empty string if it is not set.
func ManagementPathPrefix(additionalConfig string) (string, error) {
	iniFile, err := ini.Load([]byte(additionalConfig))
	if err != nil {
		return "", fmt.Errorf("failed to load spec.rabbitmq.additionalConfig: %w", err)
	}

	section := iniFile.Section("")
	if !section.HasKey("management.path_prefix") {
		return "", nil
	}

	prefix := strings.Trim(section.Key("management.path_prefix").String(), "/")
	if prefix == "" {
		return "", nil
	}
	return "/" + prefix, nil
}

const (
	defaultManagementPort    int32 = 15672
	defaultManagementTLSPort int32 = 15671
)

// ManagementPorts returns the management listener ports set by management.tcp.port and
// management.ssl.port in additionalConfig, or the defaults 15672 and 15671 when they are not set.
func ManagementPorts(additionalConfig string) (tcpPort, tlsPort int32, err error) {
	iniFile, err := ini.Load([]byte(additionalConfig))
	if err != nil {
		return 0, 0, fmt.Errorf("failed to load spec.rabbitmq.additionalConfig: %w", err)
	}
	section := iniFile.Section("")

	parse := func(key string, defaultPort int32) (int32, error) {
		if !section.HasKey(key) {
			return defaultPort, nil
		}
		port, err := strconv.ParseInt(section.Key(key).String(), 10, 32)
		if err != nil || port < 1 || port > 65535 {
			return 0, fmt.Errorf("invalid %s in spec.rabbitmq.additionalConfig: %q", key, section.Key(key).String())
		}
		return int32(port), nil
	}

	if tcpPort, err = parse("management.tcp.port", defaultManagementPort); err != nil {
		return 0, 0, err
	}
	if tlsPort, err = parse("management.ssl.port", defaultManagementTLSPort); err != nil {
		return 0, 0, err
	}
	return tcpPort, tlsPort, nil
}

func defaultUserCredentialUpdater(instance *rabbitmqv1beta1.RabbitmqCluster, managementPort, managementTLSPort int32) corev1.Container {
	managementURI := fmt.Sprintf("http://127.0.0.1:%d", managementPort)
	if instance.TLSEnabled() {
		// RabbitMQ certificate SAN must include this host name.
		// (Alternatively, we could have put 127.0.0.1 in the management URI and put 127.0.0.1 into certificate IP SAN.
		// However, that approach seems to be less common.)
		managementURI = fmt.Sprintf("https://$(HOSTNAME_DOMAIN):%d", managementTLSPort)
	}
	container := corev1.Container{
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
		Image: *instance.Spec.SecretBackend.Vault.DefaultUserUpdaterImage,
		Args: []string{
			"--management-uri", managementURI,
			"-v", "4"},
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:      "rabbitmq-erlang-cookie",
				MountPath: "/var/lib/rabbitmq/",
			},
			// VolumeMount /etc/rabbitmq/conf.d/11-default-user will be added by Vault injector.
		},
		Env: append(envVarsK8sObjects(instance),
			corev1.EnvVar{
				Name:  "HOSTNAME_DOMAIN",
				Value: "$(MY_POD_NAME).$(K8S_SERVICE_NAME).$(MY_POD_NAMESPACE)",
			}),
	}

	if instance.SecretTLSEnabled() {
		container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{
			Name:      "rabbitmq-tls",
			MountPath: "/etc/rabbitmq-tls/",
			ReadOnly:  true,
		})
	}
	// If instance.VaultTLSEnabled() volume mount /etc/rabbitmq-tls/ will be added by Vault injector.

	return container
}

func envVarsK8sObjects(instance *rabbitmqv1beta1.RabbitmqCluster) []corev1.EnvVar {
	return []corev1.EnvVar{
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
			Value: instance.ChildResourceName(headlessServiceSuffix),
		},
	}
}

func setupContainer(instance *rabbitmqv1beta1.RabbitmqCluster) corev1.Container {
	//Init Container resources
	cpuRequest := k8sresource.MustParse(initContainerCPU)
	memoryRequest := k8sresource.MustParse(initContainerMemory)
	command := []string{
		"sh", "-c",
		"cp /tmp/erlang-cookie-secret/.erlang.cookie /var/lib/rabbitmq/.erlang.cookie " +
			"&& chmod 600 /var/lib/rabbitmq/.erlang.cookie ; " +
			"cp /tmp/rabbitmq-plugins/enabled_plugins /operator/enabled_plugins ; " +
			"echo '[default]' > /var/lib/rabbitmq/.rabbitmqadmin.conf " +
			"&& sed -e 's/default_user/username/' -e 's/default_pass/password/' %s >> /var/lib/rabbitmq/.rabbitmqadmin.conf " +
			"&& chmod 600 /var/lib/rabbitmq/.rabbitmqadmin.conf ; " +
			"sleep " + strconv.Itoa(int(ptr.Deref(instance.Spec.DelayStartSeconds, 30))),
	}
	setupContainer := corev1.Container{
		Name:    "setup-container",
		Image:   instance.Spec.Image,
		Command: command,
		Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				"cpu":    cpuRequest,
				"memory": memoryRequest,
			},
			Requests: corev1.ResourceList{
				"cpu":    cpuRequest,
				"memory": memoryRequest,
			},
		},
		VolumeMounts: []corev1.VolumeMount{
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
		},
		SecurityContext: &corev1.SecurityContext{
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
		},
	}

	if instance.VaultDefaultUserSecretEnabled() {
		// Vault annotation automatically mounts the volume
		setupContainer.Command[2] = fmt.Sprintf(setupContainer.Command[2], "/etc/rabbitmq/conf.d/11-default_user.conf")
	} else {
		setupContainer.Command[2] = fmt.Sprintf(setupContainer.Command[2], "/tmp/default_user.conf")
		setupContainer.VolumeMounts = append(setupContainer.VolumeMounts, corev1.VolumeMount{
			Name:      "rabbitmq-confd",
			MountPath: "/tmp/default_user.conf",
			SubPath:   "default_user.conf",
		})
	}
	return setupContainer
}

func appendDefaultUserSecretVolumeProjection(volumes []corev1.Volume, instance *rabbitmqv1beta1.RabbitmqCluster, secretName string) {

	if secretName == "" {
		secretName = instance.ChildResourceName(DefaultUserSecretName)
	}

	for _, value := range volumes {
		if value.Name == "rabbitmq-confd" {
			value.Projected.Sources = append(value.Projected.Sources,
				corev1.VolumeProjection{
					Secret: &corev1.SecretProjection{
						Name: secretName,
						Items: []corev1.KeyToPath{
							{
								Key:  "default_user.conf",
								Path: "default_user.conf",
							},
						},
					},
				},
			)
		}
	}
}

func appendVaultAnnotations(currentAnnotations map[string]string, instance *rabbitmqv1beta1.RabbitmqCluster) map[string]string {
	vault := instance.Spec.SecretBackend.Vault

	vaultAnnotations := map[string]string{
		"vault.hashicorp.com/agent-inject":     "true",
		"vault.hashicorp.com/agent-init-first": "true",
		"vault.hashicorp.com/role":             vault.Role,
	}

	if vault.DefaultUserSecretEnabled() {
		secretName := "11-default_user.conf"
		vaultAnnotations["vault.hashicorp.com/secret-volume-path-"+secretName] = "/etc/rabbitmq/conf.d"
		vaultAnnotations["vault.hashicorp.com/agent-inject-perms-"+secretName] = "0640"
		vaultAnnotations["vault.hashicorp.com/agent-inject-secret-"+secretName] = vault.DefaultUserPath
		vaultAnnotations["vault.hashicorp.com/agent-inject-template-"+secretName] = fmt.Sprintf(`
{{- with secret "%s" -}}
default_user = {{ .Data.data.username }}
default_pass = {{ .Data.data.password }}
{{- end }}`, vault.DefaultUserPath)
	}

	if vault.TLSEnabled() {
		pathCert := vault.TLS.PKIIssuerPath
		commonName := instance.ServiceSubDomain()
		if vault.TLS.CommonName != "" {
			commonName = vault.TLS.CommonName
		}

		altNames := podHostNames(instance)
		if vault.TLS.AltNames != "" {
			altNames = fmt.Sprintf("%s,%s", altNames, vault.TLS.AltNames)
		}

		certDir := strings.TrimSuffix(tlsCertDir, "/")
		vaultAnnotations["vault.hashicorp.com/secret-volume-path-"+tlsCertFilename] = certDir
		vaultAnnotations["vault.hashicorp.com/agent-inject-secret-"+tlsCertFilename] = pathCert
		vaultAnnotations["vault.hashicorp.com/agent-inject-template-"+tlsCertFilename] = generateVaultTLSCertificateTemplate(commonName, altNames, vault)

		vaultAnnotations["vault.hashicorp.com/secret-volume-path-"+tlsKeyFilename] = certDir
		vaultAnnotations["vault.hashicorp.com/agent-inject-secret-"+tlsKeyFilename] = pathCert
		vaultAnnotations["vault.hashicorp.com/agent-inject-template-"+tlsKeyFilename] = generateVaultTLSTemplate(commonName, altNames, vault.TLS.PKIIssuerPath, vault.TLS.IpSans, "private_key")

		vaultAnnotations["vault.hashicorp.com/secret-volume-path-"+caCertFilename] = certDir
		vaultAnnotations["vault.hashicorp.com/agent-inject-secret-"+caCertFilename] = pathCert
		vaultAnnotations["vault.hashicorp.com/agent-inject-template-"+caCertFilename] = generateVaultCATemplate(commonName, altNames, vault)
	}

	return metadata.ReconcileAnnotations(currentAnnotations, vaultAnnotations, vault.Annotations)
}

func podHostNames(instance *rabbitmqv1beta1.RabbitmqCluster) string {
	var altNames strings.Builder
	var i int32
	for i = range ptr.Deref(instance.Spec.Replicas, 1) {
		fmt.Fprintf(&altNames, ",%s-%d.%s.%s", instance.ChildResourceName(stsSuffix), i, instance.ChildResourceName(headlessServiceSuffix), instance.Namespace)
	}
	return strings.TrimPrefix(altNames.String(), ",")
}

func generateVaultTLSTemplate(commonName, altNames string, vaultPath string, ipSans string, tlsAttribute string) string {
	return fmt.Sprintf(`
{{- with secret "%s" "common_name=%s" "alt_names=%s" "ip_sans=%s" -}}
{{ .Data.%s }}
{{- end }}`, vaultPath, commonName, altNames, ipSans, tlsAttribute)
}

func generateVaultCATemplate(commonName, altNames string, vault *rabbitmqv1beta1.VaultSpec) string {
	if vault.TLS.PKIRootPath == "" {
		return generateVaultTLSTemplate(commonName, altNames, vault.TLS.PKIIssuerPath, vault.TLS.IpSans, "issuing_ca")
	} else {
		return fmt.Sprintf(`
{{- with secret "%s" -}}
{{ .Data.certificate }}
{{- end }}`, vault.TLS.PKIRootPath)
	}
}

func generateVaultTLSCertificateTemplate(commonName, altNames string, vault *rabbitmqv1beta1.VaultSpec) string {
	return fmt.Sprintf(`
{{- with secret "%s" "common_name=%s" "alt_names=%s" "ip_sans=%s" -}}
{{ .Data.certificate }}
{{- if .Data.ca_chain -}}
{{- $lastintermediatecertindex := len .Data.ca_chain | subtract 1 -}}
{{ range $index, $cacert := .Data.ca_chain }}
{{ if (lt $index $lastintermediatecertindex) }}
{{ $cacert }}
{{ end }}
{{ end }}
{{- end -}}
{{- end -}}`, vault.TLS.PKIIssuerPath, commonName, altNames, vault.TLS.IpSans)
}

func (builder *StatefulSetBuilder) updateContainerPorts(managementPort, managementTLSPort int32) []corev1.ContainerPort {
	if builder.Instance.DisableNonTLSListeners() {
		return builder.updateContainerPortsOnlyTLSListeners(managementTLSPort)
	}

	ports := []corev1.ContainerPort{
		{
			Name:          "epmd",
			ContainerPort: 4369,
		},
		{
			Name:          "amqp",
			ContainerPort: 5672,
		},
		{
			Name:          "management",
			ContainerPort: managementPort,
		},
		{
			Name:          "prometheus",
			ContainerPort: 15692,
		},
	}

	if builder.Instance.AdditionalPluginEnabled("rabbitmq_mqtt") {
		ports = append(ports, corev1.ContainerPort{
			Name:          "mqtt",
			ContainerPort: 1883,
		})
	}
	if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_mqtt") {
		ports = append(ports, corev1.ContainerPort{
			Name:          "web-mqtt",
			ContainerPort: 15675,
		})
	}
	if builder.Instance.AdditionalPluginEnabled("rabbitmq_stomp") {
		ports = append(ports, corev1.ContainerPort{
			Name:          "stomp",
			ContainerPort: 61613,
		})
	}
	if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_stomp") {
		ports = append(ports, corev1.ContainerPort{
			Name:          "web-stomp",
			ContainerPort: 15674,
		})
	}
	if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_amqp") {
		ports = append(ports, corev1.ContainerPort{
			Name:          "web-amqp",
			ContainerPort: 15678,
		})
	}

	if builder.Instance.StreamNeeded() {
		ports = append(ports, corev1.ContainerPort{
			Name:          "stream",
			ContainerPort: 5552,
		})
	}

	if builder.Instance.TLSEnabled() {
		ports = append(ports, corev1.ContainerPort{
			Name:          "amqps",
			ContainerPort: 5671,
		},
			corev1.ContainerPort{
				Name:          "management-tls",
				ContainerPort: managementTLSPort,
			},
			corev1.ContainerPort{
				Name:          "prometheus-tls",
				ContainerPort: 15691,
			},
		)

		// enable tls ports for plugins
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_mqtt") {
			ports = append(ports, corev1.ContainerPort{
				Name:          "mqtts",
				ContainerPort: 8883,
			})
		}

		if builder.Instance.AdditionalPluginEnabled("rabbitmq_stomp") {
			ports = append(ports, corev1.ContainerPort{
				Name:          "stomps",
				ContainerPort: 61614,
			})
		}

		if builder.Instance.StreamNeeded() {
			ports = append(ports, corev1.ContainerPort{
				Name:          "streams",
				ContainerPort: 5551,
			})
		}

		if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_mqtt") {
			ports = append(ports, corev1.ContainerPort{
				Name:          "web-mqtt-tls",
				ContainerPort: 15676,
			})
		}

		if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_stomp") {
			ports = append(ports, corev1.ContainerPort{
				Name:          "web-stomp-tls",
				ContainerPort: 15673,
			})
		}

		if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_amqp") {
			ports = append(ports, corev1.ContainerPort{
				Name:          "web-amqp-tls",
				ContainerPort: 15677,
			})
		}
	}

	return ports
}

func (builder *StatefulSetBuilder) updateContainerPortsOnlyTLSListeners(managementTLSPort int32) []corev1.ContainerPort {
	ports := []corev1.ContainerPort{
		{
			Name:          "epmd",
			ContainerPort: 4369,
		},
		{
			Name:          "amqps",
			ContainerPort: 5671,
		},
		{
			Name:          "management-tls",
			ContainerPort: managementTLSPort,
		},
		{
			Name:          "prometheus-tls",
			ContainerPort: 15691,
		},
	}

	if builder.Instance.AdditionalPluginEnabled("rabbitmq_mqtt") {
		ports = append(ports, corev1.ContainerPort{
			Name:          "mqtts",
			ContainerPort: 8883,
		})
	}

	if builder.Instance.AdditionalPluginEnabled("rabbitmq_stomp") {
		ports = append(ports, corev1.ContainerPort{
			Name:          "stomps",
			ContainerPort: 61614,
		})
	}

	if builder.Instance.StreamNeeded() {
		ports = append(ports, corev1.ContainerPort{
			Name:          "streams",
			ContainerPort: 5551,
		})
	}

	return ports
}

func (builder *StatefulSetBuilder) defaultTopologySpreadConstraints() []corev1.TopologySpreadConstraint {

	if builder.Instance.DisableDefaultTopologySpreadConstraints() {
		return []corev1.TopologySpreadConstraint{}
	}

	return []corev1.TopologySpreadConstraint{
		{
			MaxSkew: 1,
			// "topology.kubernetes.io/zone" is a well-known label.
			// It is automatically set by kubelet if the cloud provider provides the zone information.
			// See: https://kubernetes.io/docs/reference/kubernetes-api/labels-annotations-taints/#topologykubernetesiozone
			TopologyKey:       "topology.kubernetes.io/zone",
			WhenUnsatisfiable: corev1.ScheduleAnyway,
			LabelSelector: &metav1.LabelSelector{
				MatchLabels: metadata.LabelSelector(builder.Instance.Name),
			},
		},
	}
}

func copyLabelsAnnotations(base *metav1.ObjectMeta, override rabbitmqv1beta1.EmbeddedLabelsAnnotations) {
	if override.Labels != nil {
		base.Labels = mergeMap(base.Labels, override.Labels)
	}

	if override.Annotations != nil {
		base.Annotations = mergeMap(base.Annotations, override.Annotations)
	}
}

// copyObjectMeta copies name, labels, and annotations from a given EmbeddedObjectMeta to a metav1.ObjectMeta
// there is no need to copy the namespace because both PVCs and Pod have to be in the same namespace as its StatefulSet
func copyObjectMeta(base *metav1.ObjectMeta, override rabbitmqv1beta1.EmbeddedObjectMeta) {
	if override.Name != "" {
		base.Name = override.Name
	}

	if override.Labels != nil {
		base.Labels = mergeMap(base.Labels, override.Labels)
	}

	if override.Annotations != nil {
		base.Annotations = mergeMap(base.Annotations, override.Annotations)
	}
}

func mergeMap(base, override map[string]string) map[string]string {
	result := base
	if result == nil {
		result = make(map[string]string)
	}

	maps.Copy(result, override)

	return result
}

func containerRabbitmq(containers []corev1.Container) (int, corev1.Container) {
	for i, container := range containers {
		if container.Name == "rabbitmq" {
			return i, container
		}
	}
	return -1, corev1.Container{}
}
