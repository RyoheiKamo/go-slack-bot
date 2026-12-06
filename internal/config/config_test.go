package config

import (
	"net/netip"
	"slices"
	"testing"
)

func TestPrefixesEnv(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", " 10.0.0.0/8, 127.0.0.1 ,::1,192.168.1.10/24,")

	got, err := prefixesEnv("TRUSTED_PROXIES")
	if err != nil {
		t.Fatal(err)
	}

	want := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("127.0.0.1/32"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("192.168.1.0/24"),
	}

	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	t.Setenv("TRUSTED_PROXIES", "")

	if got, err := prefixesEnv("TRUSTED_PROXIES"); err != nil || len(got) != 0 {
		t.Errorf("empty = %v %v", got, err)
	}

	t.Setenv("TRUSTED_PROXIES", "not-an-ip")

	if _, err := prefixesEnv("TRUSTED_PROXIES"); err == nil {
		t.Error("expected error for invalid value")
	}
}

func TestLoad_Anthropic(t *testing.T) {
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_MODEL", "ANTHROPIC_EFFORT", "ANTHROPIC_MAX_TOKENS", "ANTHROPIC_TIMEOUT", "ANTHROPIC_REFUSAL_FALLBACK"} {
		t.Setenv(k, "")
	}

	if _, err := Load(RequireAnthropic); err == nil {
		t.Fatal("expected error when ANTHROPIC_API_KEY is empty")
	}

	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")

	cfg, err := Load(RequireAnthropic)
	if err != nil {
		t.Fatal(err)
	}

	a := cfg.Anthropic
	if a.APIKey != "sk-ant-test" || a.BaseURL != "https://api.anthropic.com" || a.Model == "" ||
		a.Effort != "medium" || a.MaxTokens != 16000 || a.Timeout.Seconds() != 90 || !a.RefusalFallback {
		t.Errorf("defaults = %+v", a)
	}

	t.Setenv("ANTHROPIC_EFFORT", "low")
	t.Setenv("ANTHROPIC_REFUSAL_FALLBACK", "false")

	if cfg, err = Load(RequireAnthropic); err != nil || cfg.Anthropic.Effort != "low" || cfg.Anthropic.RefusalFallback {
		t.Errorf("cfg = %+v err = %v", cfg.Anthropic, err)
	}

	for k, v := range map[string]string{
		"ANTHROPIC_EFFORT":     "extreme",
		"ANTHROPIC_MAX_TOKENS": "0",
		"ANTHROPIC_TIMEOUT":    "-1",
	} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)

			if _, err := Load(RequireAnthropic); err == nil {
				t.Errorf("%s=%s: expected error", k, v)
			}
		})
	}
}
