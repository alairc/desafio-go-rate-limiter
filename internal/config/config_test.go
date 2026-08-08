package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alair/desafio-go-rate-limiter/internal/config"
)

// limparAmbiente zera todas as variáveis lidas pelo config, para os testes não
// dependerem do que estiver definido na máquina.
func limparAmbiente(t *testing.T) {
	t.Helper()
	variaveis := []string{
		"SERVER_PORT", "SERVER_READ_TIMEOUT", "SERVER_WRITE_TIMEOUT",
		"LIMITER_STRATEGY", "TRUST_FORWARDED_HEADERS", "RATE_LIMIT_FAIL_OPEN",
		"REDIS_ADDR", "REDIS_PASSWORD", "REDIS_DB",
		"RATE_LIMIT_WINDOW",
		"RATE_LIMIT_IP_MAX_REQUESTS", "RATE_LIMIT_IP_BLOCK_DURATION",
		"RATE_LIMIT_TOKEN_MAX_REQUESTS", "RATE_LIMIT_TOKEN_BLOCK_DURATION",
		"RATE_LIMIT_TOKENS",
	}
	for _, v := range variaveis {
		t.Setenv(v, "")
		_ = os.Unsetenv(v)
	}
}

func TestValoresPadrao(t *testing.T) {
	limparAmbiente(t)

	cfg, err := config.FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}

	if cfg.ServerPort != "8080" {
		t.Errorf("ServerPort = %q, esperado 8080", cfg.ServerPort)
	}
	if cfg.Strategy != config.StrategyRedis {
		t.Errorf("Strategy = %q, esperado %q", cfg.Strategy, config.StrategyRedis)
	}
	if cfg.Limiter.IP.MaxRequests != 10 {
		t.Errorf("IP.MaxRequests = %d, esperado 10", cfg.Limiter.IP.MaxRequests)
	}
	if cfg.Limiter.IP.Window != time.Second {
		t.Errorf("IP.Window = %s, esperado 1s", cfg.Limiter.IP.Window)
	}
	if cfg.Limiter.IP.BlockDuration != 5*time.Minute {
		t.Errorf("IP.BlockDuration = %s, esperado 5m", cfg.Limiter.IP.BlockDuration)
	}
	if cfg.Limiter.Token.MaxRequests != 100 {
		t.Errorf("Token.MaxRequests = %d, esperado 100", cfg.Limiter.Token.MaxRequests)
	}
	if len(cfg.Limiter.Tokens) != 0 {
		t.Errorf("Tokens = %v, esperado vazio", cfg.Limiter.Tokens)
	}
}

func TestLeituraDoAmbiente(t *testing.T) {
	limparAmbiente(t)

	t.Setenv("SERVER_PORT", "9090")
	t.Setenv("LIMITER_STRATEGY", "MEMORY")
	t.Setenv("TRUST_FORWARDED_HEADERS", "true")
	t.Setenv("RATE_LIMIT_FAIL_OPEN", "true")
	t.Setenv("REDIS_ADDR", "redis:6379")
	t.Setenv("REDIS_DB", "3")
	t.Setenv("RATE_LIMIT_WINDOW", "2s")
	t.Setenv("RATE_LIMIT_IP_MAX_REQUESTS", "7")
	t.Setenv("RATE_LIMIT_IP_BLOCK_DURATION", "30s")
	t.Setenv("RATE_LIMIT_TOKEN_MAX_REQUESTS", "42")
	t.Setenv("RATE_LIMIT_TOKEN_BLOCK_DURATION", "1m")

	cfg, err := config.FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}

	if cfg.ServerPort != "9090" {
		t.Errorf("ServerPort = %q", cfg.ServerPort)
	}
	if cfg.Strategy != config.StrategyMemory {
		t.Errorf("Strategy = %q, esperado memory (deve aceitar maiúsculas)", cfg.Strategy)
	}
	if !cfg.TrustForwardedHeaders || !cfg.FailOpen {
		t.Errorf("flags booleanas não foram lidas: %+v", cfg)
	}
	if cfg.Redis.Addr != "redis:6379" || cfg.Redis.DB != 3 {
		t.Errorf("Redis = %+v", cfg.Redis)
	}
	if cfg.Limiter.IP.MaxRequests != 7 || cfg.Limiter.IP.Window != 2*time.Second || cfg.Limiter.IP.BlockDuration != 30*time.Second {
		t.Errorf("regra de IP = %+v", cfg.Limiter.IP)
	}
	if cfg.Limiter.Token.MaxRequests != 42 || cfg.Limiter.Token.BlockDuration != time.Minute {
		t.Errorf("regra padrão de token = %+v", cfg.Limiter.Token)
	}
}

