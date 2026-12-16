package metadata

import "time"

// SourcePolicy describes how one source participates in resolution. The service
// no longer switches on source IDs; each provider reports its own policy.
type SourcePolicy struct {
	// Order is the query and merge order; lower values are preferred.
	Order int
	// Timeout bounds one shared fetch for this source.
	Timeout time.Duration
	// Supplemental sources share the supplemental slots and failure cooldown.
	Supplemental bool
	// Official marks a studio's own catalogue. Wait for it on supported codes
	// without moving it into the shared FANZA/JavDB request pool.
	Official bool
	// PlotFallback marks the source whose plot fills in only when no other
	// source has one.
	PlotFallback bool
}

// DefaultSourcePolicy is the policy of a best-effort community source: queried
// after the official sources with the common timeout.
func DefaultSourcePolicy() SourcePolicy {
	return SourcePolicy{Timeout: 25 * time.Second, Supplemental: true}
}

func (s *Service) order(id string) int {
	if source := s.sources[id]; source != nil {
		return source.Policy().Order
	}
	return 0
}

func (s *Service) primary(id string) bool {
	source := s.sources[id]
	return source != nil && !source.Policy().Supplemental
}

func (s *Service) plotFallback(provider string) bool {
	source := s.sources[provider]
	return source != nil && source.Policy().PlotFallback
}

// fallbackSource returns the enabled source that supplies fallback metadata.
func (s *Service) fallbackSource() Source {
	for _, setting := range s.Settings() {
		if !setting.Enabled {
			continue
		}
		if source := s.sources[setting.ID]; source != nil && source.Policy().PlotFallback {
			return source
		}
	}
	return nil
}
