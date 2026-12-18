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
		queue:    &Queue{database: database, registry: registry, bus: bus, errorMessage: defaultErrorMessage},
		registry: registry,
	}
}

// SetErrorFormatter configures how task errors are summarized for task views.
func (s *Service) SetErrorFormatter(format func(error) string) {
	if format == nil {
		format = defaultErrorMessage
	}
	s.queue.errorMessage = format
}

func (s *Service) Queue() *Queue       { return s.queue }
func (s *Service) Registry() *Registry { return s.registry }
