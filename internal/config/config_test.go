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
