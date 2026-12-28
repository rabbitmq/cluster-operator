/*
RabbitMQ Cluster Operator

Copyright 2026 Broadcom, Inc. All Rights Reserved.

This product is licensed to you under the Mozilla Public license, Version 2.0 (the "License").  You may not use this product except in compliance with the Mozilla Public License.

This product may include a number of subcomponents with separate copyright notices and License terms. Your use of these subcomponents is subject to the terms and conditions of the subcomponent's license, as noted in the LICENSE file.
*/

package controllers

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"github.com/rabbitmq/cluster-operator/v2/internal/resource"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func TestRestartStatefulSetIfNeededComparesTimestamps(t *testing.T) {
	const restartedAt = "2026-11-29T10:56:19Z"
	for _, tc := range []struct {
		name        string
		confUpdated string
		wantRestart bool
	}{
		{name: "restart stamped in the same second as the config update", confUpdated: restartedAt, wantRestart: false},
		{name: "config updated after the last restart", confUpdated: "2026-11-29T10:56:20Z", wantRestart: true},
		{name: "config annotation that is not a timestamp", confUpdated: "", wantRestart: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, rabbitmqv1beta1.AddToScheme} {
				if err := add(scheme); err != nil {
					t.Fatal(err)
				}
			}
			rmq := &rabbitmqv1beta1.RabbitmqCluster{ObjectMeta: metav1.ObjectMeta{Name: "test-cluster", Namespace: "ns"}}
			serverConf := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Name: "test-cluster-server-conf", Namespace: "ns",
				Annotations: map[string]string{serverConfAnnotation: tc.confUpdated},
			}}
			sts := &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{Name: "test-cluster-server", Namespace: "ns"},
				Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{stsRestartAnnotation: restartedAt},
				}}},
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rmq, serverConf, sts).Build()
			r := &RabbitmqClusterReconciler{Client: c, APIReader: c, Scheme: scheme, Recorder: record.NewFakeRecorder(10)}

			ctx := context.Background()
			if _, err := r.restartStatefulSetIfNeeded(ctx, logr.Discard(), rmq); err != nil {
				t.Fatal(err)
			}

			got := &appsv1.StatefulSet{}
			if err := c.Get(ctx, client.ObjectKeyFromObject(sts), got); err != nil {
				t.Fatal(err)
			}
			restarted := got.Spec.Template.Annotations[stsRestartAnnotation] != restartedAt
			if restarted != tc.wantRestart {
				t.Fatalf("restarted = %v, want %v (%s = %q)", restarted, tc.wantRestart, stsRestartAnnotation, got.Spec.Template.Annotations[stsRestartAnnotation])
			}
		})
	}
}

func TestRestartStatefulSetIfNeededAfterConfigUpdateInSameSecond(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, rabbitmqv1beta1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	rmq := &rabbitmqv1beta1.RabbitmqCluster{ObjectMeta: metav1.ObjectMeta{Name: "test-cluster", Namespace: "ns"}}
	serverConf := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "test-cluster-server-conf", Namespace: "ns"}}
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "test-cluster-server", Namespace: "ns"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rmq, serverConf, sts).Build()
	r := &RabbitmqClusterReconciler{Client: c, APIReader: c, Scheme: scheme, Recorder: record.NewFakeRecorder(10)}
	ctx := context.Background()
	builder := &resource.ServerConfigMapBuilder{UpdateRequiresStsRestart: true}

	restartedAt := func() string {
		got := &appsv1.StatefulSet{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(sts), got); err != nil {
			t.Fatal(err)
		}
		return got.Spec.Template.Annotations[stsRestartAnnotation]
	}
	updateConfigAndRestart := func() {
		if err := r.annotateIfNeeded(ctx, logr.Discard(), builder, controllerutil.OperationResultUpdated, rmq); err != nil {
			t.Fatal(err)
		}
		if _, err := r.restartStatefulSetIfNeeded(ctx, logr.Discard(), rmq); err != nil {
			t.Fatal(err)
		}
	}

	updateConfigAndRestart()
	first := restartedAt()
	if first == "" {
		t.Fatal("expected the first config update to restart the StatefulSet")
	}
	updateConfigAndRestart()
	if second := restartedAt(); second == first {
		t.Fatalf("expected a config update after the restart to restart the StatefulSet again, %s stayed %q", stsRestartAnnotation, second)
	}
}
