package tokens

// openaiModels prices the OpenAI models Codex CLI runs (gpt-6.x), for
// machines whose cached catalog (internal/pricecache) predates them or is
// absent: when the catalog has the model it wins (see Lookup). Prices are
// $/MTok from the Nous catalog's openai/<model> entries as cached on
// 2026-12-17; OpenAI does not bill cache writes separately, so the write
// price follows the catalog's input_cache_write. A model missing here and
// from the catalog is unpriced: its cost is unknown, never $0.
var openaiModels = map[string]Pricing{
	"gpt-6.3-astra": {InputPerMTok: 6.40, OutputPerMTok: 32.00, CacheReadPerMTok: 0.32, CacheCreatePerMTok: 8.00},
	"gpt-6.2-astra": {InputPerMTok: 8.00, OutputPerMTok: 40.00, CacheReadPerMTok: 0.40, CacheCreatePerMTok: 10.00},
	"gpt-6-astra":   {InputPerMTok: 10.00, OutputPerMTok: 50.00, CacheReadPerMTok: 1.00, CacheCreatePerMTok: 12.50},
	"gpt-6.2-sol":   {InputPerMTok: 2.00, OutputPerMTok: 10.00, CacheReadPerMTok: 0.10, CacheCreatePerMTok: 2.50},
	"gpt-6.1-sol":   {InputPerMTok: 2.00, OutputPerMTok: 10.00, CacheReadPerMTok: 0.10, CacheCreatePerMTok: 2.50},
	"gpt-6-sol":     {InputPerMTok: 2.00, OutputPerMTok: 10.00, CacheReadPerMTok: 0.20, CacheCreatePerMTok: 2.50},
	"gpt-6.1-terra": {InputPerMTok: 1.00, OutputPerMTok: 5.00, CacheReadPerMTok: 0.05, CacheCreatePerMTok: 1.25},
	"gpt-6-luna":    {InputPerMTok: 0.10, OutputPerMTok: 0.50, CacheReadPerMTok: 0.01, CacheCreatePerMTok: 0.125},
}

func init() {
	for key, p := range openaiModels {
		builtins[key] = Model{
			Key:           key,
			Family:        FamilyGPT,
			Label:         key,
			Short:         key,
			ContextWindow: 1_050_000,
			Pricing:       p,
			Known:         true,
		}
	}
}
