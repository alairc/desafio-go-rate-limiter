# Desafio Go Expert — Rate Limiter

Rate limiter em Go, escrito como **middleware HTTP**, que limita requisições por **IP** ou por **token de acesso**, usando **Redis** para persistir contadores e bloqueios.

| Critério | Como é identificado | Precedência |
|---|---|---|
| Token | header `API_KEY: <TOKEN>` | **vence sempre que o header estiver presente** |
| IP | `RemoteAddr` (ou `X-Forwarded-For`, se habilitado) | usado quando não há token |

Quando o limite estoura, a resposta é `429 Too Many Requests` com o corpo exato:

```
you have reached the maximum number of requests or actions allowed within a certain time frame
```

...e o identificador infrator fica **bloqueado por um tempo configurável** (padrão: 5 minutos) — durante o bloqueio, toda nova requisição é rejeitada, mesmo que ele pare de enviar.

## Como funciona

- O middleware extrai IP e token da requisição e chama o limiter. Ele **não conhece regra de negócio**: só traduz a decisão em HTTP.
- O limiter resolve **qual regra aplicar**: havendo token, vale a regra do token (a específica dele ou a padrão de tokens) e o IP nem é consultado — é a "regra de ouro" do desafio. Sem token, vale a regra do IP.
- A contagem usa **janela fixa**: a primeira requisição da janela cria o contador com TTL de `RATE_LIMIT_WINDOW` (1s por padrão); ao expirar, a contagem recomeça do zero.
- Estourou o limite → grava uma chave de bloqueio com TTL igual ao tempo de bloqueio da regra. Enquanto ela existir, o limiter responde negativo **antes** de contar qualquer coisa.
- No Redis, o `INCR` + `PEXPIRE` roda dentro de um **script Lua**, então duas requisições simultâneas nunca deixam o contador sem expiração.
- Toda persistência passa pela interface `limiter.Storage` (**pattern Strategy**): o limiter não sabe se por trás está Redis, memória ou outra coisa.

Chaves gravadas na persistência:

```
ratelimiter:count:<ip|token>:<identificador>   # contador da janela
ratelimiter:block:<ip|token>:<identificador>   # bloqueio ativo
```

Estrutura:

```
cmd/server/main.go                      # sobe o servidor, escolhe a estratégia, graceful shutdown
internal/limiter/limiter.go             # regra de negócio: precedência, contagem, bloqueio
internal/limiter/storage.go             # interface Storage (pattern Strategy)
internal/limiter/redisstore/            # estratégia Redis (padrão do desafio)
internal/limiter/memory/                # estratégia em memória (sem infraestrutura)
internal/middleware/ratelimiter.go      # middleware HTTP: extrai IP/token, responde 429
internal/config/config.go               # configuração via variáveis de ambiente / .env
scripts/load-test.sh                    # dispara requisições simultâneas para ver o limiter agindo
```

## Requisitos

- Docker e Docker Compose (é só o que o avaliador precisa)
- Go 1.21+ apenas se quiser rodar fora do container

## Como executar

```bash
docker compose up --build
```

A aplicação sobe em `http://localhost:8080` e o Redis em `localhost:6379`. Logs de inicialização mostram a configuração ativa:

```
estratégia de persistência: redis
redis: redis:6379 (db 0)
limite por IP: 10 req a cada 1s, bloqueio de 5m0s
limite padrão por token: 100 req a cada 1s, bloqueio de 5m0s
token "abc123": 100 req a cada 1s, bloqueio de 5m0s
token "parceiro-xyz": 20 req a cada 1s, bloqueio de 1m0s
token "token-teste": 3 req a cada 1s, bloqueio de 10s
servidor ouvindo em http://localhost:8080
```

Endpoints:

| Rota | Descrição |
|---|---|
| `GET /` (e qualquer outra) | rota de exemplo, protegida pelo rate limiter |
| `GET /health` | healthcheck, **fora** do rate limiter |

Requisição permitida:

