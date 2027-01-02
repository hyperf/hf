SHELL := /bin/bash

.PHONY: check workspace test verify dependencies generate live release-check acceptance preview components components-php orm web web-php jobs jobs-php jobs-live jobs-brokers services services-php services-live services-nacos services-consul observe observe-live config-centers extensions extensions-live extensions-php starter starter-live starter-image contracts contracts-live
check:
	bash .github/checks/core/check.sh
workspace:
	bash .github/checks/core/check.sh workspace
test:
	bash .github/checks/core/check.sh core
	bash .github/checks/core/check.sh adapters
verify:
	bash .github/checks/core/check.sh static
dependencies:
	bash .github/checks/core/dependencies.sh

.PHONY: history handbook skills skills-orders test-refunds test-outbox test-order-flow test-app-compat
history:
	python3 -B .github/checks/history/replay-history.py
handbook:
	bash .github/checks/core/verify-handbook.sh "$(HF_DOCS)" "$(HF_DOCS_SHA)"
skills:
	python3 -B .github/checks/skills/examples.py
	bash .github/checks/skills/skills-lifecycle.sh
	bash .github/checks/skills/skills-scenarios.sh
skills-orders:
	bash .github/checks/skills/skills-orders.sh
test-refunds:
	python3 -B .github/checks/application/refunds.py
test-outbox:
	bash .github/checks/application/durable.sh
test-order-flow:
	bash .github/checks/application/durable.sh orders
test-app-compat:
	bash .github/checks/cli/check-app-compat.sh "$(HF_BASE)"
generate:
	go run ./cmd/hf generate .
live:
	bash .github/checks/core/live.sh
release-check:
	bash .github/checks/core/check.sh release
acceptance:
	bash .github/checks/core/acceptance.sh
preview:
	bash .github/checks/cli/cli-dist.sh
components:
	bash .github/checks/application/foundation-check.sh core
components-php:
	bash .github/checks/application/foundation-check.sh php
orm:
	bash .github/checks/data/orm-check.sh core
	bash .github/checks/data/migrations-check.sh core
web:
	bash .github/checks/application/web-check.sh core
	bash .github/checks/application/web-check.sh demo
web-php:
	bash .github/checks/application/web-check.sh php
jobs:
	bash .github/checks/messaging/jobs-check.sh core
	bash .github/checks/messaging/jobs-demo.sh
jobs-php:
	bash .github/checks/messaging/jobs-check.sh php
jobs-live:
	bash .github/checks/messaging/jobs-check.sh live
jobs-brokers:
	bash .github/checks/messaging/jobs-brokers.sh
services:
	bash .github/checks/services/services-check.sh core
	bash .github/checks/services/services-demo.sh
services-php:
	bash .github/checks/services/services-check.sh php
	bash .github/checks/services/services-check.sh interop
services-live:
	bash .github/checks/services/services-check.sh grpc
services-nacos:
	bash .github/checks/services/services-check.sh nacos
services-consul:
	bash .github/checks/services/services-check.sh consul

.PHONY: consul-interop nacos-interop
consul-interop nacos-interop:
	bash .github/checks/services/rpc-php-runtime.sh bash .github/checks/services/registry-interop.sh $(@:-interop=)

.PHONY: orders-interop
orders-interop:
	bash .github/checks/services/rpc-php-runtime.sh bash .github/checks/services/registry-discovery-nacos.sh bash .github/checks/services/orders-interop.sh
	bash .github/checks/services/telemetry.sh core

.PHONY: multiplex-interop
multiplex-interop:
	bash .github/checks/services/protocols-interop.sh multiplex

observe:
	bash .github/checks/services/observe-check.sh core
	bash .github/checks/services/observe-demo.sh
observe-live:
	bash .github/checks/services/observe-check.sh live
config-centers:
	bash .github/checks/services/observe-centers.sh

extensions:
	bash .github/checks/application/extensions-core.sh
	bash .github/checks/application/extensions-demo.sh
extensions-live:
	bash .github/checks/application/extensions-shop.sh
extensions-php:
	bash .github/checks/application/extensions-php.sh
starter:
	bash .github/checks/application/starter-core.sh
	bash .github/checks/application/starter-demo.sh
starter-live:
	bash .github/checks/application/starter-live.sh
starter-image:
	bash .github/checks/application/starter-image.sh
contracts:
	bash .github/checks/application/contracts-core.sh
	bash .github/checks/application/contracts-demo.sh
contracts-live:
	bash .github/checks/application/contracts-live.sh

