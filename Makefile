.PHONY: up down logs test test-docker test-local run build fmt vet load-test

## Sobe a aplicação (porta 8080) e o Redis
up:
	docker compose up --build -d

## Derruba tudo
down:
	docker compose down -v

## Acompanha os logs da aplicação
logs:
	docker compose logs -f app

## Roda os testes automatizados apenas com Docker (inclui os testes com Redis real)
test: test-docker

test-docker:
	docker compose --profile test run --build --rm tests

## Roda os testes na máquina (os testes de Redis são pulados sem REDIS_ADDR)
test-local:
	go test -race ./...

## Sobe a aplicação localmente (precisa de um Redis em localhost:6379)
run:
	go run ./cmd/server

build:
	go build -trimpath -o bin/server ./cmd/server

fmt:
	gofmt -l -w .

vet:
	go vet ./...

## Dispara requisições simultâneas contra a aplicação: make load-test N=15 TOKEN=abc123
load-test:
	./scripts/load-test.sh $(or $(N),15) $(TOKEN)
