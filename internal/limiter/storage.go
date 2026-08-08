package limiter

import (
	"context"
	"time"
)

// Storage é a estratégia de persistência do rate limiter (design pattern Strategy).
//
// Toda a lógica de negócio do limiter conversa apenas com esta interface, então
// trocar o Redis por outro mecanismo (memória, Postgres, Memcached...) exige
// apenas uma nova implementação — nada muda no limiter nem no middleware.
//
// Implementações devem ser seguras para uso concorrente.
type Storage interface {
	// Increment soma 1 ao contador da chave e devolve o total acumulado dentro
	// da janela atual. A primeira requisição da janela é quem define o prazo de
	// expiração (janela fixa): ao expirar, o contador recomeça do zero.
	Increment(ctx context.Context, key string, window time.Duration) (int64, error)

	// Block marca a chave como bloqueada pelo tempo informado.
	Block(ctx context.Context, key string, ttl time.Duration) error

	// Blocked informa se a chave está bloqueada e quanto tempo falta para liberar.
	Blocked(ctx context.Context, key string) (bool, time.Duration, error)
}
