package tokens

import (
	"path/filepath"
	"testing"
	"time"
)

// TestLookupCodexModels: Codex reports bare OpenAI names. They price from the
// explicit table with no catalog, from the catalog's openai/<name> entry when
// it has one (the catalog wins), and an unknown name is unpriced, not $0.
func TestLookupCodexModels(t *testing.T) {
	SetCatalogDir(t.TempDir())
	SetStateCatalogDir(func() string { return t.TempDir() })
	t.Cleanup(func() { SetCatalogDir(""); SetStateCatalogDir(nil) })

	m := Lookup("gpt-6.3-astra")
	if !m.HasPricing() || m.Source != "built-in" || m.Pricing.InputPerMTok != 6.4 || m.Pricing.OutputPerMTok != 32 || m.Pricing.CacheReadPerMTok != 0.32 {
		t.Errorf("table price = %+v (source %q)", m.Pricing, m.Source)
	}
	if u := (Usage{Input: 1_000_000, CacheRead: 1_000_000, Output: 1_000_000}); m.Pricing.Cost(u) != 6.4+0.32+32 {
		t.Errorf("cost = %v", m.Pricing.Cost(u))
	}
	if u := Lookup("gpt-9-nova"); u.HasPricing() || u.Known {
		t.Errorf("unknown gpt model priced: %+v", u)
	}
	// A prefix walk must not price a newer unknown model at an older one's rates.
	if Lookup("gpt-6.4-astra").HasPricing() {
		t.Error("gpt-6.4-astra inherited another model's price")
	}

	dir := t.TempDir()
	writeCat(t, filepath.Join(dir, "nous-models-x.json"), "openai/gpt-6.3-astra", "0.000001", time.Now())
	SetCatalogDir(dir)
	if c := Lookup("gpt-6.3-astra"); c.Source != "catalog" || c.Pricing.InputPerMTok != 1 {
		t.Errorf("catalog should win: source %q input %v", c.Source, c.Pricing.InputPerMTok)
	}
}
