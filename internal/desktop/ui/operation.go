package ui

import (
	"context"
	"errors"
	"sync"

	workerruntime "personal-relay/internal/desktop/runtime"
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
			var diagnostic engineError
			if errors.Is(err, workerruntime.ErrProjectAccess) {
				o.state.Error = "Podman не может открыть проект. Проверьте права на папку и метки SELinux. Для отдельной копии см. RELAY_PODMAN_RELABEL в docs/development.md."
			} else if errors.As(err, &diagnostic) {
				o.state.Error = diagnostic.Error()
			} else if errors.Is(err, context.Canceled) {
				o.state.Error = "Операция остановлена."
			} else {
				o.state.Error = operationError(o.state.Phase)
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
	case "updating":
		return "Не удалось подтвердить обновление. Подключитесь снова и проверьте версию сервера."
	case "checking":
		return "Не удалось проверить Docker. Установите и запустите Docker Desktop или локальный совместимый демон."
	case "connecting", "reconnecting":
		return "Не удалось подключиться. Проверьте адрес, данные SSH и доступность сервера."
	case "building":
		return "Не удалось собрать локальное окружение. Проверьте Docker или Podman, доступ в интернет и свободное место."
	case "installing":
		return "Не удалось настроить сервер. Проверьте SSH-доступ, Ubuntu 24.04 и доступ сервера к интернету."
	case "starting-worker":
		return "Не удалось запустить локальное окружение. Проверьте Docker или Podman и права на папку проекта."
	case "attaching":
		return "Локальное окружение не ответило. Проверьте Docker или Podman и повторите подключение."
	case "recovering":
		return "Не удалось восстановить соединение. Проверьте доступ к серверу и повторите подключение."
	case "saving":
		return "Не удалось сохранить профиль. Проверьте системное хранилище паролей или выберите хранение только до выхода."
	case "launching":
		return "Не удалось открыть терминал. Установите системный терминал и проверьте Docker или Podman."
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