func TestTokensPorAmbiente(t *testing.T) {
	limparAmbiente(t)

	t.Setenv("RATE_LIMIT_WINDOW", "1s")
	t.Setenv("RATE_LIMIT_TOKEN_BLOCK_DURATION", "2m")
	t.Setenv("RATE_LIMIT_TOKENS", "abc123:100:5m, parceiro-xyz:50 ,solo:1")

	cfg, err := config.FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}

	if len(cfg.Limiter.Tokens) != 3 {
		t.Fatalf("tokens = %v, esperado 3 entradas", cfg.Limiter.Tokens)
	}

	abc := cfg.Limiter.Tokens["abc123"]
	if abc.MaxRequests != 100 || abc.BlockDuration != 5*time.Minute || abc.Window != time.Second {
		t.Errorf("abc123 = %+v", abc)
	}

	// Sem tempo de bloqueio explícito, usa o padrão de token.
	parceiro := cfg.Limiter.Tokens["parceiro-xyz"]
	if parceiro.MaxRequests != 50 || parceiro.BlockDuration != 2*time.Minute {
		t.Errorf("parceiro-xyz = %+v", parceiro)
	}

	if solo := cfg.Limiter.Tokens["solo"]; solo.MaxRequests != 1 {
		t.Errorf("solo = %+v", solo)
	}
}

func TestValoresInvalidos(t *testing.T) {
	casos := map[string]map[string]string{
		"estratégia desconhecida": {"LIMITER_STRATEGY": "postgres"},
		"limite não numérico":     {"RATE_LIMIT_IP_MAX_REQUESTS": "muitas"},
		"duração inválida":        {"RATE_LIMIT_IP_BLOCK_DURATION": "cinco minutos"},
		"booleano inválido":       {"TRUST_FORWARDED_HEADERS": "talvez"},
		"token sem limite":        {"RATE_LIMIT_TOKENS": "abc123"},
		"token com limite ruim":   {"RATE_LIMIT_TOKENS": "abc123:muitas"},
		"token com bloqueio ruim": {"RATE_LIMIT_TOKENS": "abc123:10:sempre"},
		"token com campos demais": {"RATE_LIMIT_TOKENS": "abc123:10:5m:extra"},
	}

	for nome, variaveis := range casos {
		t.Run(nome, func(t *testing.T) {
			limparAmbiente(t)
			for chave, valor := range variaveis {
				t.Setenv(chave, valor)
			}

			if _, err := config.FromEnv(); err == nil {
				t.Fatal("esperava erro de configuração")
			}
		})
	}
}

func TestLoadLeArquivoEnv(t *testing.T) {
	limparAmbiente(t)

	dir := t.TempDir()
	caminho := filepath.Join(dir, ".env")
	conteudo := strings.Join([]string{
		"SERVER_PORT=7070",
		"LIMITER_STRATEGY=memory",
		"RATE_LIMIT_IP_MAX_REQUESTS=4",
		"RATE_LIMIT_TOKENS=do-arquivo:9",
	}, "\n")
	if err := os.WriteFile(caminho, []byte(conteudo), 0o600); err != nil {
		t.Fatalf("escrevendo .env: %v", err)
	}

	cfg, err := config.Load(caminho)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.ServerPort != "7070" || cfg.Limiter.IP.MaxRequests != 4 {
		t.Fatalf("configuração do arquivo não foi aplicada: %+v", cfg)
	}
	if regra, ok := cfg.Limiter.Tokens["do-arquivo"]; !ok || regra.MaxRequests != 9 {
		t.Fatalf("tokens do arquivo = %v", cfg.Limiter.Tokens)
	}
}

func TestLoadIgnoraArquivoInexistente(t *testing.T) {
	limparAmbiente(t)

	cfg, err := config.Load(filepath.Join(t.TempDir(), "nao-existe.env"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ServerPort != "8080" {
		t.Fatalf("ServerPort = %q, esperado o padrão 8080", cfg.ServerPort)
	}
}
