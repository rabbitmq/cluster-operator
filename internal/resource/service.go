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
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/strategicpatch"

	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"github.com/rabbitmq/cluster-operator/v2/internal/metadata"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	ServiceSuffix = ""
)

type ServiceBuilder struct {
	*RabbitmqResourceBuilder
}

func (builder *RabbitmqResourceBuilder) Service() *ServiceBuilder {
	return &ServiceBuilder{builder}
}

func (builder *ServiceBuilder) Build() (client.Object, error) {
	return &corev1.Service{
		Name:      builder.Instance.ChildResourceName(ServiceSuffix),
		Namespace: builder.Instance.Namespace,
	}, nil
}

func (builder *ServiceBuilder) UpdateMayRequireStsRecreate() bool {
	return false
}

func (builder *ServiceBuilder) Update(object client.Object) error {
	service := object.(*corev1.Service)
	builder.setAnnotations(service)
	service.Labels = metadata.GetLabels(builder.Instance.Name, builder.Instance.Labels)

	if builder.Instance.Spec.Service.Labels != nil {
		for k, v := range builder.Instance.Spec.Service.Labels {
			if _, exists := service.Labels[k]; !exists {
				service.Labels[k] = v
			}
		}
	}

	service.Spec.Type = builder.Instance.Spec.Service.Type
	service.Spec.Selector = metadata.LabelSelector(builder.Instance.Name)
	service.Spec.IPFamilyPolicy = builder.Instance.Spec.Service.IPFamilyPolicy

	existingPorts := service.Spec.Ports
	updatedPorts, err := builder.updatePorts(existingPorts)
	if err != nil {
		return err
	}
	service.Spec.Ports = updatedPorts

	if builder.Instance.Spec.Override.Service != nil {
		if err := applySvcOverride(service, builder.Instance.Spec.Override.Service); err != nil {
			return fmt.Errorf("failed applying Service override: %w", err)
		}
	}

	// Preserve allocations only after overrides have determined the desired ports and type.
	if service.Spec.Type == corev1.ServiceTypeNodePort || service.Spec.Type == corev1.ServiceTypeLoadBalancer {
		type nodePortKey struct {
			protocol corev1.Protocol
			port     int32
		}
		explicitNodePorts := make(map[nodePortKey]bool)
		for _, port := range service.Spec.Ports {
			if port.NodePort != 0 {
				explicitNodePorts[nodePortKey{servicePortProtocol(port), port.NodePort}] = true
			}
		}
		for i := range service.Spec.Ports {
			port := &service.Spec.Ports[i]
			if port.NodePort != 0 {
				continue
			}
			for _, existingPort := range existingPorts {
				key := nodePortKey{servicePortProtocol(existingPort), existingPort.NodePort}
				if port.Port == existingPort.Port && servicePortProtocol(*port) == key.protocol && !explicitNodePorts[key] {
					port.NodePort = existingPort.NodePort
					break
				}
			}
		}
	}

	if err := controllerutil.SetControllerReference(builder.Instance, service, builder.Scheme); err != nil {
		return fmt.Errorf("failed setting controller reference: %w", err)
	}

	return nil
}

func servicePortProtocol(port corev1.ServicePort) corev1.Protocol {
	if port.Protocol == "" {
		return corev1.ProtocolTCP
	}
	return port.Protocol
}

func applySvcOverride(svc *corev1.Service, override *rabbitmqv1beta1.Service) error {
	if override.EmbeddedLabelsAnnotations != nil {
		copyLabelsAnnotations(&svc.ObjectMeta, *override.EmbeddedLabelsAnnotations)
	}

	if override.Spec != nil {
		originalSvcSpec, err := json.Marshal(svc.Spec)
		if err != nil {
			return fmt.Errorf("error marshalling Service Spec: %w", err)
		}

		patch, err := json.Marshal(override.Spec)
		if err != nil {
			return fmt.Errorf("error marshalling Service Spec override: %w", err)
		}

		patchedJSON, err := strategicpatch.StrategicMergePatch(originalSvcSpec, patch, corev1.ServiceSpec{})
		if err != nil {
			return fmt.Errorf("error patching Service Spec: %w", err)
		}

		patchedSvcSpec := corev1.ServiceSpec{}
		err = json.Unmarshal(patchedJSON, &patchedSvcSpec)
		if err != nil {
			return fmt.Errorf("error unmarshalling patched Service Spec: %w", err)
		}
		svc.Spec = patchedSvcSpec
	}

	return nil
}

