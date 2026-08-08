package middleware_test

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/alair/desafio-go-rate-limiter/internal/limiter"
	"github.com/alair/desafio-go-rate-limiter/internal/limiter/memory"
	"github.com/alair/desafio-go-rate-limiter/internal/middleware"
)

func novoServidor(t *testing.T, cfg limiter.Config, opts middleware.Options) *httptest.Server {
	t.Helper()
	return novoServidorComStorage(t, memory.New(0), cfg, opts)
}

func novoServidorComStorage(t *testing.T, store limiter.Storage, cfg limiter.Config, opts middleware.Options) *httptest.Server {
	t.Helper()

	l, err := limiter.New(store, cfg)
	if err != nil {
		t.Fatalf("criando limiter: %v", err)
	}

	handler := middleware.RateLimiter(l, opts)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func configPadrao() limiter.Config {
	return limiter.Config{
		IP:    limiter.Rule{MaxRequests: 3, Window: time.Second, BlockDuration: 500 * time.Millisecond},
		Token: limiter.Rule{MaxRequests: 5, Window: time.Second, BlockDuration: 500 * time.Millisecond},
		Tokens: map[string]limiter.Rule{
			"token-vip": {MaxRequests: 8, Window: time.Second, BlockDuration: 500 * time.Millisecond},
		},
	}
}

func requisitar(t *testing.T, url, token string) *http.Response {
	t.Helper()

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("montando requisição: %v", err)
	}
	if token != "" {
		req.Header.Set(middleware.TokenHeader, token)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("executando requisição: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestRespondeOKAteOLimiteEDepois429(t *testing.T) {
	srv := novoServidor(t, configPadrao(), middleware.Options{})

	for i := 1; i <= 3; i++ {
		resp := requisitar(t, srv.URL, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("requisição %d: status = %d, esperado 200", i, resp.StatusCode)
		}
		if got := resp.Header.Get("X-RateLimit-Remaining"); got != strconv.Itoa(3-i) {
			t.Fatalf("requisição %d: X-RateLimit-Remaining = %q, esperado %q", i, got, strconv.Itoa(3-i))
		}
	}

	resp := requisitar(t, srv.URL, "")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, esperado 429", resp.StatusCode)
	}

	corpo, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("lendo corpo: %v", err)
	}
	if string(corpo) != middleware.TooManyRequestsMessage {
		t.Fatalf("corpo = %q\nesperado = %q", string(corpo), middleware.TooManyRequestsMessage)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("resposta 429 deveria trazer o header Retry-After")
	}
}

func TestMensagemDe429ELiteralmenteADoDesafio(t *testing.T) {
	const esperado = "you have reached the maximum number of requests or actions allowed within a certain time frame"
	if middleware.TooManyRequestsMessage != esperado {
		t.Fatalf("mensagem = %q, esperado %q", middleware.TooManyRequestsMessage, esperado)
	}
}

// TestTokenTemPrecedenciaSobreIP repete a regra de ouro no nível HTTP: mesmo
// cliente (mesmo IP), o header API_KEY manda.
func TestTokenTemPrecedenciaSobreIP(t *testing.T) {
	srv := novoServidor(t, configPadrao(), middleware.Options{})

	for i := 0; i < 4; i++ { // estoura o limite do IP (3)
		requisitar(t, srv.URL, "")
	}
	if resp := requisitar(t, srv.URL, ""); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("pré-condição: status sem token = %d, esperado 429", resp.StatusCode)
	}

	for i := 1; i <= 8; i++ { // limite do token-vip é 8
		resp := requisitar(t, srv.URL, "token-vip")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("requisição %d com token: status = %d, esperado 200", i, resp.StatusCode)
		}
		if kind := resp.Header.Get("X-RateLimit-Kind"); kind != limiter.KindToken {
			t.Fatalf("X-RateLimit-Kind = %q, esperado %q", kind, limiter.KindToken)
		}
		if limite := resp.Header.Get("X-RateLimit-Limit"); limite != "8" {
			t.Fatalf("X-RateLimit-Limit = %q, esperado 8 (regra do token)", limite)
		}
	}

	if resp := requisitar(t, srv.URL, "token-vip"); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status da 9ª requisição com token = %d, esperado 429", resp.StatusCode)
	}
}

