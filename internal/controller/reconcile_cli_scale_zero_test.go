package controllers_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	controllers "github.com/rabbitmq/cluster-operator/v2/internal/controller"
	"github.com/rabbitmq/cluster-operator/v2/internal/status"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	runtimeClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

var _ = Describe("Reconcile CLI at zero replicas", Label("integration"), func() {
	It("skips pod commands and reports successful reconciliation", func(ctx SpecContext) {
		// Run reconciliation directly so the shared controller cannot execute commands for this cluster.
		env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}}
		cfg, err := env.Start()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(env.Stop()).To(Succeed()) })

		s := runtime.NewScheme()
		Expect(scheme.AddToScheme(s)).To(Succeed())
		Expect(rabbitmqv1beta1.AddToScheme(s)).To(Succeed())
		c, err := runtimeClient.New(cfg, runtimeClient.Options{Scheme: s})
		Expect(err).NotTo(HaveOccurred())
		clientset, err := kubernetes.NewForConfig(cfg)
		Expect(err).NotTo(HaveOccurred())

		cluster := &rabbitmqv1beta1.RabbitmqCluster{
			Name:      "scaled-to-zero",
			Namespace: "default",
			Spec: rabbitmqv1beta1.RabbitmqClusterSpec{
				Image:                     defaultRabbitmqImage,
				Replicas:                  new(int32(1)),
				AutoEnableAllFeatureFlags: true,
			},
		}
		Expect(c.Create(ctx, cluster)).To(Succeed())

		executor := &fakePodExecutor{}
		r := &controllers.RabbitmqClusterReconciler{
			Client:                c,
			APIReader:             c,
			Clientset:             clientset,
			Scheme:                s,
			Recorder:              record.NewFakeRecorder(100),
			PodExecutor:           executor,
			RabbitmqClientFactory: &fakeRabbitmqClientFactory{},
		}
		key := runtimeClient.ObjectKeyFromObject(cluster)
		request := ctrl.Request{NamespacedName: key}
		_, err = r.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Get(ctx, key, cluster)).To(Succeed())
		cluster.Spec.Replicas = new(int32(0))
		Expect(c.Update(ctx, cluster)).To(Succeed())

		result, err := r.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(Equal(ctrl.Result{}))
		Expect(executor.ExecutedCommands()).To(BeEmpty())
		Expect(c.Get(ctx, key, cluster)).To(Succeed())
		Expect(cluster.Status.Conditions).To(ContainElement(And(
			HaveField("Type", status.ReconcileSuccess),
			HaveField("Status", corev1.ConditionTrue),
		)))
	})
})
