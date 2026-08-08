// Package middleware adapta o limiter para o mundo HTTP.
//
// Aqui mora só a tradução: extrair IP e token da requisição, chamar o limiter e
// escrever a resposta. Nenhuma regra de negócio.
package middleware

import (
	"log"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/alair/desafio-go-rate-limiter/internal/limiter"
)

const (
	// TokenHeader é o header onde o token de acesso é procurado.
	TokenHeader = "API_KEY"

	// TooManyRequestsMessage é o corpo exigido pelo desafio na resposta 429.
	TooManyRequestsMessage = "you have reached the maximum number of requests or actions allowed within a certain time frame"
)

// Options ajusta o comportamento do middleware.
type Options struct {
	// TrustForwardedHeaders faz o IP ser lido de X-Forwarded-For / X-Real-IP
	// quando a aplicação roda atrás de um proxy reverso confiável.
	TrustForwardedHeaders bool

	// FailOpen decide o que fazer se a persistência falhar (Redis fora do ar):
	// true libera a requisição, false (padrão) responde 500.
	FailOpen bool

	// Logger recebe os erros de persistência. Opcional.
	Logger *log.Logger
}

// RateLimiter devolve o middleware que aplica o limiter a cada requisição.
func RateLimiter(l *limiter.Limiter, opts Options) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := ClientIP(r, opts.TrustForwardedHeaders)
			token := strings.TrimSpace(r.Header.Get(TokenHeader))

			decision, err := l.Allow(r.Context(), ip, token)
			if err != nil {
				opts.logf("rate limiter: %v", err)
				if opts.FailOpen {
					next.ServeHTTP(w, r)
					return
				}
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}

			w.Header().Set("X-RateLimit-Kind", decision.Kind)
			if decision.Limit > 0 {
				w.Header().Set("X-RateLimit-Limit", strconv.FormatInt(decision.Limit, 10))
			}

			if !decision.Allowed {
				segundos := int64(math.Ceil(decision.RetryAfter.Seconds()))
				if segundos < 1 {
					segundos = 1
				}
				w.Header().Set("Retry-After", strconv.FormatInt(segundos, 10))
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(TooManyRequestsMessage))
				return
			}

			if decision.Remaining >= 0 {
				w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(decision.Remaining, 10))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ClientIP extrai o IP do cliente da requisição.
func ClientIP(r *http.Request, trustForwardedHeaders bool) string {
	if trustForwardedHeaders {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			primeiro := strings.TrimSpace(strings.Split(xff, ",")[0])
			if primeiro != "" {
				return primeiro
			}
		}
		if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
			return xrip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return host
}

func (o Options) logf(formato string, args ...any) {
	if o.Logger != nil {
		o.Logger.Printf(formato, args...)
		return
	}
	log.Printf(formato, args...)
}
