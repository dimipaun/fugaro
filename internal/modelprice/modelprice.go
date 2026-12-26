// Package modelprice estimates what a typical run costs on a model, from the
// prices its provider publishes now (docs/craft-model-lists/reconciliation.md).
// The estimate ranks models; it is never a charge or a budget.
package modelprice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/dimipaun/fugaro/internal/config"
)

// The typical run: the average of seven measured runs, rounded.
const (
	inputTokens  = 200_000
	cachedTokens = 10_800_000
	outputTokens = 64_000
)

// maxBody bounds one response; the zero-retention list is 1.3 MB today.
const maxBody = 8 << 20

// Route is the provider the models are reached through.
type Route struct {
	// BaseURL is the provider's base_url, such as https://openrouter.ai/api.
	BaseURL string
	// RequireZDR counts only the endpoints on the zero-retention list.
	RequireZDR bool
	// FeePct is a percentage added to every estimate: 5.5 is 5.5%.
	FeePct float64
}

// Estimate returns the dollars a typical run costs on each model. An error for
// one model is an error for all, because a partial ranking would mislead. The
// reads run in parallel, carry no credential and follow no redirect; ctx bounds
// them all together.
func Estimate(ctx context.Context, c *http.Client, r Route, models []string) (map[string]float64, error) {
	if err := config.CheckProviderBaseURL(r.BaseURL); err != nil {
		return nil, err
	}
	base := strings.TrimRight(r.BaseURL, "/")
	paths := make([]string, len(models))
	for i, m := range models {
		p, err := modelPath(m)
		if err != nil {
			return nil, err
		}
		paths[i] = p
	}

	bare := *c
	bare.Jar = nil // a cookie is a credential
	bare.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
	)
	// The first failure is the cause; the reads it cancels only echo it.
	read := func(what, url string, into any) {
		wg.Go(func() {
			if err := get(ctx, &bare, url, into); err != nil {
				once.Do(func() {
					first = fmt.Errorf("%s: %w", what, err)
					cancel()
				})
			}
		})
	}
	docs := make([]endpointsDoc, len(models))
	for i, m := range models {
		read("prices of "+m, base+"/v1/models/"+paths[i]+"/endpoints", &docs[i])
	}
	var zdr zdrDoc
	if r.RequireZDR {
		read("zero-retention list", base+"/v1/endpoints/zdr", &zdr)
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}

	eligible := make(map[zdrRow]bool, len(zdr.Data))
	for _, row := range zdr.Data {
		eligible[row] = true
	}
	out := make(map[string]float64, len(models))
	for i, m := range models {
		costs := map[string]float64{}
		for _, e := range docs[i].Data.Endpoints {
			if e.Tag == "" || r.RequireZDR && !eligible[zdrRow{m, e.Tag}] {
				continue
			}
			if usd, ok := e.Pricing.cost(); ok {
				costs[e.Tag] = max(costs[e.Tag], usd)
			}
		}
		if len(costs) == 0 {
			if r.RequireZDR {
				return nil, fmt.Errorf("prices of %s: no priced endpoint with zero retention", m)
			}
			return nil, fmt.Errorf("prices of %s: no priced endpoint", m)
		}
		usd := expected(costs) * (1 + r.FeePct/100)
		if !(usd > 0) || math.IsInf(usd, 0) {
			return nil, fmt.Errorf("prices of %s: %v is not a usable price", m, usd)
		}
		out[m] = usd
	}
	return out, nil
}

// expected is the mean cost when a call lands on an endpoint with a chance of
// 1/cost², OpenRouter's default balancing: Σ(1/c) ÷ Σ(1/c²). Costs are taken
// relative to the cheapest so that squaring a tiny one cannot overflow.
func expected(costs map[string]float64) float64 {
	cheapest := math.Inf(1)
	for _, c := range costs {
		cheapest = min(cheapest, c)
	}
	var sum, squares float64
	for _, c := range costs {
		w := cheapest / c
		sum += w
		squares += w * w
	}
	return cheapest * sum / squares
}

// modelPath escapes a model ID for a URL path and keeps its slashes, which
// separate the provider from the model. An empty or dot segment would name
// another resource.
func modelPath(id string) (string, error) {
	segs := strings.Split(id, "/")
	for i, s := range segs {
		if s == "" || s == "." || s == ".." {
			return "", fmt.Errorf("%q is not a model ID", id)
		}
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/"), nil
}

func get(ctx context.Context, c *http.Client, addr string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		// The caller names the read; the URL would only lengthen its one line.
		if ue := (*url.Error)(nil); errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(b) > maxBody {
		return errors.New("the response is over 8 MiB")
	}
	err = json.Unmarshal(b, into)
	if te := (*json.UnmarshalTypeError)(nil); errors.As(err, &te) {
		// Its own text names a Go type, which tells a reader nothing.
		return errors.New("unexpected response shape")
	}
	return err
}

type endpointsDoc struct {
	Data struct {
		Endpoints []struct {
			Tag     string  `json:"tag"`
			Pricing pricing `json:"pricing"`
		} `json:"endpoints"`
	} `json:"data"`
}

type zdrDoc struct {
	Data []zdrRow `json:"data"`
}

type zdrRow struct {
	ModelID string `json:"model_id"`
	Tag     string `json:"tag"`
}

// pricing is an endpoint's dollars per token, published as decimal strings.
// The fields are any so that one malformed price costs its endpoint, not the
// whole response.
type pricing struct {
	Input  any `json:"prompt"`
	Output any `json:"completion"`
	Cached any `json:"input_cache_read"`
}

// cost is the typical run's dollars at p, false when p has no usable input or
// output price. Without a usable cached price, cached input costs full input.
func (p pricing) cost() (float64, bool) {
	in, ok := price(p.Input)
	if !ok {
		return 0, false
	}
	out, ok := price(p.Output)
	if !ok {
		return 0, false
	}
	cached, ok := price(p.Cached)
	if !ok {
		cached = in
	}
	return inputTokens*in + cachedTokens*cached + outputTokens*out, true
}

func price(v any) (float64, bool) {
	s, _ := v.(string)
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil && f > 0 && !math.IsInf(f, 0)
}
