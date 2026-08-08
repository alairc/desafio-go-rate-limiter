package limiter_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alair/desafio-go-rate-limiter/internal/limiter"
	"github.com/alair/desafio-go-rate-limiter/internal/limiter/memory"
)

const janela = 200 * time.Millisecond

func novoLimiter(t *testing.T, cfg limiter.Config) *limiter.Limiter {
	t.Helper()
	store := memory.New(0)
	t.Cleanup(func() { _ = store.Close() })

	l, err := limiter.New(store, cfg)
	if err != nil {
		t.Fatalf("criando limiter: %v", err)
	}
	return l
}

func configPadrao() limiter.Config {
	return limiter.Config{
		IP:    limiter.Rule{MaxRequests: 3, Window: janela, BlockDuration: 300 * time.Millisecond},
		Token: limiter.Rule{MaxRequests: 5, Window: janela, BlockDuration: 300 * time.Millisecond},
		Tokens: map[string]limiter.Rule{
			"token-vip":      {MaxRequests: 10, Window: janela, BlockDuration: 300 * time.Millisecond},
			"token-apertado": {MaxRequests: 1, Window: janela, BlockDuration: 300 * time.Millisecond},
		},
	}
}

func allow(t *testing.T, l *limiter.Limiter, ip, token string) limiter.Decision {
	t.Helper()
	d, err := l.Allow(context.Background(), ip, token)
	if err != nil {
		t.Fatalf("Allow(%q, %q): erro inesperado: %v", ip, token, err)
	}
	return d
}

func TestPermiteAteOLimitePorIP(t *testing.T) {
	l := novoLimiter(t, configPadrao())

	for i := 1; i <= 3; i++ {
		d := allow(t, l, "10.0.0.1", "")
		if !d.Allowed {
			t.Fatalf("requisição %d deveria passar (limite 3)", i)
		}
		if d.Kind != limiter.KindIP {
			t.Fatalf("requisição %d: critério = %q, esperado %q", i, d.Kind, limiter.KindIP)
		}
		if querRestante := int64(3 - i); d.Remaining != querRestante {
			t.Fatalf("requisição %d: restante = %d, esperado %d", i, d.Remaining, querRestante)
		}
	}

	d := allow(t, l, "10.0.0.1", "")
	if d.Allowed {
		t.Fatal("a 4ª requisição deveria ser bloqueada")
	}
	if d.RetryAfter <= 0 {
		t.Fatalf("RetryAfter = %s, esperado maior que zero", d.RetryAfter)
	}
}

func TestIPsDiferentesTemContadoresIndependentes(t *testing.T) {
	l := novoLimiter(t, configPadrao())

	for i := 0; i < 4; i++ {
		allow(t, l, "10.0.0.1", "")
	}

	if d := allow(t, l, "10.0.0.2", ""); !d.Allowed {
		t.Fatal("o bloqueio de um IP não pode afetar outro IP")
	}
}

func TestBloqueioPersisteMesmoParandoDeEnviar(t *testing.T) {
	cfg := configPadrao()
	cfg.IP = limiter.Rule{MaxRequests: 2, Window: 50 * time.Millisecond, BlockDuration: 400 * time.Millisecond}
	l := novoLimiter(t, cfg)

	for i := 0; i < 3; i++ { // estoura o limite de 2
		allow(t, l, "10.0.0.9", "")
	}

	// A janela de contagem já expirou, mas o bloqueio ainda não.
	time.Sleep(150 * time.Millisecond)
	if d := allow(t, l, "10.0.0.9", ""); d.Allowed {
		t.Fatal("o IP deveria continuar bloqueado enquanto durar o tempo de bloqueio")
	}

	// Depois do tempo de bloqueio, volta a passar.
	time.Sleep(350 * time.Millisecond)
	if d := allow(t, l, "10.0.0.9", ""); !d.Allowed {
		t.Fatal("o IP deveria ser liberado após o tempo de bloqueio")
	}
}

