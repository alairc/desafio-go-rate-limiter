# syntax=docker/dockerfile:1

# ---------- dependências (compartilhado pelos demais estágios) ----------
FROM golang:1.26-bookworm AS deps
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

# ---------- testes (usado pelo serviço "tests" do docker compose) ----------
FROM deps AS tester
COPY . .
CMD ["go", "test", "-race", "-v", "./..."]

# ---------- build ----------
FROM deps AS builder
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# ---------- imagem final ----------
FROM alpine:3.20 AS runtime
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 app
WORKDIR /app
COPY --from=builder /out/server /app/server
USER app
EXPOSE 8080
ENTRYPOINT ["/app/server"]
