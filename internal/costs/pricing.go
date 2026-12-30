package costs

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// ModelPrice holds per-model pricing in microdollars per million tokens.
type ModelPrice struct {
	InputPerMtokMicro      int64
	OutputPerMtokMicro     int64
	CacheReadPerMtokMicro  int64
	CacheWritePerMtokMicro int64
}

// PriceOverride holds user-configured pricing in USD per million tokens.
type PriceOverride struct {
	InputPerMtok      float64 `toml:"input_per_mtok"`
	OutputPerMtok     float64 `toml:"output_per_mtok"`
	CacheReadPerMtok  float64 `toml:"cache_read_per_mtok"`
	CacheWritePerMtok float64 `toml:"cache_write_per_mtok"`
}

// PricerConfig configures the Pricer.
type PricerConfig struct {
	CachePath string
	Overrides map[string]PriceOverride
}

// Pricer resolves model pricing with fallback: override > cache > hardcoded.
type Pricer struct {
	defaults  map[string]ModelPrice
	cached    map[string]ModelPrice
	overrides map[string]ModelPrice
	cachePath string
	cacheTime time.Time
}

type pricingCacheFile struct {
	FetchedAt time.Time                    `json:"fetched_at"`
	Models    map[string]pricingCacheModel `json:"models"`
}

type pricingCacheModel struct {
	InputPerMtok      float64 `json:"input_per_mtok"`
	OutputPerMtok     float64 `json:"output_per_mtok"`
	CacheReadPerMtok  float64 `json:"cache_read_per_mtok"`
	CacheWritePerMtok float64 `json:"cache_write_per_mtok"`
}

func usdToMicro(usd float64) int64 {
	return int64(math.Round(usd * 1_000_000))
}

func (m pricingCacheModel) price() ModelPrice {
	return ModelPrice{
		InputPerMtokMicro:      usdToMicro(m.InputPerMtok),
		OutputPerMtokMicro:     usdToMicro(m.OutputPerMtok),
		CacheReadPerMtokMicro:  usdToMicro(m.CacheReadPerMtok),
		CacheWritePerMtokMicro: usdToMicro(m.CacheWritePerMtok),
	}
}

// defaultPrices is the built-in price table in USD per million tokens: the
// Pricer's last fallback and what the Fetcher writes to pricing.json. Cache
// writes are the 5-minute rate; a zero rate means the provider bills none.
var defaultPrices = map[string]pricingCacheModel{
	// Anthropic: https://platform.claude.com/docs/en/about-claude/pricing
	// (writes 1.25x input; Haiku 5.5 at its rate for prompts up to 100K).
	"claude-fable-5-2":  {InputPerMtok: 8, OutputPerMtok: 40, CacheReadPerMtok: 0.20, CacheWritePerMtok: 10},
	"claude-fable-5-1":  {InputPerMtok: 10, OutputPerMtok: 50, CacheReadPerMtok: 0.25, CacheWritePerMtok: 12.50},
	"claude-fable-5":    {InputPerMtok: 10, OutputPerMtok: 50, CacheReadPerMtok: 1, CacheWritePerMtok: 12.50},
	"claude-opus-5-5":   {InputPerMtok: 4, OutputPerMtok: 20, CacheReadPerMtok: 0.20, CacheWritePerMtok: 5},
	"claude-opus-4-7":   {InputPerMtok: 5, OutputPerMtok: 25, CacheReadPerMtok: 0.50, CacheWritePerMtok: 6.25},
	"claude-opus-4-6":   {InputPerMtok: 5, OutputPerMtok: 25, CacheReadPerMtok: 0.50, CacheWritePerMtok: 6.25},
	"claude-sonnet-5-5": {InputPerMtok: 2, OutputPerMtok: 10, CacheReadPerMtok: 0.10, CacheWritePerMtok: 2.50},
	"claude-sonnet-5":   {InputPerMtok: 2, OutputPerMtok: 10, CacheReadPerMtok: 0.20, CacheWritePerMtok: 2.50},
	"claude-sonnet-4-6": {InputPerMtok: 3, OutputPerMtok: 15, CacheReadPerMtok: 0.30, CacheWritePerMtok: 3.75},
	"claude-haiku-5-5":  {InputPerMtok: 0.10, OutputPerMtok: 0.50, CacheReadPerMtok: 0.01, CacheWritePerMtok: 0.125},
	"claude-haiku-4-5":  {InputPerMtok: 1, OutputPerMtok: 5, CacheReadPerMtok: 0.10, CacheWritePerMtok: 1.25},
	// Google: https://aistudio.google.com/docs/pricing (paid tier; Gemini 4
	// caching is implicit, with no write charge).
	"gemini-4-carbon":   {InputPerMtok: 4, OutputPerMtok: 20, CacheReadPerMtok: 0.20},
	"gemini-4-neon":     {InputPerMtok: 3, OutputPerMtok: 15, CacheReadPerMtok: 0.15},
	"gemini-4-hydrogen": {InputPerMtok: 1.50, OutputPerMtok: 7.50, CacheReadPerMtok: 0.075},
	"gemini-2.5-pro":    {InputPerMtok: 1.25, OutputPerMtok: 10},
	"gemini-2.5-flash":  {InputPerMtok: 0.15, OutputPerMtok: 0.60},
	// OpenAI: https://developers.openai.com/api/docs/pricing (standard tier,
	// prompts up to 272K tokens; cache writes are free).
	"gpt-6.3-astra": {InputPerMtok: 8, OutputPerMtok: 40, CacheReadPerMtok: 0.40},
	"gpt-6-sol":     {InputPerMtok: 2, OutputPerMtok: 10, CacheReadPerMtok: 0.20},
	"gpt-5.6-terra": {InputPerMtok: 2, OutputPerMtok: 12, CacheReadPerMtok: 0.20},
	"gpt-4o":        {InputPerMtok: 2.50, OutputPerMtok: 10},
	"gpt-4.1":       {InputPerMtok: 2, OutputPerMtok: 8},
	"o3":            {InputPerMtok: 2, OutputPerMtok: 8},
	"o4-mini":       {InputPerMtok: 1.10, OutputPerMtok: 4.40},
	// MiniMax: https://www.minimaxi.com/en/pricing
	"MiniMax-M3":             {InputPerMtok: 0.60, OutputPerMtok: 2.40, CacheReadPerMtok: 0.12},
	"MiniMax-M2.7":           {InputPerMtok: 0.30, OutputPerMtok: 1.20, CacheReadPerMtok: 0.06, CacheWritePerMtok: 0.375},
	"MiniMax-M2.7-highspeed": {InputPerMtok: 0.35, OutputPerMtok: 1.40},
	"MiniMax-M2.5":           {InputPerMtok: 0.50, OutputPerMtok: 2},
	"MiniMax-M2.5-highspeed": {InputPerMtok: 0.15, OutputPerMtok: 0.60},
}