func TestJanelaReiniciaContagem(t *testing.T) {
	cfg := configPadrao()
	cfg.IP = limiter.Rule{MaxRequests: 2, Window: 100 * time.Millisecond, BlockDuration: time.Minute}
	l := novoLimiter(t, cfg)

	allow(t, l, "10.0.0.7", "")
	allow(t, l, "10.0.0.7", "")

	time.Sleep(150 * time.Millisecond) // nova janela

	d := allow(t, l, "10.0.0.7", "")
	if !d.Allowed {
		t.Fatal("a contagem deveria reiniciar na janela seguinte")
	}
	if d.Used != 1 {
		t.Fatalf("Used = %d, esperado 1 no início da nova janela", d.Used)
	}
}

// TestTokenSobrepoeIP é a "regra de ouro" do desafio: o limite do token vale
// mesmo quando o IP já estourou seu próprio limite.
func TestTokenSobrepoeIP(t *testing.T) {
	l := novoLimiter(t, configPadrao())
	const ip = "10.0.0.5"

	for i := 0; i < 5; i++ { // limite do IP é 3: estoura e bloqueia o IP
		allow(t, l, ip, "")
	}
	if d := allow(t, l, ip, ""); d.Allowed {
		t.Fatal("pré-condição: o IP deveria estar bloqueado")
	}

	// Mesmo IP, agora com token de 10 req/janela.
	for i := 1; i <= 10; i++ {
		d := allow(t, l, ip, "token-vip")
		if !d.Allowed {
			t.Fatalf("requisição %d com token-vip deveria passar apesar do IP bloqueado", i)
		}
		if d.Kind != limiter.KindToken {
			t.Fatalf("critério = %q, esperado %q", d.Kind, limiter.KindToken)
		}
		if d.Limit != 10 {
			t.Fatalf("limite aplicado = %d, esperado 10 (regra do token)", d.Limit)
		}
	}

	if d := allow(t, l, ip, "token-vip"); d.Allowed {
		t.Fatal("a 11ª requisição do token-vip deveria ser bloqueada")
	}
}

// TestTokenMaisRestritivoQueOIP mostra que a precedência não é "o maior limite
// vence": o que vale é a regra do token, mesmo que ela seja menor que a do IP.
func TestTokenMaisRestritivoQueOIP(t *testing.T) {
	l := novoLimiter(t, configPadrao())
	const ip = "10.0.0.6"

	if d := allow(t, l, ip, "token-apertado"); !d.Allowed {
		t.Fatal("a 1ª requisição deveria passar (limite 1)")
	}
	d := allow(t, l, ip, "token-apertado")
	if d.Allowed {
		t.Fatal("a 2ª requisição deveria ser bloqueada pelo limite do token, mesmo com o IP livre")
	}
	if d.Limit != 1 {
		t.Fatalf("limite aplicado = %d, esperado 1 (regra do token)", d.Limit)
	}

	// O IP continua livre para requisições sem token.
	if d := allow(t, l, ip, ""); !d.Allowed {
		t.Fatal("o bloqueio do token não deveria bloquear o IP")
	}
}

func TestTokenDesconhecidoUsaRegraPadraoDeToken(t *testing.T) {
	l := novoLimiter(t, configPadrao())

	for i := 1; i <= 5; i++ { // regra padrão de token: 5
		if d := allow(t, l, "10.0.0.8", "token-nao-cadastrado"); !d.Allowed {
			t.Fatalf("requisição %d deveria passar pela regra padrão de token", i)
		}
	}
	if d := allow(t, l, "10.0.0.8", "token-nao-cadastrado"); d.Allowed {
		t.Fatal("a 6ª requisição deveria ser bloqueada pela regra padrão de token")
	}
}

func TestTokensDiferentesTemContadoresIndependentes(t *testing.T) {
	l := novoLimiter(t, configPadrao())

	for i := 0; i < 2; i++ {
		allow(t, l, "10.0.0.1", "token-apertado")
	}
	if d := allow(t, l, "10.0.0.2", "token-vip"); !d.Allowed {
		t.Fatal("o bloqueio de um token não pode afetar outro token")
	}
}

