package resource_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	rabbitmqv1beta1 "github.com/rabbitmq/cluster-operator/v2/api/v1beta1"
	rmqresource "github.com/rabbitmq/cluster-operator/v2/internal/resource"
)

var _ = Describe("ManagementPathPrefix", func() {
	prefixFor := func(additionalConfig, advancedConfig string) (string, error) {
		return rmqresource.ManagementPathPrefix(rabbitmqv1beta1.RabbitmqClusterConfigurationSpec{
			AdditionalConfig: additionalConfig,
			AdvancedConfig:   advancedConfig,
		})
	}

	It("returns an empty prefix when nothing is configured", func() {
		Expect(prefixFor("", "")).To(Equal(""))
	})

	DescribeTable("reads path_prefix from advancedConfig",
		func(advancedConfig, expected string) {
			Expect(prefixFor("", advancedConfig)).To(Equal(expected))
		},
		Entry("string", `[{rabbitmq_management, [{path_prefix, "/advanced"}]}].`, "/advanced"),
		Entry("binary", `[{rabbitmq_management, [{path_prefix, <<"/advanced">>}]}].`, "/advanced"),
		Entry("utf8 binary", `[{rabbitmq_management, [{path_prefix, <<"/advanced"/utf8>>}]}].`, "/advanced"),
		Entry("no leading slash", `[{rabbitmq_management, [{path_prefix, "advanced"}]}].`, "/advanced"),
		Entry("trailing slash", `[{rabbitmq_management, [{path_prefix, "/advanced/"}]}].`, "/advanced"),
		Entry("quoted atoms", `[{'rabbitmq_management', [{'path_prefix', "/advanced"}]}].`, "/advanced"),
		Entry("adjacent string literals", `[{rabbitmq_management, [{path_prefix, "/adv" "anced"}]}].`, "/advanced"),
		Entry("no final full stop", `[{rabbitmq_management, [{path_prefix, "/advanced"}]}]`, "/advanced"),
		Entry("last value wins", `[{rabbitmq_management, [{path_prefix, "/first"}, {path_prefix, "/second"}]}].`, "/second"),
		Entry("among other applications and settings", `
%% Advanced settings
[
  {rabbit, [
    {tcp_listen_options, [{backlog, 128}, {nodelay, true}]},
    {consumer_timeout, 1_800_000},
    {credit_flow_default_credit, {400, 200}},
    {cluster_name, <<"my-cluster">>}
  ]},
  {rabbitmq_management, [
    {listener, [{port, 15672}, {ssl, false}]}, % inline comment
    {cors_allow_origins, ["*"]},
    {sample_retention_policies, [{global, [{605, 5}, {3660, 60}]}]},
    {path_prefix, "/advanced"},
    {rates_mode, basic}
  ]},
  {ssl, [{versions, ['tlsv1.3']}]},
  {rabbitmq_auth_backend_ldap, [{ssl_options, [
    {customize_hostname_check, [{match_fun, public_key:pkix_verify_hostname_match_fun(https)}]},
    {verify_fun, fun my_module:verify/3}
  ]}]},
  {rabbitmq_shovel, [{shovels, [{my_shovel, [{prefetch_count, 1.5e3}, {ack_mode, 'on-confirm'}, {mask, 16#ff}, {opts, #{key => -1}}, {bits, <<1:8, "x">>}, {c, $a}, {nl, $\n}]}]}]}
].`, "/advanced"),
	)

	DescribeTable("ignores path_prefix that does not belong to rabbitmq_management",
		func(advancedConfig string) {
			Expect(prefixFor("", advancedConfig)).To(Equal(""))
		},
		Entry("other application", `[{rabbitmq_web_stomp, [{path_prefix, "/other"}]}].`),
		Entry("commented out", `[{rabbitmq_management, [ %{path_prefix, "/commented"}
		]}].`),
		Entry("nested deeper", `[{rabbitmq_management, [{listener, [{path_prefix, "/nested"}]}]}].`),
	)

	It("uses advancedConfig over additionalConfig, as RabbitMQ does", func() {
		Expect(prefixFor("management.path_prefix = /additional",
			`[{rabbitmq_management, [{path_prefix, "/advanced"}]}].`)).To(Equal("/advanced"))
	})

	It("lets an empty path_prefix in advancedConfig clear the additionalConfig prefix, as RabbitMQ does", func() {
		Expect(prefixFor("management.path_prefix = /additional",
			`[{rabbitmq_management, [{path_prefix, ""}]}].`)).To(Equal(""))
	})

	It("falls back to additionalConfig when advancedConfig has no path_prefix", func() {
		Expect(prefixFor("management.path_prefix = /additional",
			`[{rabbitmq_management, [{rates_mode, basic}]}].`)).To(Equal("/additional"))
	})

	It("ignores an advancedConfig it cannot parse when it does not mention path_prefix", func() {
		Expect(prefixFor("management.path_prefix = /additional", `[{rabbit, [{a, 1}}].`)).To(Equal("/additional"))
	})

	It("errors when an advancedConfig that mentions path_prefix cannot be parsed", func() {
		_, err := prefixFor("", `[{rabbitmq_management, [{path_prefix, "/advanced"}]`)
		Expect(err).To(MatchError(ContainSubstring("failed to parse spec.rabbitmq.advancedConfig")))
	})

	It("errors when additionalConfig cannot be parsed", func() {
		_, err := prefixFor(" = invalid", "")
		Expect(err).To(MatchError(ContainSubstring("failed to load spec.rabbitmq.additionalConfig")))
	})
})
