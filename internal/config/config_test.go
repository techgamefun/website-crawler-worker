package config

import "testing"

func TestLoadWithLookupUsesPlatformPortUnlessAddressIsExplicit(t *testing.T) {
	values := map[string]string{"PORT": "8123"}
	lookup := func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}

	cfg, err := LoadWithLookup(lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Address != ":8123" {
		t.Fatalf("address = %q, want :8123", cfg.Address)
	}

	values["HTTP_ADDR"] = ":9000"
	cfg, err = LoadWithLookup(lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Address != ":9000" {
		t.Fatalf("explicit address = %q, want :9000", cfg.Address)
	}
}
