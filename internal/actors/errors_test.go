package actors

import (
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestErrNotFoundIsDomainNotFound(t *testing.T) {
	if !domain.IsKind(ErrNotFound, domain.KindNotFound) {
		t.Fatalf("kind = %v, want not found", domain.KindOf(ErrNotFound))
	}
	if message := domain.PublicMessage(ErrNotFound); message != "演员不存在" {
		t.Fatalf("message = %q", message)
	}
}
