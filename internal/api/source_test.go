package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ppxb/miyabi/internal/source"
)

type sourceStoreStub struct {
	replaced []source.Source
}

func (stub *sourceStoreStub) List(context.Context) ([]source.Source, error) {
	return stub.replaced, nil
}

func (stub *sourceStoreStub) Replace(_ context.Context, sources []source.Source) ([]source.Source, bool, error) {
	stub.replaced = sources
	saved := append([]source.Source(nil), sources...)
	if len(saved) > 0 {
		saved[0].Name = "Saved by service"
	}
	return saved, true, nil
}

func TestSourceUpdateReturnsSavedList(t *testing.T) {
	stub := &sourceStoreStub{}
	router := NewRouter(Dependencies{
		Access:  NewAccessGateService("", ""),
		Sources: stub,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	body, err := json.Marshal([]source.Source{
		{ID: "a", Kind: "local", Name: "A", Enabled: true, Config: map[string]string{"path": "/x"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/settings/sources", bytes.NewReader(body)))
	if response.Code != http.StatusOK {
		t.Fatalf("response = %d %s", response.Code, response.Body)
	}

	var saved []source.Source
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0].ID != "a" || saved[0].Name != "Saved by service" {
		t.Fatalf("saved = %+v", saved)
	}
	if len(stub.replaced) != 1 || stub.replaced[0].Name != "A" {
		t.Fatalf("handler sent %+v", stub.replaced)
	}
}
