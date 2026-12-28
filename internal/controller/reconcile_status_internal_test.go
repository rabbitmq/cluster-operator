/*
RabbitMQ Cluster Operator

Copyright 2026 Broadcom, Inc. All Rights Reserved.

This product is licensed to you under the Mozilla Public license, Version 2.0 (the "License").  You may not use this product except in compliance with the Mozilla Public License.

This product may include a number of subcomponents with separate copyright notices and License terms. Your use of these subcomponents is subject to the terms and conditions of the subcomponent's license, as noted in the LICENSE file.
*/

package controllers

import (
	"context"

	rabbithole "github.com/michaelklishin/rabbit-hole/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"github.com/rabbitmq/cluster-operator/v2/internal/rabbitmqclient"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type quorumCriticalClient struct {
	rabbitmqclient.RabbitmqClient
}

func (quorumCriticalClient) HealthCheckNodeIsQuorumCritical() (rabbithole.HealthCheckStatus, error) {
	return rabbithole.HealthCheckStatus{Status: "failed"}, nil
}

type quorumCriticalClientFactory struct {
	rabbitmqclient.RabbitmqClientFactory
}

func (quorumCriticalClientFactory) GetClientForPod(context.Context, client.Reader, *rabbitmqv1beta1.RabbitmqCluster, string) (rabbitmqclient.RabbitmqClient, error) {
	return quorumCriticalClient{}, nil
}

var _ = Describe("checkQuorumStatus", func() {
	It("lists the quorum critical pods in a stable order", func(ctx SpecContext) {
		scheme := runtime.NewScheme()
		Expect(discoveryv1.AddToScheme(scheme)).To(Succeed())

		cluster := &rabbitmqv1beta1.RabbitmqCluster{Name: "rmq", Namespace: metav1.NamespaceDefault}
		endpointSlice := &discoveryv1.EndpointSlice{
			Name:      "rmq-abcde",
			Namespace: cluster.Namespace,
			Labels:    map[string]string{discoveryv1.LabelServiceName: "rmq"},
			Endpoints: []discoveryv1.Endpoint{
				{Hostname: new("rmq-server-2")},
				{Hostname: new("rmq-server-0")},
				{Hostname: new("rmq-server-1")},
			},
		}
		reconciler := &RabbitmqClusterReconciler{
			Client:                fake.NewClientBuilder().WithScheme(scheme).WithObjects(endpointSlice).Build(),
			RabbitmqClientFactory: quorumCriticalClientFactory{},
		}

		// The nodes are checked concurrently, so repeat the check to get the results in different orders
		for range 50 {
			Expect(reconciler.checkQuorumStatus(ctx, cluster)).To(Equal("quorum-critical: rmq-server-0, rmq-server-1, rmq-server-2"))
		}
	})
})
