package controllers

import (
	"context"
	"reflect"
	"testing"

	"github.com/go-logr/logr"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"github.com/rabbitmq/cluster-operator/v2/internal/resource"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

type recordedFeatureFlagCommands struct {
	commands [][]string
}

func (e *recordedFeatureFlagCommands) Exec(_ *kubernetes.Clientset, _ *rest.Config, _, _, _ string, command ...string) (string, string, error) {
	e.commands = append(e.commands, command)
	return "", "", nil
}

func TestFeatureFlagsForCreatedStatefulSet(t *testing.T) {
	for _, tt := range []struct {
		name               string
		observedGeneration int64
		autoEnable         bool
		wantMarker         bool
		wantCommand        bool
	}{
		{name: "initial cluster", wantMarker: true, wantCommand: true},
		{name: "established cluster after PVC resize", observedGeneration: 1},
		{name: "established cluster opted in", observedGeneration: 1, autoEnable: true, wantCommand: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			for _, addToScheme := range []func(*runtime.Scheme) error{appsv1.AddToScheme, corev1.AddToScheme, rabbitmqv1beta1.AddToScheme} {
				if err := addToScheme(scheme); err != nil {
					t.Fatal(err)
				}
			}

			cluster := &rabbitmqv1beta1.RabbitmqCluster{
				Name:      "rabbitmq",
				Namespace: "default",
				Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
					Replicas:                  ptr.To(int32(1)),
					AutoEnableAllFeatureFlags: tt.autoEnable,
				},
				Status: rabbitmqv1beta1.RabbitmqClusterStatus{ObservedGeneration: tt.observedGeneration},
			}
			// Simulate the state after CreateOrUpdate recreated the StatefulSet and
			// the broker became ready. A PVC resize also returns OperationResultCreated.
			sts := &appsv1.StatefulSet{
				Name:      cluster.ChildResourceName("server"),
				Namespace: cluster.Namespace,
				Spec:      appsv1.StatefulSetSpec{Replicas: ptr.To(int32(1))},
				Status:    appsv1.StatefulSetStatus{ReadyReplicas: 1},
			}
			plugins := &corev1.ConfigMap{Name: cluster.ChildResourceName(resource.PluginsConfigName), Namespace: cluster.Namespace}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sts, plugins).Build()
			executor := &recordedFeatureFlagCommands{}
			reconciler := &RabbitmqClusterReconciler{Client: c, PodExecutor: executor}
			if err := reconciler.annotateIfNeeded(ctx, logr.Discard(), &resource.StatefulSetBuilder{}, controllerutil.OperationResultCreated, cluster); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, client.ObjectKeyFromObject(sts), sts); err != nil {
				t.Fatal(err)
			}
			if got := sts.Annotations[stsCreateAnnotation] != ""; got != tt.wantMarker {
				t.Errorf("createdAt annotation present = %v, want %v", got, tt.wantMarker)
			}
			if requeue, err := reconciler.runRabbitmqCLICommandsIfAnnotated(ctx, cluster); err != nil || requeue != 0 {
				t.Fatalf("unexpected CLI reconciliation result: requeue=%v, err=%v", requeue, err)
			}
			var want [][]string
			if tt.wantCommand {
				want = [][]string{{"bash", "-c", "rabbitmqctl enable_feature_flag all"}}
			}
			if !reflect.DeepEqual(executor.commands, want) {
				t.Errorf("commands = %v, want %v", executor.commands, want)
			}
		})
	}
}
