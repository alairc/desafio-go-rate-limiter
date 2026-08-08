// Package redisstore implementa a estratégia de persistência do limiter usando Redis.
//
// É a implementação padrão do desafio: o estado (contadores e bloqueios) fica
// fora do processo, então várias instâncias da aplicação compartilham o mesmo
// limite.
package redisstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/alair/desafio-go-rate-limiter/internal/limiter"
)

// incrementScript garante atomicidade entre o INCR e a definição do TTL: quem
// cria a chave (contador == 1) é quem carimba o fim da janela. Sem isso, duas
// requisições simultâneas poderiam deixar a chave sem expiração.
var incrementScript = goredis.NewScript(`
local atual = redis.call('INCR', KEYS[1])
if atual == 1 then
	redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
return atual
`)

// Options são os dados de conexão com o Redis.
type Options struct {
	Addr     string
	Password string
	DB       int
}

// Storage é a implementação de limiter.Storage sobre o Redis.
type Storage struct {
	client *goredis.Client
}

// Garante em tempo de compilação que a estratégia satisfaz a interface.
var _ limiter.Storage = (*Storage)(nil)

// New abre a conexão com o Redis e valida com um PING.
func New(ctx context.Context, opts Options) (*Storage, error) {
	client := goredis.NewClient(&goredis.Options{
		Addr:     opts.Addr,
		Password: opts.Password,
		DB:       opts.DB,
	})
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redisstore: conectando em %s: %w", opts.Addr, err)
	}
	return NewWithClient(client), nil
}

// NewWithClient usa um client já configurado (útil em testes).
func NewWithClient(client *goredis.Client) *Storage {
	return &Storage{client: client}
}

// Increment soma 1 ao contador da chave dentro da janela fixa atual.
func (s *Storage) Increment(ctx context.Context, key string, window time.Duration) (int64, error) {
	total, err := incrementScript.Run(ctx, s.client, []string{key}, window.Milliseconds()).Int64()
	if err != nil {
		return 0, fmt.Errorf("redisstore: incrementando %q: %w", key, err)
	}
	return total, nil
}

// Block marca a chave como bloqueada pelo tempo informado.
func (s *Storage) Block(ctx context.Context, key string, ttl time.Duration) error {
	if err := s.client.Set(ctx, key, "1", ttl).Err(); err != nil {
		return fmt.Errorf("redisstore: bloqueando %q: %w", key, err)
	}
	return nil
}

// Blocked informa se a chave está bloqueada e quanto tempo falta para liberar.
func (s *Storage) Blocked(ctx context.Context, key string) (bool, time.Duration, error) {
	ttl, err := s.client.PTTL(ctx, key).Result()
	if err != nil {
		if errors.Is(err, goredis.Nil) {
			return false, 0, nil
		}
		return false, 0, fmt.Errorf("redisstore: consultando bloqueio de %q: %w", key, err)
	}
	// PTTL devolve -2 quando a chave não existe e -1 quando existe sem expiração.
	if ttl < 0 {
		return ttl == -1, 0, nil
	}
	return true, ttl, nil
}

// Ping verifica se o Redis está respondendo.
func (s *Storage) Ping(ctx context.Context) error { return s.client.Ping(ctx).Err() }

// Close fecha a conexão.
func (s *Storage) Close() error { return s.client.Close() }