func (builder *ServiceBuilder) generateServicePortsMap() (map[string]corev1.ServicePort, error) {
	servicePortsMap := make(map[string]corev1.ServicePort, 7)

	// The Service keeps exposing the default management ports and forwards them to the
	// listener ports configured in additionalConfig.
	managementPort, managementTLSPort, err := ManagementPorts(builder.Instance.Spec.Rabbitmq.AdditionalConfig)
	if err != nil {
		return nil, err
	}

	if !builder.Instance.DisableNonTLSListeners() {
		servicePortsMap["amqp"] = corev1.ServicePort{
			Protocol:    corev1.ProtocolTCP,
			Port:        5672,
			TargetPort:  intstr.FromInt(5672),
			Name:        "amqp",
			AppProtocol: new("amqp"),
		}

		servicePortsMap["management"] = corev1.ServicePort{
			Protocol:    corev1.ProtocolTCP,
			Port:        defaultManagementPort,
			TargetPort:  intstr.FromInt32(managementPort),
			Name:        "management",
			AppProtocol: new("http"),
		}

		if builder.Instance.AdditionalPluginEnabled("rabbitmq_mqtt") {
			servicePortsMap["mqtt"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        1883,
				TargetPort:  intstr.FromInt(1883),
				Name:        "mqtt",
				AppProtocol: new("mqtt"),
			}
		}
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_mqtt") {
			servicePortsMap["web-mqtt"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        15675,
				TargetPort:  intstr.FromInt(15675),
				Name:        "web-mqtt",
				AppProtocol: new("http"),
			}
		}
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_stomp") {
			servicePortsMap["stomp"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        61613,
				TargetPort:  intstr.FromInt(61613),
				Name:        "stomp",
				AppProtocol: new("stomp.github.io/stomp"),
			}
		}
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_stomp") {
			servicePortsMap["web-stomp"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        15674,
				TargetPort:  intstr.FromInt(15674),
				Name:        "web-stomp",
				AppProtocol: new("http"),
			}
		}
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_amqp") {
			servicePortsMap["web-amqp"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        15678,
				TargetPort:  intstr.FromInt(15678),
				Name:        "web-amqp",
				AppProtocol: new("http"),
			}
		}

		if builder.Instance.StreamNeeded() {
			servicePortsMap["stream"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        5552,
				TargetPort:  intstr.FromInt(5552),
				Name:        "stream",
				AppProtocol: new("rabbitmq.com/stream"),
			}
		}
	}

	if builder.Instance.TLSEnabled() {
		servicePortsMap["amqps"] = corev1.ServicePort{
			Protocol:    corev1.ProtocolTCP,
			Port:        5671,
			TargetPort:  intstr.FromInt(5671),
			Name:        "amqps",
			AppProtocol: new("amqps"),
		}
		servicePortsMap["management-tls"] = corev1.ServicePort{
			Protocol:    corev1.ProtocolTCP,
			Port:        defaultManagementTLSPort,
			TargetPort:  intstr.FromInt32(managementTLSPort),
			Name:        "management-tls",
			AppProtocol: new("https"),
		}
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_stomp") {
			servicePortsMap["stomps"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        61614,
				Name:        "stomps",
				TargetPort:  intstr.FromInt(61614),
				AppProtocol: new("stomp.github.io/stomp-tls"),
			}
		}
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_mqtt") {
			servicePortsMap["mqtts"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        8883,
				Name:        "mqtts",
				TargetPort:  intstr.FromInt(8883),
				AppProtocol: new("mqtts"),
			}
		}
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_stomp") {
			servicePortsMap["web-stomp-tls"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        15673,
				Name:        "web-stomp-tls",
				TargetPort:  intstr.FromInt(15673),
				AppProtocol: new("https"),
			}
		}
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_mqtt") {
			servicePortsMap["web-mqtt-tls"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        15676,
				Name:        "web-mqtt-tls",
				TargetPort:  intstr.FromInt(15676),
				AppProtocol: new("https"),
			}
		}
		if builder.Instance.AdditionalPluginEnabled("rabbitmq_web_amqp") {
			servicePortsMap["web-amqp-tls"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        15677,
				Name:        "web-amqp-tls",
				TargetPort:  intstr.FromInt(15677),
				AppProtocol: new("https"),
			}
		}
		if builder.Instance.StreamNeeded() {
			servicePortsMap["streams"] = corev1.ServicePort{
				Protocol:    corev1.ProtocolTCP,
				Port:        5551,
				Name:        "streams",
				TargetPort:  intstr.FromInt(5551),
				AppProtocol: new("rabbitmq.com/stream-tls"),
			}
		}

		// We expose either 15692 or 15691 in the Service, but not both.
		// If we exposed both ports, a ServiceMonitor selecting all RabbitMQ pods and
		// 15692 as well as 15691 ports would end up in scraping the same RabbitMQ node twice
		// doubling the number of nodes showing up in Grafana because the
		// 'instance' label consists of "<host>:<port>".
		servicePortsMap["prometheus-tls"] = corev1.ServicePort{
			Protocol:    corev1.ProtocolTCP,
			Port:        15691,
			TargetPort:  intstr.FromInt(15691),
			Name:        "prometheus-tls",
			AppProtocol: new("prometheus.io/metric-tls"),
		}
	} else {
		servicePortsMap["prometheus"] = corev1.ServicePort{
			Protocol:    corev1.ProtocolTCP,
			Port:        15692,
			TargetPort:  intstr.FromInt(15692),
			Name:        "prometheus",
			AppProtocol: new("prometheus.io/metrics"),
		}
	}

	return servicePortsMap, nil
}

func (builder *ServiceBuilder) updatePorts(servicePorts []corev1.ServicePort) ([]corev1.ServicePort, error) {
	servicePortsMap, err := builder.generateServicePortsMap()
	if err != nil {
		return nil, err
	}
	var updatedServicePorts []corev1.ServicePort

	for _, servicePort := range servicePorts {
		if value, exists := servicePortsMap[servicePort.Name]; exists {
			updatedServicePorts = append(updatedServicePorts, value)
			delete(servicePortsMap, servicePort.Name)
		}
	}

	for _, value := range servicePortsMap {
		updatedServicePorts = append(updatedServicePorts, value)
	}

	return updatedServicePorts, nil
}

func (builder *ServiceBuilder) setAnnotations(service *corev1.Service) {
	if builder.Instance.Spec.Service.Annotations != nil {
		service.Annotations = metadata.ReconcileAnnotations(metadata.ReconcileAndFilterAnnotations(service.Annotations, builder.Instance.Annotations), builder.Instance.Spec.Service.Annotations)
	} else {
		service.Annotations = metadata.ReconcileAndFilterAnnotations(service.Annotations, builder.Instance.Annotations)
	}
}
