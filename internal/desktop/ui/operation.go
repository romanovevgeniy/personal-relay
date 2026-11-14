package ui

import (
	"context"
	"errors"
	"sync"
)

var errBusy = errors.New("operation already in progress")

type operationState struct {
	Busy  bool   `json:"busy"`
	Phase string `json:"phase,omitempty"`
	Error string `json:"error,omitempty"`
}
type operation struct {
	mu     sync.Mutex
	state  operationState
	cancel context.CancelFunc
	done   chan struct{}
}

func (o *operation) start(phase string, fn func(context.Context) error) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.state.Busy {
		return errBusy
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	o.cancel = cancel
	o.done = done
	o.state = operationState{Busy: true, Phase: phase}
	go func() {
		err := fn(ctx)
		cancel()
		o.mu.Lock()
		o.state.Busy = false
		if err != nil {
			if errors.Is(err, context.Canceled) {
				o.state.Error = "Операция остановлена."
			} else {
				o.state.Error = operationError(phase)
			}
		}
		o.cancel = nil
		close(done)
		o.mu.Unlock()
	}()
	return nil
}
func operationError(phase string) string {
	switch phase {
	case "connecting", "reconnecting":
		return "Не удалось подключиться. Проверьте доступ к серверу и данные SSH."
	case "installing":
		return "Не удалось завершить настройку. Проверьте Docker и доступ к серверу."
	case "saving":
		return "Не удалось сохранить профиль. Проверьте системное хранилище паролей."
	default:
		return "Не удалось выполнить действие. Проверьте подключение и повторите попытку."
	}
}
func (o *operation) snapshot() operationState { o.mu.Lock(); defer o.mu.Unlock(); return o.state }
func (o *operation) wait(ctx context.Context) error {
	o.mu.Lock()
	done := o.done
	o.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (o *operation) cancelAndWait(ctx context.Context) error {
	o.mu.Lock()
	cancel := o.cancel
	done := o.done
	if cancel != nil {
		cancel()
	}
	o.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (o *operation) progress(phase string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.state.Busy {
		o.state.Phase = phase
	}
}