// NewPricer creates a Pricer with hardcoded defaults and optional overrides.
func NewPricer(cfg PricerConfig) *Pricer {
	p := &Pricer{
		defaults:  make(map[string]ModelPrice, len(defaultPrices)),
		cached:    make(map[string]ModelPrice),
		overrides: make(map[string]ModelPrice),
		cachePath: cfg.CachePath,
	}
	for model, m := range defaultPrices {
		p.defaults[model] = m.price()
	}

	for model, ov := range cfg.Overrides {
		p.overrides[model] = ModelPrice{
			InputPerMtokMicro:      usdToMicro(ov.InputPerMtok),
			OutputPerMtokMicro:     usdToMicro(ov.OutputPerMtok),
			CacheReadPerMtokMicro:  usdToMicro(ov.CacheReadPerMtok),
			CacheWritePerMtokMicro: usdToMicro(ov.CacheWritePerMtok),
		}
	}

	return p
}

// LoadCache reads pricing.json from CachePath.
func (p *Pricer) LoadCache() error {
	if p.cachePath == "" {
		return nil
	}
	path := filepath.Join(p.cachePath, "pricing.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cf pricingCacheFile
	if err := json.Unmarshal(data, &cf); err != nil {
		return err
	}
	p.cacheTime = cf.FetchedAt
	p.cached = make(map[string]ModelPrice, len(cf.Models))
	for model, m := range cf.Models {
		p.cached[model] = m.price()
	}
	return nil
}

// SaveCache writes pricing.json to CachePath.
func (p *Pricer) SaveCache(models map[string]pricingCacheModel) error {
	if p.cachePath == "" {
		return nil
	}
	cf := pricingCacheFile{
		FetchedAt: time.Now().UTC(),
		Models:    models,
	}
	data, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.cachePath, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(p.cachePath, "pricing.json"), data, 0o644)
}

// CacheAge returns the age of the cache, or -1 if no cache is loaded.
func (p *Pricer) CacheAge() time.Duration {
	if p.cacheTime.IsZero() {
		return -1
	}
	return time.Since(p.cacheTime)
}

// GetPrice returns the price for a model with fallback: override > cache > hardcoded.
// Within each tier, an exact key match takes precedence over the normalized
// (date-stripped) model name so dated overrides and cached prices are respected.
func (p *Pricer) GetPrice(model string) (ModelPrice, bool) {
	normalized := normalizeModel(model)
	for _, table := range []map[string]ModelPrice{p.overrides, p.cached, p.defaults} {
		if mp, ok := table[model]; ok {
			return mp, true
		}
		if normalized != model {
			if mp, ok := table[normalized]; ok {
				return mp, true
			}
		}
	}
	return ModelPrice{}, false
}

// ComputeCost calculates cost in microdollars for token usage on a model.
func (p *Pricer) ComputeCost(model string, input, output, cacheRead, cacheWrite int64) int64 {
	mp, ok := p.GetPrice(model)
	if !ok {
		return 0
	}
	cost := float64(input)*float64(mp.InputPerMtokMicro)/1_000_000 +
		float64(output)*float64(mp.OutputPerMtokMicro)/1_000_000 +
		float64(cacheRead)*float64(mp.CacheReadPerMtokMicro)/1_000_000 +
		float64(cacheWrite)*float64(mp.CacheWritePerMtokMicro)/1_000_000
	return int64(math.Round(cost))
}

var dateSuffixRe = regexp.MustCompile(`-\d{8}$`)

// normalizeModel strips date suffixes from model names.
func normalizeModel(model string) string {
	return dateSuffixRe.ReplaceAllString(model, "")
}
