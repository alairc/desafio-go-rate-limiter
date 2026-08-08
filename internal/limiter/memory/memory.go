// Package memory implementa a estratégia de persistência do limiter em memória.
//
// É a prova de que a arquitetura permite trocar o mecanismo de persistência:
// basta implementar limiter.Storage. Serve para rodar a aplicação sem Redis e
// para os testes unitários — como o estado vive no processo, não funciona com
// múltiplas instâncias da aplicação.
package memory

import (
	"context"
	"sync"
	"time"
)

type contador struct {
	valor   int64
	expiraA time.Time
}

// Storage guarda contadores e bloqueios em mapas protegidos por mutex.
type Storage struct {
	mu         sync.Mutex
	contadores map[string]contador
	bloqueios  map[string]time.Time

	agora func() time.Time // injetável nos testes

	pararJanitor chan struct{}
	umaVez       sync.Once
}

// New cria o storage em memória com uma rotina de limpeza a cada intervalo.
// Use intervalo <= 0 para desligar a limpeza automática.
func New(intervaloLimpeza time.Duration) *Storage {
	s := &Storage{
		contadores:   map[string]contador{},
		bloqueios:    map[string]time.Time{},
		agora:        time.Now,
		pararJanitor: make(chan struct{}),
	}
	if intervaloLimpeza > 0 {
		go s.janitor(intervaloLimpeza)
	}
	return s
}

// Increment soma 1 ao contador da chave dentro da janela fixa atual.
func (s *Storage) Increment(_ context.Context, key string, window time.Duration) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	agora := s.agora()
	c, ok := s.contadores[key]
	if !ok || !agora.Before(c.expiraA) {
		c = contador{expiraA: agora.Add(window)}
	}
	c.valor++
	s.contadores[key] = c
	return c.valor, nil
}

// Block marca a chave como bloqueada pelo tempo informado.
func (s *Storage) Block(_ context.Context, key string, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bloqueios[key] = s.agora().Add(ttl)
	return nil
}

// Blocked informa se a chave está bloqueada e quanto tempo falta para liberar.
func (s *Storage) Blocked(_ context.Context, key string) (bool, time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ate, ok := s.bloqueios[key]
	if !ok {
		return false, 0, nil
	}
	agora := s.agora()
	if !agora.Before(ate) {
		delete(s.bloqueios, key)
		return false, 0, nil
	}
	return true, ate.Sub(agora), nil
}

// Close encerra a rotina de limpeza.
func (s *Storage) Close() error {
	s.umaVez.Do(func() { close(s.pararJanitor) })
	return nil
}

func (s *Storage) janitor(intervalo time.Duration) {
	ticker := time.NewTicker(intervalo)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.limpar()
		case <-s.pararJanitor:
			return
		}
	}
}

func (s *Storage) limpar() {
	s.mu.Lock()
	defer s.mu.Unlock()
	agora := s.agora()
	for k, c := range s.contadores {
		if !agora.Before(c.expiraA) {
			delete(s.contadores, k)
		}
	}
	for k, ate := range s.bloqueios {
		if !agora.Before(ate) {
			delete(s.bloqueios, k)
		}
	}
}