func TestRegraSemLimitePermiteTudo(t *testing.T) {
	l := novoLimiter(t, limiter.Config{
		IP:    limiter.Rule{MaxRequests: 0},
		Token: limiter.Rule{MaxRequests: 3, Window: janela, BlockDuration: janela},
	})

	for i := 0; i < 50; i++ {
		if d := allow(t, l, "10.0.0.1", ""); !d.Allowed {
			t.Fatalf("requisição %d deveria passar: limite 0 significa sem limite", i)
		}
	}
}

func TestAllowSemIdentificador(t *testing.T) {
	l := novoLimiter(t, configPadrao())

	if _, err := l.Allow(context.Background(), "", ""); !errors.Is(err, limiter.ErrNoIdentifier) {
		t.Fatalf("erro = %v, esperado %v", err, limiter.ErrNoIdentifier)
	}
}

func TestRuleForAplicaPrecedencia(t *testing.T) {
	l := novoLimiter(t, configPadrao())

	casos := []struct {
		nome      string
		ip, token string
		querKind  string
		querChave string
		querMax   int64
	}{
		{"sem token usa o ip", "10.0.0.1", "", limiter.KindIP, "10.0.0.1", 3},
		{"token cadastrado", "10.0.0.1", "token-vip", limiter.KindToken, "token-vip", 10},
		{"token desconhecido", "10.0.0.1", "token-x", limiter.KindToken, "token-x", 5},
		{"token com espaços é ignorado", "10.0.0.1", "   ", limiter.KindIP, "10.0.0.1", 3},
	}

	for _, caso := range casos {
		t.Run(caso.nome, func(t *testing.T) {
			kind, chave, regra := l.RuleFor(caso.ip, caso.token)
			if kind != caso.querKind || chave != caso.querChave || regra.MaxRequests != caso.querMax {
				t.Fatalf("RuleFor = (%q, %q, %d), esperado (%q, %q, %d)",
					kind, chave, regra.MaxRequests, caso.querKind, caso.querChave, caso.querMax)
			}
		})
	}
}

// TestConcorrenciaRespeitaOLimite garante que o contador não "vaza" requisições
// quando muitas chegam ao mesmo tempo (rodar com -race).
func TestConcorrenciaRespeitaOLimite(t *testing.T) {
	cfg := configPadrao()
	cfg.IP = limiter.Rule{MaxRequests: 20, Window: 2 * time.Second, BlockDuration: 2 * time.Second}
	l := novoLimiter(t, cfg)

	const total = 100
	var wg sync.WaitGroup
	permitidas := make(chan struct{}, total)

	for i := 0; i < total; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := l.Allow(context.Background(), "10.0.0.100", "")
			if err != nil {
				t.Errorf("Allow: %v", err)
				return
			}
			if d.Allowed {
				permitidas <- struct{}{}
			}
		}()
	}
	wg.Wait()
	close(permitidas)

	if n := len(permitidas); n != 20 {
		t.Fatalf("permitidas = %d, esperado exatamente 20", n)
	}
}

func TestNewValidaConfiguracao(t *testing.T) {
	store := memory.New(0)
	t.Cleanup(func() { _ = store.Close() })

	casos := map[string]limiter.Config{
		"janela zerada":   {IP: limiter.Rule{MaxRequests: 5, Window: 0, BlockDuration: time.Minute}},
		"bloqueio zerado": {IP: limiter.Rule{MaxRequests: 5, Window: time.Second}},
		"token inválido": {
			IP:     limiter.Rule{MaxRequests: 5, Window: time.Second, BlockDuration: time.Minute},
			Tokens: map[string]limiter.Rule{"x": {MaxRequests: 5}},
		},
	}

	for nome, cfg := range casos {
		t.Run(nome, func(t *testing.T) {
			if _, err := limiter.New(store, cfg); err == nil {
				t.Fatal("esperava erro de validação")
			}
		})
	}

	if _, err := limiter.New(nil, configPadrao()); err == nil {
		t.Fatal("esperava erro ao criar limiter sem storage")
	}
}
