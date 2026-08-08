// Package config carrega toda a configuração da aplicação a partir de
// variáveis de ambiente (ou de um arquivo .env na raiz do projeto).
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"

	"github.com/alair/desafio-go-rate-limiter/internal/limiter"
)

// Estratégias de persistência disponíveis.
const (
	StrategyRedis  = "redis"
	StrategyMemory = "memory"
)

// RedisConfig são os dados de conexão com o Redis.
type RedisConfig struct {
	Addr     string
	Password string
	DB       int
}

// Config é a configuração completa da aplicação.
type Config struct {
	ServerPort            string
	ServerReadTimeout     time.Duration
	ServerWriteTimeout    time.Duration
	Strategy              string
	TrustForwardedHeaders bool
	FailOpen              bool
	Redis                 RedisConfig
	Limiter               limiter.Config
}

// Load lê o arquivo .env (se existir) e monta a configuração a partir do ambiente.
// Variáveis já definidas no ambiente têm precedência sobre o .env.
func Load(arquivosEnv ...string) (*Config, error) {
	if len(arquivosEnv) == 0 {
		arquivosEnv = []string{".env"}
	}
	for _, arquivo := range arquivosEnv {
		if _, err := os.Stat(arquivo); err != nil {
			continue // .env é opcional
		}
		if err := godotenv.Load(arquivo); err != nil {
			return nil, fmt.Errorf("config: lendo %s: %w", arquivo, err)
		}
	}
	return FromEnv()
}

// FromEnv monta a configuração apenas com o que já está no ambiente.
func FromEnv() (*Config, error) {
	l := &leitor{}

	janela := l.duracao("RATE_LIMIT_WINDOW", time.Second)

	cfg := &Config{
		ServerPort:            l.texto("SERVER_PORT", "8080"),
		ServerReadTimeout:     l.duracao("SERVER_READ_TIMEOUT", 10*time.Second),
		ServerWriteTimeout:    l.duracao("SERVER_WRITE_TIMEOUT", 10*time.Second),
		Strategy:              strings.ToLower(l.texto("LIMITER_STRATEGY", StrategyRedis)),
		TrustForwardedHeaders: l.booleano("TRUST_FORWARDED_HEADERS", false),
		FailOpen:              l.booleano("RATE_LIMIT_FAIL_OPEN", false),
		Redis: RedisConfig{
			Addr:     l.texto("REDIS_ADDR", "localhost:6379"),
			Password: l.texto("REDIS_PASSWORD", ""),
			DB:       l.inteiro("REDIS_DB", 0),
		},
		Limiter: limiter.Config{
			IP: limiter.Rule{
				MaxRequests:   l.inteiro64("RATE_LIMIT_IP_MAX_REQUESTS", 10),
				Window:        janela,
				BlockDuration: l.duracao("RATE_LIMIT_IP_BLOCK_DURATION", 5*time.Minute),
			},
			Token: limiter.Rule{
				MaxRequests:   l.inteiro64("RATE_LIMIT_TOKEN_MAX_REQUESTS", 100),
				Window:        janela,
				BlockDuration: l.duracao("RATE_LIMIT_TOKEN_BLOCK_DURATION", 5*time.Minute),
			},
		},
	}

	tokens, err := parseTokens(os.Getenv("RATE_LIMIT_TOKENS"), janela, cfg.Limiter.Token.BlockDuration)
	if err != nil {
		l.erros = append(l.erros, err)
	}
	cfg.Limiter.Tokens = tokens

	if err := l.err(); err != nil {
		return nil, err
	}
	if cfg.Strategy != StrategyRedis && cfg.Strategy != StrategyMemory {
		return nil, fmt.Errorf("config: LIMITER_STRATEGY %q inválida (use %q ou %q)", cfg.Strategy, StrategyRedis, StrategyMemory)
	}
	if err := cfg.Limiter.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// parseTokens lê RATE_LIMIT_TOKENS no formato:
//
//	token:maxRequests[:tempoDeBloqueio][,outroToken:maxRequests...]
//
// Exemplo: "abc123:100:5m,parceiro-xyz:50"
func parseTokens(valor string, janela, bloqueioPadrao time.Duration) (map[string]limiter.Rule, error) {
	regras := map[string]limiter.Rule{}
	for _, item := range strings.Split(valor, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		partes := strings.Split(item, ":")
		if len(partes) < 2 || len(partes) > 3 {
			return nil, fmt.Errorf("config: RATE_LIMIT_TOKENS: entrada %q inválida (use token:max[:bloqueio])", item)
		}

		token := strings.TrimSpace(partes[0])
		if token == "" {
			return nil, fmt.Errorf("config: RATE_LIMIT_TOKENS: entrada %q sem token", item)
		}

		max, err := strconv.ParseInt(strings.TrimSpace(partes[1]), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("config: RATE_LIMIT_TOKENS: limite inválido em %q: %w", item, err)
		}

		bloqueio := bloqueioPadrao
		if len(partes) == 3 {
			bloqueio, err = time.ParseDuration(strings.TrimSpace(partes[2]))
			if err != nil {
				return nil, fmt.Errorf("config: RATE_LIMIT_TOKENS: tempo de bloqueio inválido em %q: %w", item, err)
			}
		}

		regras[token] = limiter.Rule{MaxRequests: max, Window: janela, BlockDuration: bloqueio}
	}
	return regras, nil
}

// leitor acumula erros de parsing para reportar todos de uma vez.
type leitor struct {
	erros []error
}

func (l *leitor) texto(chave, padrao string) string {
	if v := strings.TrimSpace(os.Getenv(chave)); v != "" {
		return v
	}
	return padrao
}

func (l *leitor) inteiro(chave string, padrao int) int {
	return int(l.inteiro64(chave, int64(padrao)))
}

func (l *leitor) inteiro64(chave string, padrao int64) int64 {
	bruto := strings.TrimSpace(os.Getenv(chave))
	if bruto == "" {
		return padrao
	}
	valor, err := strconv.ParseInt(bruto, 10, 64)
	if err != nil {
		l.erros = append(l.erros, fmt.Errorf("config: %s=%q não é um número inteiro", chave, bruto))
		return padrao
	}
	return valor
}

func (l *leitor) duracao(chave string, padrao time.Duration) time.Duration {
	bruto := strings.TrimSpace(os.Getenv(chave))
	if bruto == "" {
		return padrao
	}
	valor, err := time.ParseDuration(bruto)
	if err != nil {
		l.erros = append(l.erros, fmt.Errorf("config: %s=%q não é uma duração válida (ex.: 1s, 5m, 1h)", chave, bruto))
		return padrao
	}
	return valor
}

func (l *leitor) booleano(chave string, padrao bool) bool {
	bruto := strings.TrimSpace(os.Getenv(chave))
	if bruto == "" {
		return padrao
	}
	valor, err := strconv.ParseBool(bruto)
	if err != nil {
		l.erros = append(l.erros, fmt.Errorf("config: %s=%q não é um booleano (use true/false)", chave, bruto))
		return padrao
	}
	return valor
}

func (l *leitor) err() error {
	if len(l.erros) == 0 {
		return nil
	}
	mensagens := make([]string, 0, len(l.erros))
	for _, e := range l.erros {
		mensagens = append(mensagens, e.Error())
	}
	return fmt.Errorf("%s", strings.Join(mensagens, "; "))
}
