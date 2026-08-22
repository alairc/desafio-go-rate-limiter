// Comando server sobe a aplicação web protegida pelo rate limiter.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"time"

	"github.com/alair/desafio-go-rate-limiter/internal/config"
	"github.com/alair/desafio-go-rate-limiter/internal/limiter"
	"github.com/alair/desafio-go-rate-limiter/internal/limiter/memory"
	"github.com/alair/desafio-go-rate-limiter/internal/limiter/redisstore"
	"github.com/alair/desafio-go-rate-limiter/internal/middleware"
)

func main() {
	logger := log.New(os.Stdout, "", log.LstdFlags)

	if err := run(logger); err != nil {
		logger.Printf("erro fatal: %v", err)
		os.Exit(1)
	}
}

func run(logger *log.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, cancelar := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancelar()

	storage, fechar, err := novaEstrategia(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() {
		if err := fechar(); err != nil {
			logger.Printf("erro ao fechar a estratégia de persistência: %v", err)
		}
	}()

	rateLimiter, err := limiter.New(storage, cfg.Limiter)
	if err != nil {
		return err
	}

	proteger := middleware.RateLimiter(rateLimiter, middleware.Options{
		TrustForwardedHeaders: cfg.TrustForwardedHeaders,
		FailOpen:              cfg.FailOpen,
		Logger:                logger,
	})

	limitado := http.NewServeMux()
	limitado.HandleFunc("/", handlerRaiz)

	raiz := http.NewServeMux()
	raiz.HandleFunc("/health", handlerHealth) // fora do limiter, para o healthcheck
	raiz.Handle("/", proteger(limitado))

	servidor := &http.Server{
		Addr:         ":" + cfg.ServerPort,
		Handler:      raiz,
		ReadTimeout:  cfg.ServerReadTimeout,
		WriteTimeout: cfg.ServerWriteTimeout,
	}

	logConfiguracao(logger, cfg)

	erros := make(chan error, 1)
	go func() {
		logger.Printf("servidor ouvindo em http://localhost:%s", cfg.ServerPort)
		if err := servidor.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			erros <- err
		}
	}()

	select {
	case err := <-erros:
		return err
	case <-ctx.Done():
		logger.Println("encerrando...")
	}

	ctxDesligar, cancelarDesligar := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelarDesligar()
	return servidor.Shutdown(ctxDesligar)
}

// novaEstrategia escolhe a implementação de persistência conforme LIMITER_STRATEGY.
// É o único ponto do código que conhece as implementações concretas.
func novaEstrategia(ctx context.Context, cfg *config.Config) (limiter.Storage, func() error, error) {
	switch cfg.Strategy {
	case config.StrategyMemory:
		store := memory.New(time.Minute)
		return store, store.Close, nil
	case config.StrategyRedis:
		ctxConexao, cancelar := context.WithTimeout(ctx, 10*time.Second)
		defer cancelar()
		store, err := redisstore.New(ctxConexao, redisstore.Options{
			Addr:     cfg.Redis.Addr,
			Password: cfg.Redis.Password,
			DB:       cfg.Redis.DB,
		})
		if err != nil {
			return nil, nil, err
		}
		return store, store.Close, nil
	default:
		return nil, nil, fmt.Errorf("estratégia de persistência desconhecida: %q", cfg.Strategy)
	}
}

func handlerRaiz(w http.ResponseWriter, r *http.Request) {
	resposta := map[string]any{
		"message": "request allowed",
		"path":    r.URL.Path,
		"time":    time.Now().UTC().Format(time.RFC3339Nano),
	}
	if limite := w.Header().Get("X-RateLimit-Limit"); limite != "" {
		resposta["limit"] = limite
		resposta["remaining"] = w.Header().Get("X-RateLimit-Remaining")
		resposta["limited_by"] = w.Header().Get("X-RateLimit-Kind")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resposta)
}

func handlerHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = io.WriteString(w, `{"status":"ok"}`)
}

func logConfiguracao(logger *log.Logger, cfg *config.Config) {
	logger.Printf("estratégia de persistência: %s", cfg.Strategy)
	if cfg.Strategy == config.StrategyRedis {
		logger.Printf("redis: %s (db %d)", cfg.Redis.Addr, cfg.Redis.DB)
	}
	logger.Printf("limite por IP: %d req a cada %s, bloqueio de %s",
		cfg.Limiter.IP.MaxRequests, cfg.Limiter.IP.Window, cfg.Limiter.IP.BlockDuration)
	logger.Printf("limite padrão por token: %d req a cada %s, bloqueio de %s",
		cfg.Limiter.Token.MaxRequests, cfg.Limiter.Token.Window, cfg.Limiter.Token.BlockDuration)

	tokens := make([]string, 0, len(cfg.Limiter.Tokens))
	for token := range cfg.Limiter.Tokens {
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	for _, token := range tokens {
		regra := cfg.Limiter.Tokens[token]
		logger.Printf("token %q: %d req a cada %s, bloqueio de %s",
			token, regra.MaxRequests, regra.Window, regra.BlockDuration)
	}
}
