package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/alair/desafio-go-rate-limiter/internal/limiter/memory"
)

func TestIncrementRespeitaAJanela(t *testing.T) {
	store := memory.New(0)
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	for i := int64(1); i <= 3; i++ {
		total, err := store.Increment(ctx, "chave", 100*time.Millisecond)
		if err != nil {
			t.Fatalf("Increment: %v", err)
		}
		if total != i {
			t.Fatalf("total = %d, esperado %d", total, i)
		}
	}

	time.Sleep(150 * time.Millisecond)

	total, err := store.Increment(ctx, "chave", 100*time.Millisecond)
	if err != nil {
		t.Fatalf("Increment: %v", err)
	}
	if total != 1 {
		t.Fatalf("total = %d, esperado 1 após a janela expirar", total)
	}
}

func TestChavesIndependentes(t *testing.T) {
	store := memory.New(0)
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	_, _ = store.Increment(ctx, "a", time.Second)
	_, _ = store.Increment(ctx, "a", time.Second)

	total, _ := store.Increment(ctx, "b", time.Second)
	if total != 1 {
		t.Fatalf("total da chave b = %d, esperado 1", total)
	}
}

func TestBlockEBlocked(t *testing.T) {
	store := memory.New(0)
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	bloqueado, _, err := store.Blocked(ctx, "chave")
	if err != nil {
		t.Fatalf("Blocked: %v", err)
	}
	if bloqueado {
		t.Fatal("chave nunca bloqueada não deveria aparecer como bloqueada")
	}

	if err := store.Block(ctx, "chave", 150*time.Millisecond); err != nil {
		t.Fatalf("Block: %v", err)
	}

	bloqueado, restante, err := store.Blocked(ctx, "chave")
	if err != nil {
		t.Fatalf("Blocked: %v", err)
	}
	if !bloqueado {
		t.Fatal("a chave deveria estar bloqueada")
	}
	if restante <= 0 || restante > 150*time.Millisecond {
		t.Fatalf("restante = %s, esperado algo entre 0 e 150ms", restante)
	}

	time.Sleep(200 * time.Millisecond)

	bloqueado, _, _ = store.Blocked(ctx, "chave")
	if bloqueado {
		t.Fatal("o bloqueio deveria ter expirado")
	}
}

func TestCloseEIdempotente(t *testing.T) {
	store := memory.New(10 * time.Millisecond)
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("segundo Close: %v", err)
	}
}
