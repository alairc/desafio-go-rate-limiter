// Package limiter concentra a lógica de negócio do rate limiter.
//
// Este pacote não conhece HTTP: recebe um IP e um token, decide se a requisição
// passa e persiste contadores/bloqueios através da interface Storage.
package limiter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Tipos de identificador usados nas chaves de persistência.
const (
	KindIP    = "ip"
	KindToken = "token"
)

// ErrNoIdentifier ocorre quando a requisição não traz nem IP nem token.
var ErrNoIdentifier = errors.New("limiter: requisição sem IP e sem token")

// Rule é o conjunto de limites aplicado a um identificador.
type Rule struct {
	// MaxRequests é o número máximo de requisições permitidas dentro da janela.
	// Zero ou negativo significa "sem limite".
	MaxRequests int64
	// Window é o tamanho da janela de contagem (o desafio usa 1s).
	Window time.Duration
	// BlockDuration é por quanto tempo o identificador fica bloqueado depois de
	// estourar o limite.
	BlockDuration time.Duration
}

// Unlimited indica que a regra não impõe limite algum.
func (r Rule) Unlimited() bool { return r.MaxRequests <= 0 }

func (r Rule) validate(nome string) error {
	if r.Unlimited() {
		return nil
	}
	if r.Window <= 0 {
		return fmt.Errorf("limiter: regra %q precisa de uma janela positiva", nome)
	}
	if r.BlockDuration <= 0 {
		return fmt.Errorf("limiter: regra %q precisa de um tempo de bloqueio positivo", nome)
	}
	return nil
}

// Config reúne as regras conhecidas pelo limiter.
type Config struct {
	// IP é a regra padrão aplicada quando a requisição não traz token.
	IP Rule
	// Token é a regra aplicada a tokens que não têm configuração própria.
	Token Rule
	// Tokens são as regras específicas por token — elas se sobrepõem a Token e a IP.
	Tokens map[string]Rule
}

// Validate confere se as regras configuradas fazem sentido.
func (c Config) Validate() error {
	if err := c.IP.validate("ip"); err != nil {
		return err
	}
	if err := c.Token.validate("token"); err != nil {
		return err
	}
	for token, rule := range c.Tokens {
		if err := rule.validate("token:" + token); err != nil {
			return err
		}
	}
	return nil
}

// Decision é o resultado da avaliação de uma requisição.
type Decision struct {
	// Allowed indica se a requisição pode seguir.
	Allowed bool
	// Kind é o critério aplicado: KindIP ou KindToken.
	Kind string
	// Key é o identificador avaliado (o IP ou o token).
	Key string
	// Limit é o máximo de requisições da regra aplicada.
	Limit int64
	// Used é quantas requisições já foram contabilizadas na janela atual.
	Used int64
	// Remaining é quanto ainda resta na janela (-1 quando a regra é ilimitada).
	Remaining int64
	// RetryAfter é o tempo restante de bloqueio quando Allowed é false.
	RetryAfter time.Duration
}

// Limiter aplica as regras de Config usando a estratégia de persistência recebida.
type Limiter struct {
	storage Storage
	cfg     Config
}

// New cria um Limiter validando a configuração informada.
func New(storage Storage, cfg Config) (*Limiter, error) {
	if storage == nil {
		return nil, errors.New("limiter: storage é obrigatório")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Tokens == nil {
		cfg.Tokens = map[string]Rule{}
	}
	return &Limiter{storage: storage, cfg: cfg}, nil
}

// Allow decide se a requisição vinda de ip (com o token opcional) pode seguir.
//
// Regra de ouro: quando há token, as configurações do token se sobrepõem às do
// IP — o IP sequer é consultado.
func (l *Limiter) Allow(ctx context.Context, ip, token string) (Decision, error) {
	kind, key, rule := l.resolve(ip, token)
	if key == "" {
		return Decision{}, ErrNoIdentifier
	}

	decision := Decision{Kind: kind, Key: key, Limit: rule.MaxRequests}

	if rule.Unlimited() {
		decision.Allowed = true
		decision.Remaining = -1
		return decision, nil
	}

	blocked, restante, err := l.storage.Blocked(ctx, blockKey(kind, key))
	if err != nil {
		return Decision{}, fmt.Errorf("limiter: consultando bloqueio: %w", err)
	}
	if blocked {
		decision.RetryAfter = restante
		return decision, nil
	}

	usadas, err := l.storage.Increment(ctx, counterKey(kind, key), rule.Window)
	if err != nil {
		return Decision{}, fmt.Errorf("limiter: incrementando contador: %w", err)
	}
	decision.Used = usadas

	if usadas > rule.MaxRequests {
		if err := l.storage.Block(ctx, blockKey(kind, key), rule.BlockDuration); err != nil {
			return Decision{}, fmt.Errorf("limiter: aplicando bloqueio: %w", err)
		}
		decision.RetryAfter = rule.BlockDuration
		return decision, nil
	}

	decision.Allowed = true
	decision.Remaining = rule.MaxRequests - usadas
	return decision, nil
}

// RuleFor devolve a regra que seria aplicada ao par ip/token — útil para
// inspeção e para os testes de precedência.
func (l *Limiter) RuleFor(ip, token string) (kind string, key string, rule Rule) {
	return l.resolve(ip, token)
}

func (l *Limiter) resolve(ip, token string) (kind string, key string, rule Rule) {
	if token = strings.TrimSpace(token); token != "" {
		if r, ok := l.cfg.Tokens[token]; ok {
			return KindToken, token, r
		}
		return KindToken, token, l.cfg.Token
	}
	return KindIP, strings.TrimSpace(ip), l.cfg.IP
}

func counterKey(kind, key string) string { return "ratelimiter:count:" + kind + ":" + key }

func blockKey(kind, key string) string { return "ratelimiter:block:" + kind + ":" + key }
