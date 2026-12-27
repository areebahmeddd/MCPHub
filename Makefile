VERSION ?= dev
LDFLAGS := -s -w -X github.com/areebahmeddd/superbox/internal/version.release=$(VERSION)
CONTROLLER_GEN := go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.23.0
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0

.PHONY: build
build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/ ./cmd/superbox

.PHONY: images
images:
	docker build --build-arg VERSION=$(VERSION) --target probe -t ghcr.io/areebahmeddd/superbox-probe:$(VERSION) .
	docker build --build-arg VERSION=$(VERSION) --target superboxd -t ghcr.io/areebahmeddd/superboxd:$(VERSION) .

.PHONY: generate
generate:
	$(CONTROLLER_GEN) object paths=./api/v1alpha1
	$(CONTROLLER_GEN) crd paths=./api/v1alpha1 output:crd:dir=charts/superbox/crds

.PHONY: lint
lint:
	$(GOLANGCI_LINT) run --build-tags e2e
	helm lint charts/superbox --set 'namespaces={agents}'

.PHONY: test
test:
	go test ./...

.PHONY: e2e
e2e:
	bash scripts/e2e.sh
