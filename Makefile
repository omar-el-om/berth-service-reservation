.PHONY: up down test lint proto load

up:      ## Service, PostgreSQL, Redis, Prometheus et Grafana
	docker compose up --build -d

down:
	docker compose down

test:    ## TEST_DATABASE_URL doit désigner une base de test
	go test -race ./...

lint:
	test -z "$$(gofmt -l cmd internal test gen)"
	go vet ./...

proto:   ## Régénère le code gRPC après une modification du fichier .proto
	protoc -I proto --go_out=gen --go_opt=paths=source_relative \
	  --go-grpc_out=gen --go-grpc_opt=paths=source_relative proto/berth/v1/berth.proto

load:    ## Mesure les lectures, puis la contention
	go run ./cmd/loadtest -mode read
	go run ./cmd/loadtest -mode contention
