package settings

import (
	"encoding/json"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/magnet"
)

func TestSubscriptionDefaultsAndLegacyJSON(t *testing.T) {
	var cfg Subscription
	if err := json.Unmarshal([]byte(`{"check_time":"","preferences":{"subtitle":"required"}}`), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg = cfg.Normalized()
	if cfg.CheckTime != DefaultCheckTime || cfg.Preferences.Subtitle != magnet.PreferenceRequired ||
		cfg.Preferences.HD != magnet.DefaultPreferences().HD || !cfg.Download.AutoSwitch ||
		cfg.AutoDownload.Mode != AutoDownloadOff || cfg.AutoDownload.AccountID != "" {
		t.Fatalf("unexpected legacy defaults: %+v", cfg)
	}
	var optOut Subscription
	if err := json.Unmarshal([]byte(`{"download":{"auto_switch":false}}`), &optOut); err != nil {
		t.Fatal(err)
	}
	if optOut.Download.AutoSwitch {
		t.Fatal("explicit auto_switch=false must be preserved")
	}
}

func TestSubscriptionValidateAutoDownload(t *testing.T) {
	base := DefaultSubscription()
	for name, mutate := range map[string]func(*Subscription){
		"hour out of range": func(c *Subscription) { c.CheckTime = "25:00" },
		"unknown auto mode": func(c *Subscription) { c.AutoDownload.Mode = "everything" },
		"missing account":   func(c *Subscription) { c.AutoDownload = AutoDownload{Mode: AutoDownloadNew} },
		"unknown level":     func(c *Subscription) { c.Preferences.HD = "sometimes" },
	} {
		cfg := base
		mutate(&cfg)
		if err := cfg.Validate(); !domain.IsKind(err, domain.KindInvalid) {
			t.Errorf("%s: expected KindInvalid, got %v", name, err)
		}
	}
	for _, mode := range []AutoDownloadMode{AutoDownloadOff, AutoDownloadNew, AutoDownloadAll} {
		cfg := base
		cfg.AutoDownload = AutoDownload{Mode: mode, AccountID: " account-1 "}
		cfg = cfg.Normalized()
		if cfg.AutoDownload.Mode != mode {
			t.Fatalf("mode %s was not preserved", mode)
		}
		if mode != AutoDownloadOff && cfg.AutoDownload.AccountID != "account-1" {
			t.Fatalf("account id was not trimmed: %q", cfg.AutoDownload.AccountID)
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("mode %s: %v", mode, err)
		}
	}
}

func TestStoreReadsLegacyConfigAndRoundTrips(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := database.SaveSetting(t.Context(), store.Client, "subscription.config", map[string]any{
		"check_time": "05:30",
		"preferences": map[string]any{
			"subtitle": "required", "hd": "any", "uncensored": "exclude",
		},
	}); err != nil {
		t.Fatal(err)
	}
	settingsStore := NewStore(store.Client)
	cfg, err := settingsStore.Subscription(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CheckTime != "05:30" || cfg.Preferences.Subtitle != magnet.PreferenceRequired || cfg.AutoDownload.Mode != AutoDownloadOff {
		t.Fatalf("legacy config load mismatch: %+v", cfg)
	}
	cfg.AutoDownload = AutoDownload{Mode: AutoDownloadAll, AccountID: "account-1"}
	saved, err := settingsStore.UpdateSubscription(t.Context(), cfg)
	if err != nil || saved.AutoDownload != cfg.AutoDownload {
		t.Fatalf("update mismatch: %+v %v", saved, err)
	}
	reloaded, err := settingsStore.Subscription(t.Context())
	if err != nil || reloaded != saved {
		t.Fatalf("reload mismatch: %+v %v", reloaded, err)
	}
}
