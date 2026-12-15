package tasks

import "github.com/ppxb/miyabi/internal/ent"

// Service exposes task execution wiring and notifications to business packages.
// Bus methods are promoted so callers need not unwrap the service.
type Service struct {
	*Bus
	queue    *Queue
	registry *Registry
}

func NewService(database *ent.Client, registry *Registry) *Service {
	bus := NewBus()
	return &Service{
		Bus:      bus,
		queue:    &Queue{database: database, registry: registry, bus: bus},
		registry: registry,
	}
}

func (s *Service) Queue() *Queue       { return s.queue }
func (s *Service) Registry() *Registry { return s.registry }
