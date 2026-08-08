package redisstore_test

import (
	"context"
	"os"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/alair/desafio-go-rate-limiter/internal/limiter"
	"github.com/alair/desafio-go-rate-limiter/internal/limiter/redisstore"
)

// novoStorage conecta em um Redis real. Sem REDIS_ADDR definido, os testes são
// pulados — assim `go test ./...` continua funcionando sem infraestrutura.
// O docker compose define a variável no serviço de testes.
func novoStorage(t *testing.T) *redisstore.Storage {
	t.Helper()

	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Skip("REDIS_ADDR não definido: pulando os testes de integração com Redis " +
			"(rode com `docker compose --profile test up --build tests`)")
	}

	// DB dedicado aos testes, limpo a cada execução, para não atrapalhar a aplicação.
	client := goredis.NewClient(&goredis.Options{
		Addr:     addr,
		Password: os.Getenv("REDIS_PASSWORD"),
		DB:       15,
	})

	ctx, cancelar := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelar()

	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatalf("conectando no Redis em %s: %v", addr, err)
	}
	if err := client.FlushDB(ctx).Err(); err != nil {
		t.Fatalf("limpando o banco de testes: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })
	return redisstore.NewWithClient(client)
}

func TestIncrementExpiraComAJanela(t *testing.T) {
	store := novoStorage(t)
	ctx := context.Background()

	for i := int64(1); i <= 3; i++ {
		total, err := store.Increment(ctx, "teste:contador", 500*time.Millisecond)
		if err != nil {
			t.Fatalf("Increment: %v", err)
		}
		if total != i {
			t.Fatalf("total = %d, esperado %d", total, i)
		}
	}

	time.Sleep(700 * time.Millisecond)

	total, err := store.Increment(ctx, "teste:contador", 500*time.Millisecond)
	if err != nil {
		t.Fatalf("Increment: %v", err)
	}
	if total != 1 {
		t.Fatalf("total = %d, esperado 1 após a janela expirar", total)
	}
}

func TestBlockEBlocked(t *testing.T) {
	store := novoStorage(t)
	ctx := context.Background()

	bloqueado, _, err := store.Blocked(ctx, "teste:bloqueio")
	if err != nil {
		t.Fatalf("Blocked: %v", err)
	}
	if bloqueado {
		t.Fatal("chave inexistente não deveria estar bloqueada")
	}

	if err := store.Block(ctx, "teste:bloqueio", 500*time.Millisecond); err != nil {
		t.Fatalf("Block: %v", err)
	}

	bloqueado, restante, err := store.Blocked(ctx, "teste:bloqueio")
	if err != nil {
		t.Fatalf("Blocked: %v", err)
	}
	if !bloqueado || restante <= 0 {
		t.Fatalf("bloqueado = %v, restante = %s", bloqueado, restante)
	}

	time.Sleep(700 * time.Millisecond)

	if bloqueado, _, _ = store.Blocked(ctx, "teste:bloqueio"); bloqueado {
		t.Fatal("o bloqueio deveria ter expirado")
	}
}

// TestLimiterComRedis roda a regra de negócio ponta a ponta contra o Redis,
// incluindo a precedência do token sobre o IP.
func TestLimiterComRedis(t *testing.T) {
	store := novoStorage(t)

	cfg := limiter.Config{
		IP:    limiter.Rule{MaxRequests: 2, Window: time.Second, BlockDuration: 2 * time.Second},
		Token: limiter.Rule{MaxRequests: 3, Window: time.Second, BlockDuration: 2 * time.Second},
		Tokens: map[string]limiter.Rule{
			"token-vip": {MaxRequests: 5, Window: time.Second, BlockDuration: 2 * time.Second},
		},
	}

	l, err := limiter.New(store, cfg)
	if err != nil {
		t.Fatalf("criando limiter: %v", err)
	}

	ctx := context.Background()
	const ip = "198.51.100.10"

	for i := 1; i <= 2; i++ {
		d, err := l.Allow(ctx, ip, "")
		if err != nil {
			t.Fatalf("Allow: %v", err)
		}
		if !d.Allowed {
			t.Fatalf("requisição %d deveria passar (limite 2)", i)
		}
	}

	d, err := l.Allow(ctx, ip, "")
	if err != nil {
		t.Fatalf("Allow: %v", err)
	}
	if d.Allowed {
		t.Fatal("a 3ª requisição do IP deveria ser bloqueada")
	}

	// Regra de ouro: com token, o limite do token vale mesmo com o IP bloqueado.
	for i := 1; i <= 5; i++ {
		d, err := l.Allow(ctx, ip, "token-vip")
		if err != nil {
			t.Fatalf("Allow com token: %v", err)
		}
		if !d.Allowed {
			t.Fatalf("requisição %d com token deveria passar (limite 5)", i)
		}
		if d.Kind != limiter.KindToken || d.Limit != 5 {
			t.Fatalf("decisão = %+v, esperado critério token com limite 5", d)
		}
	}

	if d, _ := l.Allow(ctx, ip, "token-vip"); d.Allowed {
		t.Fatal("a 6ª requisição do token deveria ser bloqueada")
	}
}

// TestEstadoCompartilhadoEntreInstancias comprova o motivo de usar Redis: duas
// instâncias da aplicação enxergam o mesmo contador.
func TestEstadoCompartilhadoEntreInstancias(t *testing.T) {
	store := novoStorage(t)

	cfg := limiter.Config{
		IP: limiter.Rule{MaxRequests: 3, Window: 5 * time.Second, BlockDuration: 5 * time.Second},
	}

	instanciaA, err := limiter.New(store, cfg)
	if err != nil {
		t.Fatalf("criando limiter A: %v", err)
	}
	instanciaB, err := limiter.New(store, cfg)
	if err != nil {
		t.Fatalf("criando limiter B: %v", err)
	}

	ctx := context.Background()
	const ip = "198.51.100.20"

	for i := 0; i < 2; i++ {
		if d, _ := instanciaA.Allow(ctx, ip, ""); !d.Allowed {
			t.Fatalf("requisição %d na instância A deveria passar", i+1)
		}
	}
	if d, _ := instanciaB.Allow(ctx, ip, ""); !d.Allowed {
		t.Fatal("a 3ª requisição (instância B) deveria passar")
	}
	if d, _ := instanciaB.Allow(ctx, ip, ""); d.Allowed {
		t.Fatal("a 4ª requisição deveria ser bloqueada: o contador é compartilhado")
	}
}
