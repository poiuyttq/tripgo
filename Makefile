#start
-include .env.example
-include .env
export
run:
	go run ./cmd/trip-service
#generating code from openapi spec	
generate:
	go generate ./internal/usecase/... ./internal/http/... ./internal/consumer/tripcommands/... ./internal/infra/kafka/...

	go tool oapi-codegen \
	-generate types,chi-server \
	-package api \
	-o internal/generated/api.gen.go \
	contracts/openapi/trip-service.openapi.yaml

	mkdir -p bin
	go build -o bin/protoc-gen-go google.golang.org/protobuf/cmd/protoc-gen-go
	go build -o bin/protoc-gen-go-grpc google.golang.org/grpc/cmd/protoc-gen-go-grpc
	PATH="$(CURDIR)/bin:$$PATH" protoc -I contracts/proto \
		--go_out=. --go_opt=module=github.com/poiuyttq/tripgo \
		--go_opt=Mpush/v1/push.proto=github.com/poiuyttq/tripgo/internal/generated/push/v1\;pushv1 \
		--go-grpc_out=. --go-grpc_opt=module=github.com/poiuyttq/tripgo \
		--go-grpc_opt=Mpush/v1/push.proto=github.com/poiuyttq/tripgo/internal/generated/push/v1\;pushv1 \
		contracts/proto/trip/v1/trip_service.proto contracts/proto/push/v1/push.proto
#migration commands
migrate:
	go tool goose -dir migrations postgres "$(DATABASE_URL)" up
	

migrate_down:
	go tool goose -dir migrations postgres "$(DATABASE_URL)" down

lint:
	go tool golangci-lint run --config .golangci.yml ./...

test:
	@coverage_file=$$(mktemp); \
	trap 'rm -f "$$coverage_file"' EXIT; \
	go test -race -count=2 -coverprofile="$$coverage_file" ./... && \
	go tool cover -func="$$coverage_file" | tail -n 1

test-integration: migrate
	go test -race -count=2 -tags=integration ./internal/repository/... ./internal/consumer/tripcommands/...