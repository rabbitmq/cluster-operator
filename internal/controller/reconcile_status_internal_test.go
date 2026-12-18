package controllers

import (
	"context"
	"strings"
	"sync"

	rabbithole "github.com/michaelklishin/rabbit-hole/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	"github.com/rabbitmq/cluster-operator/v2/internal/rabbitmqclient"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("checkQuorumStatus", func() {
	var (
		cluster *rabbitmqv1beta1.RabbitmqCluster
		factory *quorumCheckClientFactory
	)

	BeforeEach(func() {
		cluster = &rabbitmqv1beta1.RabbitmqCluster{Name: "quorum", Namespace: "default"}
		factory = &quorumCheckClientFactory{critical: map[string]bool{"quorum-server-1": true, "quorum-server-2": true}}
	})

	endpointSlice := func(name string, podNames ...string) *discoveryv1.EndpointSlice {
		slice := &discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: cluster.Namespace,
				Labels:    map[string]string{discoveryv1.LabelServiceName: cluster.Name},
			},
			AddressType: discoveryv1.AddressTypeIPv4,
		}
		for _, podName := range podNames {
			slice.Endpoints = append(slice.Endpoints, discoveryv1.Endpoint{
				Addresses: []string{"10.0.0.1"},
				TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: cluster.Namespace, Name: podName},
			})
		}
		return slice
	}

	checkQuorumStatus := func(ctx context.Context, slices ...client.Object) string {
		scheme := runtime.NewScheme()
		Expect(discoveryv1.AddToScheme(scheme)).To(Succeed())
		Expect(rabbitmqv1beta1.AddToScheme(scheme)).To(Succeed())
		r := &RabbitmqClusterReconciler{
			Client:                fake.NewClientBuilder().WithScheme(scheme).WithObjects(slices...).Build(),
			RabbitmqClientFactory: factory,
		}
		return r.checkQuorumStatus(ctx, cluster)
	}

	criticalPods := func(status string) []string {
		Expect(status).To(HavePrefix("quorum-critical: "))
		return strings.Split(strings.TrimPrefix(status, "quorum-critical: "), ", ")
	}

	It("checks the pods in every EndpointSlice of the Service", func(ctx SpecContext) {
		status := checkQuorumStatus(ctx,
			endpointSlice("quorum-a", "quorum-server-0"),
			endpointSlice("quorum-b", "quorum-server-1"),
			endpointSlice("quorum-c", "quorum-server-2"),
		)

		Expect(factory.checkedPods()).To(ConsistOf("quorum-server-0", "quorum-server-1", "quorum-server-2"))
		Expect(criticalPods(status)).To(ConsistOf("quorum-server-1", "quorum-server-2"))
	})

	It("checks a pod listed in more than one EndpointSlice once", func(ctx SpecContext) {
		status := checkQuorumStatus(ctx,
			endpointSlice("quorum-a", "quorum-server-0", "quorum-server-1"),
			endpointSlice("quorum-b", "quorum-server-1", "quorum-server-2"),
		)

		Expect(factory.checkedPods()).To(ConsistOf("quorum-server-0", "quorum-server-1", "quorum-server-2"))
		Expect(criticalPods(status)).To(ConsistOf("quorum-server-1", "quorum-server-2"))
	})
})

// quorumCheckClientFactory returns clients whose quorum health check fails for the pods in critical,
// and records which pods were checked.
type quorumCheckClientFactory struct {
	critical map[string]bool

	mu      sync.Mutex
	checked []string
}

func (f *quorumCheckClientFactory) GetClientForPod(_ context.Context, _ client.Reader, _ *rabbitmqv1beta1.RabbitmqCluster, podName string) (rabbitmqclient.RabbitmqClient, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checked = append(f.checked, podName)
	return &quorumCheckClient{critical: f.critical[podName]}, nil
}

func (f *quorumCheckClientFactory) GetClientForService(_ context.Context, _ client.Reader, _ *rabbitmqv1beta1.RabbitmqCluster) (rabbitmqclient.RabbitmqClient, error) {
	return &quorumCheckClient{}, nil
}

func (f *quorumCheckClientFactory) checkedPods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.checked...)
}

type quorumCheckClient struct {
	critical bool
}

func (c *quorumCheckClient) Overview() (*rabbithole.Overview, error) {
	return &rabbithole.Overview{}, nil
}

func (c *quorumCheckClient) HealthCheckNodeIsQuorumCritical() (rabbithole.HealthCheckStatus, error) {
	if c.critical {
		return rabbithole.HealthCheckStatus{Status: "failed", Reason: "node is quorum critical"}, nil
	}
	return rabbithole.HealthCheckStatus{Status: "ok"}, nil
}

func (c *quorumCheckClient) ListDeprecatedFeaturesUsed() ([]rabbithole.DeprecatedFeature, error) {
	return nil, nil
}