```bash
curl -i http://localhost:8080/
```

```
HTTP/1.1 200 OK
Content-Type: application/json; charset=utf-8
X-Ratelimit-Kind: ip
X-Ratelimit-Limit: 10
X-Ratelimit-Remaining: 9

{"limit":"10","limited_by":"ip","message":"request allowed","path":"/","remaining":"9","time":"..."}
```

Para derrubar tudo (e limpar o estado do Redis):

```bash
docker compose down -v
```

Há um `Makefile` com os atalhos: `make up`, `make down`, `make logs`, `make test`, `make load-test`.

## Como configurar o limiter

Tudo vem de variáveis de ambiente, lidas do arquivo [.env](.env) na raiz (já versionado para o projeto rodar sem passo extra). Variáveis definidas no ambiente têm precedência sobre o `.env`.

| Variável | Padrão | Descrição |
|---|---|---|
| `SERVER_PORT` | `8080` | Porta HTTP |
| `SERVER_READ_TIMEOUT` / `SERVER_WRITE_TIMEOUT` | `10s` | Timeouts do servidor |
| `LIMITER_STRATEGY` | `redis` | Estratégia de persistência: `redis` ou `memory` |
| `REDIS_ADDR` | `localhost:6379` | Endereço do Redis (o compose sobrescreve para `redis:6379`) |
| `REDIS_PASSWORD` | vazio | Senha do Redis |
| `REDIS_DB` | `0` | Banco do Redis |
| `RATE_LIMIT_WINDOW` | `1s` | Janela de contagem — "requisições por segundo" |
| `RATE_LIMIT_IP_MAX_REQUESTS` | `10` | Máximo de requisições por IP na janela (`0` = sem limite) |
| `RATE_LIMIT_IP_BLOCK_DURATION` | `5m` | Tempo de bloqueio do IP que estourar o limite |
| `RATE_LIMIT_TOKEN_MAX_REQUESTS` | `100` | Máximo por token, para tokens sem regra própria |
| `RATE_LIMIT_TOKEN_BLOCK_DURATION` | `5m` | Tempo de bloqueio padrão de tokens |
| `RATE_LIMIT_TOKENS` | vazio | Regras específicas por token (veja abaixo) |
| `TRUST_FORWARDED_HEADERS` | `false` | Ler o IP de `X-Forwarded-For` / `X-Real-IP` (use só atrás de proxy confiável) |
| `RATE_LIMIT_FAIL_OPEN` | `false` | Se o Redis cair: `false` responde `500`, `true` libera a requisição |

### Regras por token

`RATE_LIMIT_TOKENS` aceita uma lista separada por vírgula no formato `token:maxRequests[:tempoDeBloqueio]`. Sem o terceiro campo, vale `RATE_LIMIT_TOKEN_BLOCK_DURATION`.

```env
RATE_LIMIT_TOKENS=abc123:100:5m,parceiro-xyz:20:1m,token-teste:3:10s
```

Um token que chegar no header **sem estar cadastrado** cai na regra padrão de tokens (`RATE_LIMIT_TOKEN_MAX_REQUESTS`). Em qualquer caso, o limite do token substitui o do IP — inclusive quando é **menor** que o do IP.

Exemplo do enunciado: com `RATE_LIMIT_IP_MAX_REQUESTS=10` e `RATE_LIMIT_TOKENS=abc123:100`, o IP tem 10 req/s, mas requisições com `API_KEY: abc123` têm 100 req/s.

## Como alterar a estratégia de persistência

A regra de negócio conversa apenas com esta interface ([internal/limiter/storage.go](internal/limiter/storage.go)):

```go
type Storage interface {
	Increment(ctx context.Context, key string, window time.Duration) (int64, error)
	Block(ctx context.Context, key string, ttl time.Duration) error
	Blocked(ctx context.Context, key string) (bool, time.Duration, error)
}
```

Duas implementações já vêm prontas — para trocar, basta a variável de ambiente:

