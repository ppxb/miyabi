package emby

import (
	"context"
	"errors"
	"sync"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
)

// Targets routes media server calls and notifications to each configured server type.
type Targets struct {
	services map[string]*Service
	order    []string
	updateMu sync.Mutex // serializes config and public URL updates across services
}

func NewTargets(services ...*Service) *Targets {
	t := &Targets{services: make(map[string]*Service, len(services))}
	for _, s := range services {
		if s == nil {
			continue
		}
		kind := s.serverKind()
		if _, exists := t.services[kind]; !exists {
			t.order = append(t.order, kind)
		}
		t.services[kind] = s
	}
	for _, kind := range t.order {
		t.services[kind].setRewriteNotifier(t.NotifyUpdated)
	}
	return t
}

func (t *Targets) primary() *Service {
	if s := t.services[TypeEmby]; s != nil {
		return s
	}
	if len(t.order) > 0 {
		return t.services[t.order[0]]
	}
	return nil
}

func (t *Targets) service(kind string) (*Service, error) {
	s := t.services[normalizeKind(kind)]
	if s == nil {
		return nil, domain.E(domain.KindInvalid, "不支持的媒体服务器类型", nil)
	}
	return s, nil
}

func (t *Targets) Config(ctx context.Context, kind string) (Config, error) {
	s, err := t.service(kind)
	if err != nil {
		return Config{}, err
	}
	return s.Config(ctx)
}

func (t *Targets) UpdateConfig(ctx context.Context, kind string, cfg Config) error {
	t.updateMu.Lock()
	defer t.updateMu.Unlock()
	s, err := t.service(kind)
	if err != nil {
		return err
	}
	return s.updateConfig(ctx, cfg, func(applied Config) {
		if applied.LocalDir == "" {
			return
		}
		for _, name := range t.order {
			if name != s.serverKind() {
				t.services[name].setLocalDir(applied.LocalDir)
			}
		}
	})
}

func (t *Targets) PublicURL() string {
	if s := t.primary(); s != nil {
		return s.PublicURL()
	}
	return ""
}

func (t *Targets) UpdatePublicURL(ctx context.Context, raw string) (string, error) {
	t.updateMu.Lock()
	defer t.updateMu.Unlock()
	s := t.primary()
	if s == nil {
		return "", nil
	}
	effective, err := s.UpdatePublicURL(ctx, raw)
	if err != nil {
		return "", err
	}
	for _, name := range t.order {
		if other := t.services[name]; other != s {
			other.setPublicURL(effective)
		}
	}
	return effective, nil
}

func (t *Targets) Test(ctx context.Context, kind string, cfg Config) (ServerInfo, error) {
	s, err := t.service(kind)
	if err != nil {
		return ServerInfo{}, err
	}
	return s.Test(ctx, cfg)
}

func (t *Targets) RetryPending(ctx context.Context) error {
	var errs []error
	for _, kind := range t.order {
		errs = append(errs, t.services[kind].RetryPending(ctx))
	}
	return errors.Join(errs...)
}

func (t *Targets) NotifyUpdated(ctx context.Context, path string) error {
	var errs []error
	for _, kind := range t.order {
		errs = append(errs, t.services[kind].NotifyUpdated(ctx, path))
	}
	return errors.Join(errs...)
}

func (t *Targets) NotifyUpdatedTx(ctx context.Context, tx *ent.Tx, path string) error {
	var errs []error
	for _, kind := range t.order {
		errs = append(errs, t.services[kind].NotifyUpdatedTx(ctx, tx, path))
	}
	return errors.Join(errs...)
}

func (t *Targets) StartStartupSTRMRewrite() {
	if s := t.primary(); s != nil {
		s.StartStartupSTRMRewrite()
	}
}

func (t *Targets) Close() {
	for _, kind := range t.order {
		t.services[kind].Close()
	}
}
