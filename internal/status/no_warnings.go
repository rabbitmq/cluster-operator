// RabbitMQ Cluster Operator
//
// Copyright 2020 VMware, Inc. All Rights Reserved.
//
// This product is licensed to you under the Mozilla Public license, Version 2.0 (the "License").  You may not use this product except in compliance with the Mozilla Public License.
//
// This product may include a number of subcomponents with separate copyright notices and license terms. Your use of these subcomponents is subject to the terms and conditions of the subcomponent's license, as noted in the LICENSE file.
//

package status

import (
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func NoWarningsCondition(resources []runtime.Object, oldCondition *RabbitmqClusterCondition) RabbitmqClusterCondition {
	condition := newRabbitmqClusterCondition(NoWarnings)
	if oldCondition != nil {
		condition.LastTransitionTime = oldCondition.LastTransitionTime
	}

	for _, res := range resources {
		switch resource := res.(type) {
		case *appsv1.StatefulSet:
			if resource == nil {
				condition.Status = corev1.ConditionUnknown
				condition.Reason = "MissingStatefulSet"
				condition.Message = "Could not find StatefulSet"
				goto assignLastTransitionTime
			}

			for _, container := range resource.Spec.Template.Spec.Containers {
				if container.Name != "rabbitmq" {
					continue
				}
				limitMemory := container.Resources.Limits["memory"]
				requestMemory := container.Resources.Requests["memory"]
				if (!limitMemory.IsZero() && !requestMemory.IsZero()) && !equality.Semantic.DeepEqual(limitMemory, requestMemory) {
					condition.Status = corev1.ConditionFalse
					condition.Reason = "MemoryRequestAndLimitDifferent"
					condition.Message = "RabbitMQ container memory resource request and limit must be equal"
					goto assignLastTransitionTime
				}
			}

			condition.Status = corev1.ConditionTrue
			condition.Reason = "NoWarnings"
		}
	}

assignLastTransitionTime:
	if oldCondition == nil || oldCondition.Status != condition.Status {
		condition.LastTransitionTime = metav1.Time{
			Time: time.Now(),
		}
	}

	return condition
}