```env
LIMITER_STRATEGY=memory   # ou redis (padrão)
```

Para plugar um mecanismo novo (Postgres, Memcached, DynamoDB...):

1. crie um pacote em `internal/limiter/` implementando os três métodos de `Storage`;
2. registre-o no `switch` de `novaEstrategia` em [cmd/server/main.go](cmd/server/main.go) — o **único** ponto do código que conhece implementações concretas;
3. nada muda no `limiter` nem no `middleware`.

> A estratégia `memory` guarda o estado dentro do processo: serve para desenvolvimento e testes, mas não compartilha limites entre várias instâncias da aplicação. O `redis` sim — há um teste que prova isso (`TestEstadoCompartilhadoEntreInstancias`).

## Como testar

### Testes automatizados

Somente com Docker (sobe o Redis e roda a suíte completa, incluindo os testes de integração):

```bash
docker compose --profile test run --build --rm tests
```

Na máquina (sem Redis, os testes de integração são pulados automaticamente):

```bash
go test -race ./...
```

O que a suíte cobre:

| Arquivo | Cobertura |
|---|---|
| `internal/limiter/limiter_test.go` | limite por IP, contadores independentes, reinício da janela, bloqueio que persiste depois da janela, **precedência token > IP** (token maior e token menor que o do IP), token não cadastrado, regra sem limite, concorrência com `-race` |
| `internal/middleware/ratelimiter_test.go` | `200` até o limite e `429` depois, **corpo exato exigido pelo desafio**, header `Retry-After`, precedência via header `API_KEY`, extração de IP (`RemoteAddr`, `X-Forwarded-For`, `X-Real-IP`), comportamento com a persistência fora do ar |
| `internal/limiter/redisstore/redisstore_test.go` | contador expirando com a janela no Redis real, bloqueio com TTL, limiter ponta a ponta e estado compartilhado entre duas instâncias |
| `internal/limiter/memory/memory_test.go` | a estratégia alternativa cumprindo o mesmo contrato |
| `internal/config/config_test.go` | padrões, leitura do ambiente e do `.env`, parsing de `RATE_LIMIT_TOKENS`, erros de configuração |

### Testes manuais

Com a aplicação no ar (`docker compose up --build`), o `.env` do repositório já traz o token `token-teste` com 3 req/s para facilitar a demonstração.

**Limite por token** (3 req/s, bloqueio de 10s):

```bash
./scripts/load-test.sh 5 token-teste
```

```
Enviando 5 requisições simultâneas para http://localhost:8080/ com API_KEY: token-teste

Respostas por status:
  200 → 3 requisições
  429 → 2 requisições
```

**Corpo e headers da resposta bloqueada**:

```bash
curl -i -H "API_KEY: token-teste" http://localhost:8080/
```

```
HTTP/1.1 429 Too Many Requests
Retry-After: 10
X-Ratelimit-Kind: token
X-Ratelimit-Limit: 3
X-Ratelimit-Remaining: 0

you have reached the maximum number of requests or actions allowed within a certain time frame
```

**Limite por IP** (10 req/s, bloqueio de 5m):

```bash
./scripts/load-test.sh 15
```

```
Enviando 15 requisições simultâneas para http://localhost:8080/ (sem token, limite por IP)

Respostas por status:
  200 → 10 requisições
  429 → 5 requisições
```

**Precedência (Token > IP)** — logo depois do comando acima, o IP está bloqueado por 5 minutos. Mesmo assim, a mesma máquina passa se mandar um token com limite próprio:

```bash
curl -s -o /dev/null -w "sem token: %{http_code}\n" http://localhost:8080/
curl -s -w "\n" -H "API_KEY: abc123" http://localhost:8080/
```

```
sem token: 429
{"limit":"100","limited_by":"token","message":"request allowed","path":"/","remaining":"98","time":"..."}
```

Para zerar os bloqueios sem esperar os 5 minutos:

```bash
docker compose exec redis redis-cli FLUSHDB
```
