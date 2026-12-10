#!/bin/bash

pushd "$(mktemp -d)" || exit 1

set -x
kubectl exec import-definitions-server-0 -c rabbitmq -- rabbitmqctl \
	--formatter json --vhost hello-world list_queues &> queues.json

queues="$(jq -c '[.[].name]' queues.json)"
[[ "$queues" == '["cq1","qq1"]' || "$queues" == '["qq1","cq1"]' ]] || exit 2

popd || exit 1

