package llm

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Price is USD per million tokens.
type Price struct {
	Input, Output, CacheRead, CacheWrite float64
}

// prices holds OpenAI list prices for standard processing. Check them
// against https://openai.com/api/pricing and override or add models with
// SWARM_MODEL_PRICES. Unknown models cost 0 and are logged by callers.
var (
	pricesMu sync.RWMutex
	prices   = map[string]Price{
		"gpt-5":        {Input: 1.25, Output: 10.00, CacheRead: 0.125},
		"gpt-5-mini":   {Input: 0.25, Output: 2.00, CacheRead: 0.025},
		"gpt-5-nano":   {Input: 0.05, Output: 0.40, CacheRead: 0.005},
		"gpt-4.1":      {Input: 2.00, Output: 8.00, CacheRead: 0.50},
		"gpt-4.1-mini": {Input: 0.40, Output: 1.60, CacheRead: 0.10},
	}
)

// Cost returns the USD cost of a call and whether the model's price is known.
// A dated model id (e.g. "gpt-5-2025-08-07") falls back to its base name.
func Cost(model string, u Usage) (float64, bool) {
	p, ok := PriceFor(model)
	if !ok {
		return 0, false
	}
	const m = 1_000_000.0
	return float64(u.InputTokens)*p.Input/m +
		float64(u.OutputTokens)*p.Output/m +
		float64(u.CacheReadTokens)*p.CacheRead/m +
		float64(u.CacheWriteTokens)*p.CacheWrite/m, true
}

// PriceFor looks up a model's price.
func PriceFor(model string) (Price, bool) {
	pricesMu.RLock()
	defer pricesMu.RUnlock()
	if p, ok := prices[model]; ok {
		return p, true
	}
	// Strip a trailing -YYYY-MM-DD snapshot date.
	if i := len(model) - len("-2006-01-02"); i > 0 && model[i] == '-' && isDate(model[i+1:]) {
		p, ok := prices[model[:i]]
		return p, ok
	}
	return Price{}, false
}

func isDate(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	for i, c := range s {
		if i != 4 && i != 7 && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// SetPrices parses "model=input/output/cached,model2=..." (USD per million
// tokens) and adds or replaces those entries.
func SetPrices(spec string) error {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil
	}
	parsed := map[string]Price{}
	for _, entry := range strings.Split(spec, ",") {
		name, vals, ok := strings.Cut(strings.TrimSpace(entry), "=")
		parts := strings.Split(vals, "/")
		if !ok || name == "" || len(parts) < 2 || len(parts) > 3 {
			return fmt.Errorf("llm: price %q: want model=input/output[/cached]", entry)
		}
		var nums [3]float64
		for i, s := range parts {
			v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil || v < 0 {
				return fmt.Errorf("llm: price %q: %q is not a non-negative number", entry, s)
			}
			nums[i] = v
		}
		parsed[strings.TrimSpace(name)] = Price{Input: nums[0], Output: nums[1], CacheRead: nums[2]}
	}
	pricesMu.Lock()
	defer pricesMu.Unlock()
	for k, v := range parsed {
		prices[k] = v
	}
	return nil
}