.PHONY: stability stability-live soak
stability:
	bash .github/checks/core/stability-core.sh
	M18_RACE=1 bash .github/checks/core/soak.sh
stability-live:
	bash .github/checks/core/stability-queue.sh
	bash .github/checks/core/stability-deploy.sh
soak:
	M18_SECONDS=10 M18_ROUNDS=10 bash .github/checks/core/soak.sh

.PHONY: test-component-examples
test-component-examples:
	bash .github/checks/application/component-examples.sh

.PHONY: test-aop test-aop-clients
test-aop:
	GOWORK=off GOTOOLCHAIN=local go test -race -count=1 -mod=readonly ./weaving ./internal/aopcompiler
	GOWORK=off GOTOOLCHAIN=local go test -race -count=1 -mod=readonly -run '^(TestAOP|TestToolHelp|TestListToolCommands)' ./cmd/hf
test-aop-clients:
	bash .github/checks/application/check-aop-clients.sh

.PHONY: annotations annotations-redis
annotations:
	python3 -B .github/checks/application/check-annotations.py --current
	python3 -B .github/checks/application/annotation-sources.py
	bash .github/checks/application/annotations-php.sh
	bash .github/checks/application/annotations-go.sh core
annotations-redis:
	bash .github/checks/application/annotations-go.sh redis

.PHONY: parity parity-audit parity-php
parity:
	bash .github/checks/application/parity-core.sh
	bash .github/checks/application/parity-demo.sh
parity-audit:
	python3 .github/checks/skills/check-components.py --check
parity-php:
	python3 .github/checks/skills/check-components.py --upstream "$${HYPERF_PHP_HOME:?}/hyperf"
	bash .github/checks/application/parity-php.sh

.PHONY: foundation foundation-php
foundation:
	bash .github/checks/application/kernel-core.sh
	bash .github/checks/application/kernel-demo.sh
foundation-php:
	bash .github/checks/application/kernel-php.sh

.PHONY: http-boundaries http-boundaries-php
http-boundaries:
	bash .github/checks/core/http-boundaries.sh
http-boundaries-php:
	bash .github/checks/core/http-boundaries.sh php

.PHONY: data-boundaries data-boundaries-live data-boundaries-php data-boundaries-replica
data-boundaries:
	bash .github/checks/data/data-boundaries.sh core
data-boundaries-live:
	bash .github/checks/data/data-boundaries.sh live
data-boundaries-php:
	bash .github/checks/data/data-boundaries.sh php
data-boundaries-replica:
	bash .github/checks/data/data-boundaries.sh replica

.PHONY: redis-boundaries redis-boundaries-live
redis-boundaries:
	bash .github/checks/messaging/redis-boundaries.sh core
redis-boundaries-live:
	bash .github/checks/messaging/redis-boundaries.sh live

.PHONY: candidate-check candidate
candidate-check:
	python3 .github/checks/cli/check-candidate.py check
candidate:
	python3 .github/checks/cli/check-candidate.py all

.PHONY: beta-check beta-stage
beta-check:
	python3 .github/checks/release/beta.py check

beta-stage:
	python3 .github/checks/release/beta.py stage --out "$${OUT:?set OUT to a new directory outside the checkout}"

.PHONY: orm-check orm-live
orm-check:
	bash .github/checks/data/database-orm.sh core

orm-live:
	bash .github/checks/data/database-orm.sh live

.PHONY: governance-check governance-live
governance-check:
	bash .github/checks/services/governance.sh core

governance-live:
	bash .github/checks/services/governance.sh live

.PHONY: queue-check queue-live
queue-check:
	bash .github/checks/messaging/reliable-queue.sh core

queue-live:
	bash .github/checks/messaging/reliable-queue.sh live

.PHONY: broker-check broker-live
broker-check:
	bash .github/checks/messaging/brokers.sh core

broker-live:
	bash .github/checks/messaging/brokers.sh live

.PHONY: telemetry-check telemetry-live
telemetry-check:
	bash .github/checks/services/telemetry.sh core

telemetry-live:
	bash .github/checks/services/telemetry.sh live

.PHONY: sentry-check sentry-live
sentry-check:
	bash .github/checks/services/sentry.sh core

sentry-live:
	bash .github/checks/services/sentry.sh live

.PHONY: wiring-check wiring-live
wiring-check:
	bash .github/checks/application/wiring.sh core

wiring-live:
	bash .github/checks/application/wiring.sh live

.PHONY: component-check component-live
component-check:
	bash .github/checks/application/components.sh core

component-live:
	bash .github/checks/application/components.sh live