func TestTokensDiferentesNaoCompartilhamCota(t *testing.T) {
	srv := novoServidor(t, configPadrao(), middleware.Options{})

	for i := 0; i < 9; i++ {
		requisitar(t, srv.URL, "token-vip")
	}
	if resp := requisitar(t, srv.URL, "outro-token"); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, esperado 200 para um token diferente", resp.StatusCode)
	}
}

func TestIPExtraidoDoRemoteAddr(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.168.1.10:54321"

	if ip := middleware.ClientIP(req, false); ip != "192.168.1.10" {
		t.Fatalf("ClientIP = %q, esperado 192.168.1.10", ip)
	}
}

func TestIPComHeadersDeProxy(t *testing.T) {
	casos := []struct {
		nome         string
		xff, xrealIP string
		confiar      bool
		esperado     string
	}{
		{"sem confiança usa o RemoteAddr", "203.0.113.7", "", false, "192.168.1.10"},
		{"X-Forwarded-For", "203.0.113.7, 70.41.3.18", "", true, "203.0.113.7"},
		{"X-Real-IP quando não há XFF", "", "203.0.113.9", true, "203.0.113.9"},
		{"sem headers cai no RemoteAddr", "", "", true, "192.168.1.10"},
	}

	for _, caso := range casos {
		t.Run(caso.nome, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = "192.168.1.10:54321"
			if caso.xff != "" {
				req.Header.Set("X-Forwarded-For", caso.xff)
			}
			if caso.xrealIP != "" {
				req.Header.Set("X-Real-IP", caso.xrealIP)
			}

			if ip := middleware.ClientIP(req, caso.confiar); ip != caso.esperado {
				t.Fatalf("ClientIP = %q, esperado %q", ip, caso.esperado)
			}
		})
	}
}

func TestClientesDiferentesTemCotasSeparadas(t *testing.T) {
	cfg := configPadrao()
	l, err := limiter.New(memory.New(0), cfg)
	if err != nil {
		t.Fatalf("criando limiter: %v", err)
	}

	handler := middleware.RateLimiter(l, middleware.Options{TrustForwardedHeaders: true})(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
	)

	chamar := func(ip string) int {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Forwarded-For", ip)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	for i := 0; i < 4; i++ {
		chamar("203.0.113.1")
	}
	if code := chamar("203.0.113.1"); code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, esperado 429 para o IP que estourou", code)
	}
	if code := chamar("203.0.113.2"); code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200 para outro IP", code)
	}
}

// storageQuebrado simula a persistência fora do ar.
type storageQuebrado struct{}

func (storageQuebrado) Increment(context.Context, string, time.Duration) (int64, error) {
	return 0, errors.New("persistência indisponível")
}
func (storageQuebrado) Block(context.Context, string, time.Duration) error {
	return errors.New("persistência indisponível")
}
func (storageQuebrado) Blocked(context.Context, string) (bool, time.Duration, error) {
	return false, 0, errors.New("persistência indisponível")
}

func TestFalhaDePersistencia(t *testing.T) {
	silencioso := log.New(io.Discard, "", 0)

	t.Run("fail closed responde 500", func(t *testing.T) {
		srv := novoServidorComStorage(t, storageQuebrado{}, configPadrao(),
			middleware.Options{Logger: silencioso})

		if resp := requisitar(t, srv.URL, ""); resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, esperado 500", resp.StatusCode)
		}
	})

	t.Run("fail open libera a requisição", func(t *testing.T) {
		srv := novoServidorComStorage(t, storageQuebrado{}, configPadrao(),
			middleware.Options{FailOpen: true, Logger: silencioso})

		if resp := requisitar(t, srv.URL, ""); resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, esperado 200", resp.StatusCode)
		}
	})
}
