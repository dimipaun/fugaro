package gateway

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/pricing"
)

// parsed is what the gateway reads from a Messages request body.
type parsed struct {
	model     string
	maxTokens int64
	stream    bool
	cacheTTL  string // "", "5m" or "1h": see pricing.Request.CacheTTL
	images    int64  // base64 image blocks
	pdf       bool   // a base64 document block
	violation string // the first shape the budget can't bound, if any
	toolTypes string // the distinct tool types of tools, comma separated, for the log
	foreign   string // the first top-level key a provider route doesn't take, if any
}

// routedKeys are the top-level fields a request to a provider route may
// carry: the Messages API's own. Anything else (OpenRouter's plugins,
// provider, models, route, transforms, usage, web_search_options, ...) can
// bill outside token pricing or override the account's data policy. The
// Claude path is not held to this list. metadata stays, but only its
// user_id: Claude Code sends metadata.user_id on every request and the
// gateway never rewrites a body.
var routedKeys = []string{
	"model", "max_tokens", "messages", "system", "stream", "tools", "tool_choice", "temperature",
	"top_p", "top_k", "stop_sequences", "metadata", "thinking", "output_config",
}

// maxJSONDepth bounds how deeply a request body may nest.
const maxJSONDepth = 512

// probeMaxTokens is the output bound of the minimal call the credentials
// service sends when it probes a backed-off credential (C1.12's
// probeMaxTokens, respelled here because the package exports no constant for
// it: the two must agree, and the gateway is the one that prices the probe).
//
// It is what a probe is priced at (C1.16): the smallest Messages call this
// gateway can send, on the run's own model. The probe's body is a few dozen
// bytes the service built, and never the run's body -- pricing the probe by
// the run's own request would charge the run's whole context for a question
// about a credential.
const probeMaxTokens = 1

// parseRequest reads a Messages body. An error is a malformed request
// (400, not a violation); a shape the budget can't price is returned as
// parsed.violation. On Vertex the model comes from the path.
func parseRequest(body []byte, pathModel string) (parsed, error) {
	var p parsed
	if err := checkKeys(body); err != nil {
		return p, err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return p, errors.New("the request body isn't JSON")
	}
	top, ok := v.(map[string]any)
	if !ok {
		return p, errors.New("the request body isn't a JSON object")
	}

	p.model = pathModel
	if p.model == "" {
		s, ok := top["model"].(string)
		if !ok || s == "" {
			return p, errors.New("model is missing or not a string")
		}
		p.model = s
	}
	n, ok := top["max_tokens"].(json.Number)
	if !ok {
		return p, errors.New("max_tokens is missing or not a number")
	}
	mt, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil || mt <= 0 {
		return p, fmt.Errorf("max_tokens %s isn't a positive integer", logValue(string(n)))
	}
	p.maxTokens = mt
	if sv, has := top["stream"]; has {
		b, ok := sv.(bool)
		if !ok {
			return p, errors.New("stream isn't true or false")
		}
		p.stream = b
	}
	msgs, ok := top["messages"].([]any)
	if !ok {
		return p, errors.New("messages is missing or not a list")
	}

	for k := range top {
		if !slices.Contains(routedKeys, k) && (p.foreign == "" || k < p.foreign) {
			p.foreign = k
		}
	}
	if md, has := top["metadata"]; has {
		// Claude Code sends metadata.user_id and nothing else; any other
		// key in it is a foreign field like a top-level one.
		obj, _ := md.(map[string]any)
		bad := ""
		if obj == nil {
			bad = "metadata"
		}
		for k := range obj {
			if k != "user_id" && (bad == "" || "metadata."+k < bad) {
				bad = "metadata." + k
			}
		}
		if bad != "" && (p.foreign == "" || bad < p.foreign) {
			p.foreign = bad
		}
	}
	p.cacheTTL = cacheTTL(v)
	p.violation = p.shapes(top, msgs)
	return p, nil
}

// shapes finds the first part of the request the budget can't bound.
func (p *parsed) shapes(top map[string]any, msgs []any) string {
	const unpriced = " is not allowed (it isn't priced by the budget)"
	if v, has := top["speed"]; has && v != "standard" {
		return "speed " + showValue(v) + unpriced
	}
	if v, has := top["inference_geo"]; has && v != "" {
		return "inference_geo " + showValue(v) + unpriced
	}
	if v, has := top["service_tier"]; has && v != "auto" && v != "standard_only" {
		return "service_tier " + showValue(v) + unpriced
	}
	if cm, has := top["context_management"]; has {
		if v := contextManagement(cm); v != "" {
			return v
		}
	}
	for _, k := range []string{"mcp_servers", "container", "fallbacks"} {
		if _, has := top[k]; has {
			return k + " is not allowed (the request doesn't bound its cost)"
		}
	}
	if tv, has := top["tools"]; has && tv != nil {
		tools, ok := tv.([]any)
		if !ok {
			return "tools is not a list"
		}
		var seen []string
		note := func(t string) {
			if !slices.Contains(seen, t) {
				seen = append(seen, t)
			}
			p.toolTypes = strings.Join(seen, ",")
		}
		first := "" // the violation to report: the first disallowed tool, all of them logged
		for _, t := range tools {
			m, ok := t.(map[string]any)
			if !ok {
				return "a tools entry is not an object"
			}
			typ, has := m["type"]
			if !has || typ == "custom" {
				note("custom")
				continue
			}
			s, ok := typ.(string)
			if !ok {
				if first == "" {
					first = "tool type " + showValue(typ) + " is not a string"
				}
				continue
			}
			note(logValue(s))
			if first == "" {
				first = "tool type " + logValue(s) + " is not allowed (the budget allows only client tools)"
			}
		}
		if first != "" {
			return first
		}
	}
	switch sys := top["system"].(type) {
	case nil, string:
	case []any:
		if v := p.blocks(sys); v != "" {
			return v
		}
	default:
		return "system is neither text nor a list of blocks"
	}
	for _, mv := range msgs {
		m, ok := mv.(map[string]any)
		if !ok {
			return "a message is not an object"
		}
		switch c := m["content"].(type) {
		case string:
		case []any:
			if v := p.blocks(c); v != "" {
				return v
			}
		default:
			return "a message's content is neither text nor a list of blocks"
		}
	}
	return ""
}

// contextManagementPrefixes are the context edits that only drop input
// (thinking blocks, old tool results), so they can't add a model pass.
// Compaction does add one, billed outside the usage the gateway reads.
var contextManagementPrefixes = []string{"clear_thinking_", "clear_tool_uses_"}

// contextManagement checks a request's context_management: nothing but a
// list of edits of the input-dropping types.
func contextManagement(v any) string {
	const refused = "context_management is not allowed (the request doesn't bound its cost)"
	if v == nil {
		return ""
	}
	m, ok := v.(map[string]any)
	if !ok {
		return refused
	}
	for k, ev := range m {
		if k != "edits" {
			return "context_management." + logValue(k) + " is not allowed (the request doesn't bound its cost)"
		}
		edits, ok := ev.([]any)
		if !ok {
			return refused
		}
		for _, e := range edits {
			em, ok := e.(map[string]any)
			if !ok {
				return refused
			}
			typ, _ := em["type"].(string)
			if !slices.ContainsFunc(contextManagementPrefixes, func(p string) bool { return strings.HasPrefix(typ, p) }) {
				return "context_management edit " + showType(em["type"]) + " is not allowed (the request doesn't bound its cost; only clear_thinking_* and clear_tool_uses_* are)"
			}
		}
	}
	return ""
}

// blocks checks content blocks by allow-list, counting base64 images
// and PDFs; a block whose size isn't in the body (a file or URL source)
// or whose type is unknown is refused.
func (p *parsed) blocks(list []any) string {
	for _, bv := range list {
		b, ok := bv.(map[string]any)
		if !ok {
			return "a content block is not an object"
		}
		typ, _ := b["type"].(string)
		switch typ {
		case "text", "tool_use", "thinking", "redacted_thinking":
		case "image":
			switch st := sourceType(b); st {
			case "base64":
				p.images++
			default:
				return "image source " + st + " is not allowed (its size isn't in the request)"
			}
		case "document":
			switch st := sourceType(b); st {
			case "base64":
				p.pdf = true
			case "text":
			case "content":
				src, _ := b["source"].(map[string]any)
				switch c := src["content"].(type) {
				case string:
				case []any:
					if v := p.blocks(c); v != "" {
						return v
					}
				default:
					return "a document's content is neither text nor a list of blocks"
				}
			default:
				return "document source " + st + " is not allowed (its size isn't in the request)"
			}
		case "tool_result", "search_result":
			switch c := b["content"].(type) {
			case nil, string:
			case []any:
				if v := p.blocks(c); v != "" {
					return v
				}
			default:
				return "a " + typ + "'s content is neither text nor a list of blocks"
			}
		default:
			return "content block type " + showType(b["type"]) + " is not allowed"
		}
	}
	return ""
}

func sourceType(block map[string]any) string {
	src, _ := block["source"].(map[string]any)
	if s, ok := src["type"].(string); ok && s != "" {
		return logValue(s)
	}
	return "(none)"
}

func showType(v any) string {
	if s, ok := v.(string); ok {
		return logValue(s)
	}
	return showValue(v)
}

// showValue renders a request value in a message, short.
func showValue(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "(unreadable)"
	}
	return logValue(string(b))
}

var ttlRank = map[string]int{"": 0, "5m": 1, "1h": 2}

// cacheTTL is the longest cache write anything in the request can
// cause: "" with no cache_control anywhere, "5m" for one without a ttl
// (the default) or with "5m", "1h" for "1h" or anything else. It looks at
// every cache_control in the body, the top-level automatic one included;
// a field of that name elsewhere (a tool's schema) only reserves more.
func cacheTTL(v any) string {
	best := ""
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if k == "cache_control" && c != nil {
					if t := ttlOf(c); ttlRank[t] > ttlRank[best] {
						best = t
					}
				}
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(v)
	return best
}

func ttlOf(cc any) string {
	m, ok := cc.(map[string]any)
	if !ok {
		return "1h"
	}
	switch t := m["ttl"]; t {
	case nil, "5m":
		return "5m"
	}
	return "1h"
}

// checkKeys refuses what two parsers could read differently: invalid
// JSON, trailing data, deep nesting, a key twice in one object, and at
// the top level two keys that differ only in case.
func checkKeys(body []byte) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := walkJSON(dec, 0); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("the request body has data after its JSON value")
	}
	return nil
}

func walkJSON(dec *json.Decoder, depth int) error {
	if depth > maxJSONDepth {
		return errors.New("the request body nests too deeply")
	}
	tok, err := dec.Token()
	if err != nil {
		return errors.New("the request body isn't JSON")
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return errors.New("the request body isn't JSON")
			}
			key, _ := kt.(string)
			k := key
			if depth == 0 {
				k = strings.ToLower(key)
			}
			if seen[k] {
				return fmt.Errorf("the request body has the key %s twice", strconv.Quote(logValue(key)))
			}
			seen[k] = true
			if err := walkJSON(dec, depth+1); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return errors.New("the request body isn't JSON")
		}
	case json.Delim('['):
		for dec.More() {
			if err := walkJSON(dec, depth+1); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return errors.New("the request body isn't JSON")
		}
	}
	return nil
}

// readBody reads a request body of at most MaxRequestBytes.
func readBody(r *http.Request) ([]byte, int, string) {
	b, err := io.ReadAll(io.LimitReader(r.Body, MaxRequestBytes+1))
	if err != nil {
		return nil, http.StatusBadRequest, "fugaro: the request body couldn't be read"
	}
	if len(b) > MaxRequestBytes {
		return nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("fugaro: the request body is over %d bytes", MaxRequestBytes)
	}
	return b, 0, ""
}

// check applies the stage's pins and limits and the request's shape.
func (s *Server) check(st Stage, p parsed, m pricing.Model) string {
	return checkRequest(p, m, pinOf(st), s.o.Prices, s.o.Routes)
}

// pinOf is the gateway's own RequestPin: the stage's two pins, the stage's
// own max_tokens bound, the run's vision slot, and the stage's name as the
// refusal names it. Where is spelled here so that the refusal reads exactly as
// it did before the check was shared with the credentials service: "model X is
// not pinned for stage implement". Vision is handed on as a pointer and always
// non-nil: this caller has a stage and a repository's configuration behind it,
// and "" is the run that writes no vision slot (imageRefusal).
func pinOf(st Stage) RequestPin {
	return RequestPin{
		Models:          []string{st.Model, st.Background},
		Where:           "stage " + st.Name,
		Model:           st.Model,
		Vision:          &st.Vision,
		MaxOutputTokens: st.MaxOutputTokens,
	}
}

// modelFor is the price row a request's model is judged and priced by, and
// whether the table knew it: the table's own row, or -- for a model the table
// does not have -- a row carrying the table's maximum, which is the
// fail-closed direction and the one the run's reservation counts. A model the
// table lacks is priced at the maximum and not refused here, because a run may
// legitimately pin one it added under model_prices.
func modelFor(prices *pricing.Table, model string) (pricing.Model, bool) {
	t := pricesOr(prices)
	if m, ok := t.Lookup(model); ok {
		return m, true
	}
	return pricing.Model{ID: model, Rates: t.Max()}, false
}

// pricesOr is the table the request rules read: prices, or the embedded table
// for a caller that has none. The credentials service passes the project's own
// table, and the embedded one is what a table-less caller gets rather than a
// nil dereference: every rule below reads a model's own bounds from it.
func pricesOr(prices *pricing.Table) *pricing.Table {
	if prices == nil {
		return pricing.Embedded()
	}
	return prices
}

// checkRequest is the gateway's request check, over the pin its caller carries
// rather than a Stage: the model pin, the variant-suffix refusal, the shape
// refusal (a server tool among them), the foreign-field refusal and the
// max_tokens bounds. "" accepts the request; anything else is the refusal's
// sentence, without a status or a prefix, which each surface adds its own way
// (the gateway answers 400 with "fugaro: " in front of it).
//
// It is the one place these rules are written. The gateway's own path reaches
// it through Server.check (which builds the pin from the stage), and the
// credentials service through RequestRefusal (export.go, which builds it from
// the project's allow-list) -- so a rule changed for one is changed for both,
// and there is no second copy to drift.
func checkRequest(p parsed, m pricing.Model, pin RequestPin, prices *pricing.Table, routes []Route) string {
	prices = pricesOr(prices)
	if len(pin.Models) > 0 && !slices.ContainsFunc(pin.Models, func(x string) bool { return sameModel(p.model, x, prices, routes) }) {
		return fmt.Sprintf("model %s is not pinned for %s", logValue(p.model), pin.Where)
	}
	if routeFor(p.model, routes) != nil && hasVariantSuffix(p.model) {
		return fmt.Sprintf("model %s carries a variant suffix, which changes the provider's routing and price: pin the plain model ID", logValue(p.model))
	}
	if p.violation != "" {
		return p.violation
	}
	if p.foreign != "" && routeFor(p.model, routes) != nil {
		return fmt.Sprintf("field %s is not allowed on a provider route (it isn't priced by the budget)", strconv.Quote(logValue(p.foreign)))
	}
	maxOut := m.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = pricing.DefaultMaxOutputTokens
	}
	if p.maxTokens > maxOut {
		return fmt.Sprintf("max_tokens %d for model %s is above the model's maximum %d", p.maxTokens, logValue(p.model), maxOut)
	}
	if pin.MaxOutputTokens > 0 && sameModel(p.model, pin.Model, prices, routes) && p.maxTokens > pin.MaxOutputTokens {
		return fmt.Sprintf("max_tokens %d for model %s is above the stage's limit %d", p.maxTokens, logValue(p.model), pin.MaxOutputTokens)
	}
	// The missing field is named, not the model: an override-priced model is
	// priced — its input, output and cache rates are the owner's — and what
	// it lacks is an image rate. Saying "images aren't priced for model X"
	// sent an owner whose model_prices row is right there looking for a typo
	// in it (run 20261021-002046-31cc). p.images is the request's own count,
	// so a text-only call on the same model is never refused.
	if p.images > 0 && m.ImageTokens <= 0 {
		return imageRefusal(p.model, pin, prices)
	}
	return ""
}

// imagePriceFix is the lever every caller of the image rule has: an image
// ceiling is the owner's to set, and the table the call was judged by carries
// the project's own model_prices block whichever caller asked (a run's gateway
// and the credentials service both price a call by it).
const imagePriceFix = "price that model's images with model_prices' image_tokens"

// visionPin is where the image rule points an owner whose run has no model for
// an image: the config key internal/config reads as Agent.VisionModel. The
// gateway spells it rather than reading it, because a repository's
// configuration is not the gateway's and a name is all a sentence needs.
const visionPin = "agent.models.vision"

// imageRefusal is the sentence an image on a model with no image rate is
// refused with, and it names the fix its own caller has (D2009, F15).
//
// One rule serves two callers and they have different levers (checkRequest):
// a run's stage, whose owner configures the repository, and the credentials
// service, which has no stage, no repository configuration and no vision slot
// — telling that one to set agent.models.vision would be the same dead end the
// sentence ended on before it. RequestPin.Vision is what tells them apart: a
// stage says what the run configured, and the service says nothing at all.
func imageRefusal(model string, pin RequestPin, prices *pricing.Table) string {
	s := fmt.Sprintf("model %s is priced without an image rate (the price table's image_tokens, a per-image token ceiling): an image block can't be reserved without one", logValue(model))
	switch {
	case pin.Vision == nil:
		return s + ". " + imagePriceFix
	case *pin.Vision == "":
		return s + ". set " + visionPin + " to a model that can read images, and " + imagePriceFix
	}
	// The run names a model for images, so the price it needs is that model's:
	// a stage runs it rather than the model this call named. One already priced
	// for images needs nothing, and the sentence then stays about the model the
	// call named, whose own images are the ones that could be priced.
	if v, _ := modelFor(prices, *pin.Vision); v.ImageTokens <= 0 {
		return fmt.Sprintf("%s. %s is %s, which is priced without an image rate too: price that ID's images with model_prices' image_tokens", s, visionPin, logValue(*pin.Vision))
	}
	return s + ". " + imagePriceFix
}

// sameModel: the same ID, or two spellings the table resolves to one
// model. A prefix never matches, and a provider's model matches only
// itself: the alias rule is Claude's.
func sameModel(a, pin string, prices *pricing.Table, routes []Route) bool {
	if a == "" || pin == "" {
		return false
	}
	if a == pin {
		return true
	}
	if routeFor(a, routes) != nil || routeFor(pin, routes) != nil {
		return false
	}
	ma, okA := prices.Lookup(a)
	mp, okP := prices.Lookup(pin)
	return okA && okP && ma.ID == mp.ID
}

// handleMessages is one model call: parse, check, reserve, forward,
// settle, log.
func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request, rt route) {
	cl := callLog{
		model: rt.pathModel, pricedAs: pricedTable, settled: settledZero,
		sessionID: r.Header.Get("x-claude-code-session-id"), agentID: r.Header.Get("x-claude-code-agent-id"),
	}
	refuse := func(status int, typ, msg string) {
		writeError(w, status, typ, msg)
		cl.status = status
		if cl.stage == "" {
			cl.stage = s.stageName()
		}
		s.logCall(cl)
	}
	body, status, msg := readBody(r)
	if status != 0 {
		refuse(status, errorTypeFor(status), msg)
		return
	}
	p, err := parseRequest(body, rt.pathModel)
	cl.model, cl.stream, cl.maxTokens, cl.toolTypes = p.model, p.stream, p.maxTokens, p.toolTypes
	if err != nil {
		refuse(http.StatusBadRequest, "invalid_request_error", "fugaro: "+err.Error())
		return
	}
	st := s.enterStage(rt.side)
	if st == nil {
		refuse(http.StatusBadRequest, "invalid_request_error", "fugaro: no stage is running, so no model is allowed")
		return
	}
	defer st.calls.Done()
	cl.stage = st.st.Name

	m, known := modelFor(s.o.Prices, p.model)
	if !known { // a pinned model the table lacks: priced at the table's maximum
		cl.pricedAs = pricedMax
	}
	if v := s.check(st.st, p, m); v != "" {
		s.violation(st, v)
		s.log.Warn("budget: request refused", "stage", st.st.Name, "violation", v)
		refuse(http.StatusBadRequest, "invalid_request_error", "fugaro: "+v)
		return
	}
	rt = s.withRoute(rt, p.model)
	// A model no route claims goes to the Anthropic upstream, which needs a
	// key. There may be none: the run is only required to have one when a
	// call actually needs it (§6.1).
	if rt.provider == nil && s.o.Upstream.Kind == "anthropic" && s.o.Upstream.APIKey == "" {
		s.violation(st, missingAnthropicKey)
		s.log.Warn("budget: request refused", "stage", st.st.Name, "violation", missingAnthropicKey)
		refuse(http.StatusBadRequest, "invalid_request_error", "fugaro: "+missingAnthropicKey)
		return
	}
	if rt.provider != nil {
		cl.route = rt.provider.Name
		if !known {
			// A provider's call is real money: with no price in the table
			// it would be charged a guess, so it is not sent (CheckPins
			// refuses such a pin at bootstrap; this is the backstop). A
			// model the catalog refused carries the catalog's own message,
			// which names the switch and both ways out (P8); the generic
			// one is for a model nothing prices at all.
			v := fmt.Sprintf("model %s is routed to %s but has no price: set model_prices", logValue(p.model), rt.provider.Name)
			if why := s.o.Prices.Refusal(p.model); why != "" {
				v = why
			}
			s.violation(st, v)
			s.log.Warn("budget: request refused", "stage", st.st.Name, "violation", v)
			refuse(http.StatusBadRequest, "invalid_request_error", "fugaro: "+v)
			return
		}
	}
	// The route's fee is part of what the call can cost, so the cap counts it.
	w0 := pricing.WithFee(m.WorstCase(pricing.Request{
		BodyBytes: int64(len(body)), HasPDF: p.pdf, ImageCount: p.images, MaxTokens: p.maxTokens, CacheTTL: p.cacheTTL,
	}), rt.provider.feePct())
	if msg, status := s.reserve(r.Context(), st, w0); status == http.StatusTooManyRequests {
		// Retryable: Claude Code backs off and asks again once the calls
		// holding the reservations have settled.
		w.Header().Set("retry-after", "2")
		refuse(status, "rate_limit_error", msg)
		return
	} else if status == http.StatusServiceUnavailable {
		// The budget backend is unreachable (or the lease is short): not a
		// halt; the session's grace decides, the call is retried.
		w.Header().Set("retry-after", "5")
		refuse(status, "api_error", msg)
		return
	} else if status != 0 {
		refuse(status, "permission_error", msg)
		return
	}
	cl.reserved = w0

	// Whatever happens below, the call settles exactly once. Until an
	// outcome is known it is charged its full reservation.
	out := outcome{charge: charge{amount: w0, unreconciled: w0, model: p.model, sent: true}, settled: settledReserved, pricedAs: cl.pricedAs}
	// The tiers the service probed while answering this call (C1.12), empty
	// until its answer says which they were.
	var probed []string
	defer func() {
		out.route = cl.route
		// A probe is a call the run pays for (C1.16), and it settles
		// before the call that owed it: what the run had cached is the
		// answering call's own usage (F24), this gateway never reads a
		// probe's usage, and a probe settled after its call would be the
		// last word on the cache instead of the call.
		for _, t := range probed {
			s.settleProbe(st, t, p.model, m.WorstCase(pricing.Request{MaxTokens: probeMaxTokens}))
		}
		s.settle(st, w0, out.charge)
		cl.charged, cl.settled, cl.pricedAs, cl.servingModel, cl.usage, cl.errorType, cl.reported =
			out.amount, out.settled, out.pricedAs, out.servingModel, out.usage, out.errorType, out.reported
		cl.serviceTier = out.charge.serviceTier
		cl.providerDetail = out.providerDetail
		s.logCall(cl)
	}()
	// The tier the service's answer carried, whatever outcome the call
	// settles as: the ledger charges by it (C1.16), and a call the service
	// served and this gateway could not price is still a call the run
	// pays for at the tier it was served from.
	var served string
	var lost bool
	out, lost = s.forward(w, r, rt, body, p, known, w0, &cl.status, &served, &probed)
	if lost && out.amount < w0 {
		// The attempt that settled this call is not the only one that may have
		// reached the upstream: a retry replaced an attempt whose request had
		// been written and whose answer never came, and this gateway read no
		// status and no usage for it, so the upstream may have generated for
		// it. The call is charged at least its reservation whatever the retry
		// answered (m9 §5.5, the rule an attempt that reads no status already
		// settles by), the part of the charge the retry's own usage does not
		// account for being unreconciled. Pricing the call from the retry's
		// answer alone would let that spend pass `granted` under `enforce`
		// with no call in the ledger to explain it -- which is what the
		// reservation is held for. A retry that overran the reservation stands
		// as it is.
		out.charge.unreconciled = satAdd(out.charge.unreconciled, w0-out.amount)
		out.amount, out.settled = w0, settledReserved
	}
	out.charge.tier, out.charge.agentID = served, cl.agentID
}

// outcome is how a forwarded call settles, and what its log line says.
type outcome struct {
	charge
	settled, pricedAs, servingModel, errorType string
	// providerDetail is for the log only (providerErrorDetail).
	providerDetail string
}

func zeroOutcome(model string, sent bool) outcome {
	return outcome{charge: charge{model: model, sent: sent}, settled: settledZero, pricedAs: pricedTable}
}

// forward sends the call upstream and copies the response back without
// buffering, teeing it to the usage parser, and says how it settles. Its
// second value is true when a retry replaced an attempt whose request had been
// written and whose answer never came (sendRetryingOnce reports it): that
// attempt may have reached the upstream, and the caller is what keeps the
// call's reservation charged for it (m9 §5.5) whatever the retry answered.
func (s *Server) forward(w http.ResponseWriter, r *http.Request, rt route, body []byte, p parsed, known bool, w0 pricing.Micros, status *int, tier *string, probed *[]string) (outcome, bool) {
	start := time.Now()
	reserved := outcome{charge: charge{amount: w0, unreconciled: w0, model: p.model, sent: true}, settled: settledReserved, pricedAs: pricedTable}
	if !known {
		reserved.pricedAs = pricedMax
	}

	// The chain's answer for this call (chainwire.go), read where the service's
	// other answer headers are and handed below to the rate the call is priced
	// at and to the charge the ledger settles.
	var chain ChainAnswer
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.base, cancel) // Close cancels every call
	defer stop()
	stopHalt := context.AfterFunc(s.hctx, cancel) // so does an external halt
	defer stopHalt()

	first, firstSent, err := s.upstreamRequest(ctx, r, rt, body)
	if err != nil {
		if s.serviceCall(rt) && rt.side == "" && errors.Is(err, errServiceUnidentified) {
			// C1.15 (service.go), D143: a service call this job cannot
			// present its own identity on is a run the service cannot serve
			// at all. The metadata server is the only place the job's ID
			// token comes from and the run's own token is the only identity
			// the service verifies it by, so this is a halt -- where an
			// unreachable service is waited for first, this one no wait can
			// fix -- rather than one 502 per call until the stage's deadline.
			// Nothing was sent: nothing to charge.
			s.haltService(w, stateDetailUnidentified)
			return zeroOutcome(p.model, false), false
		}
		writeError(w, http.StatusBadGateway, "api_error", "fugaro: "+err.Error())
		return zeroOutcome(p.model, false), false
	}
	up, sent, resp, err, lost := s.sendRetryingOnce(ctx, first, firstSent, func() (*http.Request, *atomic.Bool, error) {
		return s.upstreamRequest(ctx, r, rt, body)
	}, p.model, rt.provider != nil && !rt.provider.Served)
	if err != nil {
		if s.serviceCall(rt) && rt.side == "" && s.serviceUnreachable(w, s.base, r.Context()) {
			// C1.15 (service.go), D2983: the call could not reach the
			// credentials service. The run waits for it -- the answer written
			// above ends the stage in flight -- and halts only once the bound
			// is spent, and it never falls back to a credential of the job's
			// own, which this upstream has none of. Nothing reached the
			// upstream: nothing to charge. An attempt that may have reached
			// the service may have been generating, so the whole reservation.
			if !sent.Load() {
				return zeroOutcome(p.model, false), lost
			}
			return reserved, lost
		}
		// No status. Nothing reached the upstream: nothing to charge.
		// Anything did: the upstream may be generating, so the whole
		// reservation.
		if r.Context().Err() == nil && s.base.Err() == nil {
			if msg, halted := s.haltedMessage(); halted && s.hctx.Err() != nil {
				writeHalt(w, msg) // cut short by an external halt
			} else {
				writeError(w, http.StatusBadGateway, "api_error", "fugaro: the upstream request failed")
			}
		}
		if !sent.Load() {
			return zeroOutcome(p.model, false), lost
		}
		return reserved, lost
	}
	defer resp.Body.Close()
	if rt.provider != nil && isRedirect(resp.StatusCode) {
		// Never handed to the agent (its Location is another host's) and
		// never followed: the provider answered with nothing usable.
		*status = http.StatusBadGateway
		writeError(w, http.StatusBadGateway, "api_error", "fugaro: the provider answered with a redirect, which the gateway does not follow")
		return zeroOutcome(p.model, true), lost
	}
	*status = resp.StatusCode
	unanswered := s.serviceCall(rt) && validTier(resp.Header.Get(UnansweredHeader))
	if unanswered {
		// The provider may have received the call, so it keeps its whole
		// reservation, on the tier it was sent on.
		lost, *tier = true, resp.Header.Get(UnansweredHeader)
	}
	if s.serviceCall(rt) && rt.side != "" {
		// A side call never halts the run or ends the live stage on the
		// service's answer: it is refused, and the next stage call meets
		// whatever the service has to say.
		if resp.StatusCode/100 != 2 {
			*status = http.StatusBadGateway
			writeError(w, http.StatusBadGateway, "api_error", "fugaro: the credentials service refused the side call ("+resp.Status+")")
			return zeroOutcome(p.model, true), lost
		}
		served, probes, a, err := s.sideAnswer(resp.Header, rt.provider == nil)
		if err != nil {
			reserved.unparsed = true
			s.logUsageUnparsed(p.model, rt.provider, "no_tier", nil)
			*status = http.StatusBadGateway
			writeError(w, http.StatusBadGateway, "api_error", "fugaro: the credentials service's answer to the side call is unreadable")
			return reserved, lost
		}
		chain, *tier, *probed = a, served, probes
		reserved.chain = chain
	} else if s.serviceCall(rt) {
		// C1.15 (service.go): what the service said about this call is read
		// here, where it leaves the upstream and before a byte of it reaches
		// the agent -- the tier the call settles by, the credential's name,
		// the switch, and the refusals that are the service's own answer and
		// are never relayed. A model answer (2xx, or a model error the
		// service relayed) is not touched: it goes on to the pump below.
		//
		// A SERVED route is one of these (KS5, R1/R12): its key is the
		// service's, so the service's provider route answered, and its
		// refusals are the service's own (provider_not_served,
		// provider_not_allowed) and halt the run rather than reaching the
		// agent. What it is NOT asked for is a tier: a provider route relays
		// the provider's own answer, which carries none, and this call
		// settles from the provider's reported usage exactly as a routed call
		// always has (fromUsage) -- so needTier is false for it and the
		// answer is read for the contract's typed refusals alone. Everything
		// else it carries is the provider's, and is relayed below as the
		// path where the job holds the key relays a provider's error
		// (providerError): a provider's own 401, 403 or rate limit reaches
		// the agent and never stops the run.
		//
		// A route the job holds the key for is never one of these, even
		// beside a service upstream: it went to the provider's own endpoint
		// (withRoute, upstreamRequest), so its answer is the provider's --
		// read as the service's it would halt the run for an answer that is
		// exactly what R6/D1634 keep on the runner path.
		st, done, served, probes, a := s.serviceAnswer(w, resp, rt.provider == nil, rt.provider != nil && rt.provider.Served, p.model)
		chain = a
		if !unanswered {
			*tier = served // "" when the answer carried none, which is a halt or a relayed error
		}
		*probed = probes
		// Which source served this call, whether it was the chain's first and
		// which model served (chainwire.go): the step's record folds the flag
		// over the whole stage (CS8), the ledger counts the fallback money by
		// it (settle), and the amount is priced at the model it names
		// (fromUsage). The reservation carries it from here, so every shape
		// this call can settle in -- an unaccountable 2xx that settles at its
		// reservation included -- is accounted on the source that served it.
		reserved.chain = chain
		if done {
			*status = st
			// A 2xx this gateway could not account by is a model answer the
			// service served and the run must still pay for: it settles at
			// its reservation, exactly as an unparsed 2xx does, rather than
			// handing the run a whole answer for nothing. Every other answer
			// `done` covers is a refusal -- the service's own, or a job its
			// front door would not admit -- and no model generated anything
			// for it.
			if resp.StatusCode/100 == 2 {
				reserved.unparsed = true
				s.logUsageUnparsed(p.model, rt.provider, "no_tier", nil)
				return reserved, lost
			}
			return zeroOutcome(p.model, true), lost
		}
	}

	src, closeSrc, decoded, readable := decodeBody(resp)
	defer closeSrc()
	if rt.provider != nil && !(resp.StatusCode >= 200 && resp.StatusCode <= 299) {
		// A provider's error is never copied to the agent: it may echo the key.
		var eb []byte
		if readable {
			eb, _ = io.ReadAll(io.LimitReader(src, 64<<10))
		}
		o := zeroOutcome(p.model, true)
		o.errorType = providerError(w, resp, eb)
		o.providerDetail = providerErrorDetail(eb, keyFrom(up.Header), up.Header.Get(HeaderRunIdentity))
		return o, lost
	}
	var out io.Writer = w
	var rw *redactWriter
	if rt.provider != nil {
		copyProviderResponseHeaders(w.Header(), resp.Header, decoded)
	} else {
		copyResponseHeaders(w.Header(), resp.Header, decoded)
	}
	if rt.provider != nil || s.o.Upstream.Kind == KindOAuth || s.o.Upstream.Kind == KindService {
		// Whatever else comes back is scrubbed of the credential that was
		// sent: a provider's key, the tier-A subscription token, or the
		// service call's job ID token (which an error body may echo). The
		// credential is the one in the request, read at request time.
		key := keyFrom(up.Header)
		redactHeaders(w.Header(), key)
		if s.o.Upstream.Kind == KindService {
			// The run's own identity travels on the service call as well
			// (HeaderRunIdentity), and it is a Firebase token for this run:
			// it is dropped from an answer that echoes it -- headers and
			// body both -- exactly as the bearer credential is. The model
			// never receives the header, so the only body that can carry it
			// is one the service itself wrote.
			run := up.Header.Get(HeaderRunIdentity)
			redactHeaders(w.Header(), run)
			rw = newRedactWriter(w, key, run)
		} else {
			rw = newRedactWriter(w, key)
		}
		out = rw
	}
	w.WriteHeader(resp.StatusCode)
	rc := http.NewResponseController(w)
	_ = rc.Flush()

	tee := newUsageTee(isSSE(resp.Header, p.stream))
	tee.provider = rt.provider != nil
	end := pump(out, rc, src, func(b []byte) {
		if readable {
			tee.feed(b)
		}
	})
	cancel()
	if rw != nil {
		_ = rw.Close()
	}
	tee.finish()

	ok2xx := resp.StatusCode >= 200 && resp.StatusCode <= 299
	// A streamed 2xx that never reached its terminal event is a response the
	// model did not finish: the agent reads it as a stream that closed before
	// completion, and the call settles from whatever the stream managed to
	// say (usage, partial usage, or its reservation). It is one fact, and it
	// is recorded and logged below whatever the call settles as.
	cut := ok2xx && tee.sse && readable && !tee.stopped
	var o outcome
	switch {
	case !ok2xx:
		o = zeroOutcome(p.model, true)
		o.errorType = tee.errorType
	case !readable:
		reserved.unparsed = true
		s.logUsageUnparsed(p.model, rt.provider, "not_readable", nil)
		o = reserved
	case tee.sse && tee.complete && !tee.broken && !tee.acc.negative():
		o = s.fromUsage(tee, p, rt.provider, w0, false, chain)
	case tee.sse && tee.started && !tee.broken && !tee.acc.negative():
		o = s.fromUsage(tee, p, rt.provider, w0, true, chain)
	case !tee.sse && end.eof && tee.complete:
		o = s.fromUsage(tee, p, rt.provider, w0, false, chain)
	default:
		reserved.unparsed = true
		reserved.errorType = tee.errorType
		s.logUsageUnparsed(p.model, rt.provider, tee.unparsedReason(), tee.events)
		o = reserved
	}
	if cut {
		o.charge.streamCut = s.streamCutSide(r, end)
		s.logStreamCut(p.model, resp.StatusCode, tee, o.charge.streamCut, time.Since(start), streamEndError(end))
	}
	return o, lost
}

// upstreamRetryDelay is how long the one retry of a call waits before it is
// sent again. It is short on purpose: what it steps over is a connection that
// died, or an upstream that answered a failure before the model began, and
// not an outage -- an outage is Claude Code's own retry (a fresh request,
// with a fresh reservation) and the runner's retry of a whole stage. It is a
// var so the tests do not spend it.
var upstreamRetryDelay = 250 * time.Millisecond

// sendRetryingOnce sends up, the call's first attempt, and sends it once more
// when that attempt failed before any byte of an answer had reached the
// agent: a transport error, or an upstream failure status (5xx) or its rate
// limit (429) -- upstreamRetryReason. Nothing the agent has seen is replayed,
// because nothing had been sent to it: it is the one thing that makes the
// retry safe, and it is why the failed answer is still this gateway's to
// discard rather than the agent's to read. Every other failure is kept: a 4xx
// other than 429 is an answer about the request or the credential, which the
// same request sent again would get again, and a failure after a byte has
// reached the agent is a stream the agent has already read.
//
// The retry is the same call: next builds it again -- the same route, the
// same credential and the same body, which this gateway holds in memory for
// exactly this and never logs -- and the reservation is untouched, because
// the whole retry happens inside the one client request whose settlement
// handleMessages owns. Nothing here reserves, releases or settles: the call
// settles once, from the attempt that answered -- or at the reservation an
// attempt that never answered leaves standing (the last value below).
//
// A call a service upstream answers (C1.15, KindService) is not retried here:
// the service retries its own calls across the credentials it holds, inside
// the one answer it gives this gateway, and a service that cannot be reached at
// all is the run's wait rather than a call this gateway sends again (D2983,
// service.go's serviceUnreachable: the stage in flight ends, the runner waits
// for the bound and resumes it, and the call that meets the spent bound halts
// the run). That is the service's calls and not the upstream's kind: a route
// the job holds the key for sits beside the same service upstream (R6, D1634),
// such a call is the provider's own and no one else's, and it is retried here
// exactly as it is beside the Anthropic upstream — direct says which of the two
// this call is, because only the caller holds the route. A SERVED route is the
// service's own call and not one of these (KS5, R1/R12): it went to the
// service's provider route, and the retry above is the service's there too.
//
// What the narrow form costs, stated: the first attempt may have reached an
// upstream that then generated and answered nothing, and this gateway read no
// usage for it, so what the provider charged for that attempt is a figure no
// ledger here holds. The call still settles at no less than its one
// reservation -- the worst case it was reserved for, charged once, which is
// what the same failure costs without a retry at all.
//
// The five values it returns are one attempt's own -- the request the caller
// reads the credential and the run's identity off, the flag that says whether
// anything of it may have reached the upstream, the response and the error --
// and which attempt they belong to is decided by whether the retry happened
// at all: the retry's when it left the client, the first attempt's when it did
// not (it could not be built again, or it never got out of the client). A
// retry that never left is not an attempt, and answering the call with its
// failure would say something this gateway does not know: it would either
// leave an attempt the upstream may have received uncharged (the reservation
// the ledger keeps for exactly that) or hand the agent a gateway error in
// place of the status the upstream did send.
//
// The last value says the attempt that answered is not the only one that may
// have reached the upstream: the first attempt was a transport error with its
// request already written and no status read for it, and the retry did leave
// the client. The upstream may have received that first attempt and generated
// for it, and what that cost is in no ledger here, so the caller keeps the
// call's reservation charged for it (design §5.5, the rule an attempt that
// reads no status already settles by) instead of letting the retry's own
// answer discharge it -- which, under `enforce`, is real spend passing
// `granted` with nothing to show for it. A first attempt that answered a
// status is not this: the upstream refused that call or asked for it later,
// and generated nothing this gateway has to account for.
func (s *Server) sendRetryingOnce(ctx context.Context, up *http.Request, sent *atomic.Bool, next func() (*http.Request, *atomic.Bool, error), model string, direct bool) (*http.Request, *atomic.Bool, *http.Response, error, bool) {
	resp, err := s.client.Do(up)
	reason, status := upstreamRetryReason(resp, err)
	if reason == "" || (s.o.Upstream.Kind == KindService && !direct) || ctx.Err() != nil {
		return up, sent, resp, err, false
	}
	lost := reason == "transport" && sent.Load()
	if !sleepUpstreamRetry(ctx) {
		return up, sent, resp, err, false // cancelled while waiting: the failed attempt is the call's answer
	}
	nup, nsent, nerr := next()
	if nerr != nil {
		// A call the gateway cannot build again (a Vertex token that went
		// away between the two attempts) is not sent again: no retry
		// happened, so the call's answer is the first attempt's.
		return up, sent, resp, err, false
	}
	s.logUpstreamRetry(model, reason, status, 1)
	nresp, nerr := s.client.Do(nup)
	if nerr != nil && !nsent.Load() {
		// The retry never left the client -- a dial, a DNS or a TLS failure,
		// not one byte of it written anywhere -- so it is not an attempt, and
		// the call's answer is the first attempt's, answered for exactly as it
		// would have been without a retry: the status the upstream gave, and
		// the reservation charged if that attempt may have reached it.
		return up, sent, resp, err, false
	}
	if resp != nil {
		// The retry left the client, so the call's answer is the retry's now,
		// and the first attempt's is the gateway's to discard: not one byte of
		// it ever reached the agent, and it is read no further.
		_ = resp.Body.Close()
	}
	return nup, nsent, nresp, nerr, lost
}

// upstreamRetryReason is why an attempt may be sent again, from a closed set:
// "" for an attempt whose answer the agent can be handed, "transport" for one
// that got no status at all, and "status" with the upstream's own status for
// a 5xx or a 429 -- the upstream failed, or is asking for the call to come
// back later, and neither is a fact about the work.
func upstreamRetryReason(resp *http.Response, err error) (string, int) {
	switch {
	case err != nil:
		return "transport", 0
	case resp != nil && (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode/100 == 5):
		return "status", resp.StatusCode
	}
	return "", 0
}

// sleepUpstreamRetry waits out upstreamRetryDelay, and reports false when the
// call was cancelled first -- the client went away, or Close or a halt ended
// the run -- in which case no retry is made.
func sleepUpstreamRetry(ctx context.Context) bool {
	t := time.NewTimer(upstreamRetryDelay)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// logUpstreamRetry says the gateway sent a call a second time, and why the
// first attempt was not the agent's. The retry count is here and nowhere
// else, and the line carries no header, no credential and no byte of the
// request or of the answer.
func (s *Server) logUpstreamRetry(model, reason string, status, retry int) {
	s.log.Warn("budget: call retried", "stage", s.stageName(), "model", logValue(model),
		"retry", retry, "reason", reason, "status", status, "delay_ms", upstreamRetryDelay.Milliseconds())
}

// logStreamCut warns that a streamed response ended before its terminal
// event, with the facts that say which side ended it and how far it got:
// the status the upstream answered with, whether a terminal event arrived,
// the bytes and events the agent was sent, the last event's own type name
// (through the closed list: a provider cannot name an event in this line),
// how long the call took, which end stopped the stream (streamCutSide), and
// what the failing read or write failed with (streamEndError, a closed set;
// "" when neither failed and the body simply ended, which is its own
// answer).
//
// It names the stage and the model, as every call's line does, and nothing
// else about the call: no header, no credential, no request and no byte of
// the response. The line is separate from `budget: usage unparsed` because
// the two facts differ: a cut stream may settle from its usage, partially
// or fully, and a call that settled unparsed may have had a whole stream
// whose usage the gateway could not read. Both can name the same call when
// a cut stream leaves nothing to settle on.
func (s *Server) logStreamCut(model string, status int, t *usageTee, cut string, took time.Duration, errKind string) {
	s.log.Warn("budget: stream ended before its terminal event",
		"stage", s.stageName(), "model", logValue(model), "status", status,
		"terminal_event_seen", t.stopped, "events", t.eventCount, "last_event", t.lastEvent,
		"bytes", t.bytes, "ms", took.Milliseconds(), "cut", cut, "error", errKind)
}

// logUsageUnparsed warns once a 2xx call settles at its reservation
// instead of its usage: a closed-set reason and the event type names the
// gateway saw (never a body, never the provider's text), so the next
// failure explains itself in `fugaro diagnose`.
func (s *Server) logUsageUnparsed(model string, pr *Route, reason string, events []string) {
	route := ""
	if pr != nil {
		route = pr.Name
	}
	s.log.Warn("budget: usage unparsed", "stage", s.stageName(), "model", logValue(model),
		"route", route, "reason", reason, "events", strings.Join(events, ","))
}

// fromUsage prices a call from the usage the response reported.
//
// On a provider route (pr, else nil) a complete call settles on the cost the
// provider reported for it (D2640) -- that figure with the route's fee,
// floored at the table's charge for the same usage at the row's cheapest end
// -- and every other call is priced by the table: at the serving model's
// rates, the table's maximum for an unknown model, or a multiple of those
// rates when the response reported a pricing dimension the table has no price
// for -- the dearest multiple it knows for a service tier no provider
// publishes a multiplier for, and that multiple on the table's maximum rates
// for a speed or inference geography the request didn't allow. A partial call
// is charged its reported input and cache tokens plus the reserved output,
// and the reported cost is a floor under that charge when the call was served
// at a tier no one prices (RS2). A serving model other than the pinned one is
// never priced lower than the pin: the dearer of the two rates per dimension,
// or the table's maximum when the table doesn't know it. The route's fee is
// added to every charge on it.
func (s *Server) fromUsage(t *usageTee, p parsed, pr *Route, w pricing.Micros, partial bool, chain ChainAnswer) outcome {
	// The model that served is the one the credentials service's answer named
	// (C1's X-Fugaro-Model), and the rates below are that model's: a source
	// entry may name a model (a written downgrade) and a route's own spelling
	// differs from the canonical one (CS3), so a call priced at the name the
	// agent asked for would charge one model's money for another model's work
	// (ledger.go's servedModel says the same from the ledger's side, and
	// Record and Charge must agree about which model a call is filed under).
	// The response's own claim is the fallback for a call the service did not
	// answer -- an ordinary route, a release-behind service -- and the pin the
	// agent asked with when the response claims none either.
	serving := chain.Model
	if serving == "" {
		serving = t.model
	}
	if serving == "" {
		serving = p.model
	}
	o := outcome{servingModel: serving, pricedAs: pricedTable, errorType: t.errorType}
	o.chain = chain
	rates := s.o.Prices.Max()
	mult := int64(1)
	// lo and hi are the two ends of the row this call's band is taken from
	// (D2650, SA1.6), and haveRow says the table knows a row for the call at
	// all. The band is the table's charge for the call at those ends, so its
	// row is the row the charge's own rates come from where the table prices
	// the call by the serving model, and the pin's for a call the table
	// prices at its maximum (RS7) -- including a serving name that is no
	// model of the table's at all. A call whose pin the table doesn't know
	// either has no row and no band: the table's maximum is not a row, and a
	// band of Claude's dearest rates would claim a prediction the table
	// never made.
	var lo, hi pricing.Rates
	haveRow := false
	if m, ok := s.o.Prices.Lookup(serving); ok {
		rates, lo, hi, haveRow = m.Rates, m.Lo, m.Hi, true
		if pin, pinned := s.o.Prices.Lookup(p.model); pr != nil && pinned && pin.ID != m.ID {
			rates = pricing.MaxOf(pin.Rates, m.Rates)
			lo, hi = pin.Lo, pin.Hi
			o.pricedAs = pricedMax
		}
	} else if pin, pinned := s.o.Prices.Lookup(p.model); pr != nil && pinned && pinSpelling(serving, p.model) {
		// The pin with a date or other suffix: the pin's own model.
		rates, lo, hi, haveRow = pin.Rates, pin.Lo, pin.Hi, true
	} else {
		o.pricedAs = pricedMax
		if pin, pinned := s.o.Prices.Lookup(p.model); pinned {
			lo, hi, haveRow = pin.Lo, pin.Hi, true
		}
		if pr != nil {
			s.log.Warn("budget: serving model not in the price table, priced at the table maximum",
				"serving_model", logValue(serving), "pinned_model", logValue(p.model))
		}
	}
	fee := pr.feePct()
	// A dimension the table has no price for is charged a multiple of the
	// rates the call is priced at -- the serving model's own, or the table's
	// maximum for a model the table doesn't know -- never at the standard
	// price, never free.
	//
	// A service tier is the tier the provider itself served the call from:
	// the agent's request said nothing about it, and a provider can answer
	// with one at any time. It is charged the dearest multiple the table
	// knows -- an assumed ceiling rather than a published price -- and
	// recorded on the stage, in the call log and in a warning, and the stage
	// goes on: failing the stage is what turns one provider's field into a
	// dead run. A provider route that reported what the call cost is not
	// charged the multiple at all: a complete call settles on that figure
	// (D2640), and a partial one is floored by it (below). Pricing the tier
	// at the table's maximum rates instead of the call's own would charge a
	// cheap model a dearer model's money -- a DeepSeek call at Claude's
	// rates -- which inflates the record and the shared day counters and, on
	// a tight cap, halts a run that the model's own rates would not have.
	//
	// A speed or an inference geography the request chose stays a violation,
	// and is the dearer case of the two: the table's maximum rates times
	// SurpriseMultiplier.
	if dims := t.acc.unpricedDims(); len(dims) > 0 {
		// A surprise prices the call whatever else the response named, and
		// the report is only a floor under that charge (O6), so a tier's own
		// warning must not claim the call settled on it. Read before the loop
		// because the warning below is written as each tier is seen, while
		// the charge itself is decided after it.
		surprise := slices.ContainsFunc(dims, func(d unpriced) bool { return !d.tier })
		// settles: the charge below is the provider's own figure (D2640).
		// Only a complete call on a route that reported one, with no
		// surprise priced against it and a report inside ten times the
		// reservation, settles there; a report past that is the malformed
		// case (D2641), which the table's own charge prices instead.
		settles := pr != nil && t.acc.hasReported && !partial && !surprise &&
			pricing.WithFee(t.acc.reported, fee) <= satMul(w, malformedReportMultiple)
		for _, d := range dims {
			if !d.tier {
				rates, surprise = s.o.Prices.Max(), true
				mult = max(mult, int64(pricing.SurpriseMultiplier))
				s.log.Warn("budget: surprise pricing", "model", logValue(serving), "what", d.String())
				if o.violation == "" {
					o.violation = fmt.Sprintf("the response for model %s reported %s, which the budget doesn't price", logValue(serving), d)
				}
				continue
			}
			mult = max(mult, int64(pricing.ConservativeTierMultiplier))
			o.charge.serviceTier = d.value
			// The line the reader uses to explain the figure ends on what
			// the charge actually turns out to be (below): the report a
			// complete call settles on (D2640), the dearer of the multiple
			// and a report that only floors the charge -- a partial call, or
			// a complete one the response also priced as a surprise -- or
			// the multiple alone, where the report is past ten times the
			// reservation and the table's charge is what settles the call
			// (D2641).
			chargedAs := fmt.Sprintf("%dx the rates the call is priced at", mult)
			if pr != nil && t.acc.hasReported {
				switch {
				case settles:
					chargedAs += ", or the provider's reported cost with the route fee, which is what the call settled on, floored at the row's cheapest end"
				case partial || surprise:
					chargedAs += ", or the provider's reported cost with the route fee if dearer"
				}
			}
			s.log.Warn("budget: service tier not priced", "model", logValue(serving), "service_tier", d.value,
				"charged_as", chargedAs)
		}
		// The tier is what the charge turned on only when the rates were the
		// model's own: a fallback the route served (`max`) is the more
		// useful fact to leave in the line, and it is the dearer charge of
		// the two anyway.
		if surprise {
			o.pricedAs = pricedSurprise
		} else if o.pricedAs == pricedTable {
			o.pricedAs = pricedTier
		}
	}
	u := t.acc.usage(rates, p.cacheTTL)
	table := pricing.WithFee(satMul(rates.Cost(u), mult), fee)
	// The conservative multiple is an assumed ceiling and not a published
	// price -- no provider publishes a multiplier for a tier other than
	// standard -- so a partial call whose provider reported what it cost is
	// charged at least that figure, with the route's fee as every charge on
	// that route carries it: an unpublished tier premium never charges less
	// than the provider says the call cost. It can only raise the charge,
	// never lower it, and a report the gateway refused to record -- below
	// zero, above maxReportedUSD, not a number -- is not a floor either,
	// since hasReported is set only inside those bounds. A complete call is
	// not what this floor is for: it settles on the report itself, below.
	//
	// The floor stops at the reservation the call already made, w: the report
	// is the one part of a charge the gateway cannot check against anything
	// of its own, and an unclamped one would charge a single call millions of
	// times its own worst case, halt the run and write that figure into
	// result.json.
	floor := pricing.Micros(0)
	if o.charge.serviceTier != "" && pr != nil && t.acc.hasReported {
		floor = min(pricing.WithFee(t.acc.reported, fee), w)
	}
	o.usage = u
	// The model this call is priced under, which is the one the request named
	// and not the serving model the response's own message_start carried: the
	// per-model token counts the run's record keeps hang off this one (G1.2).
	// The serving model is the claim the dollars follow (ByModel), and a
	// response naming a snapshot of the pin, or a model the table doesn't
	// know at all, must not key the run's own counts.
	o.pricedModel = p.model
	o.model = serving
	o.sent = true
	o.tokens = u.Input + u.CacheWrite5m + u.CacheWrite1h + u.CacheRead + u.Output
	// What this call had cached is what a switch after it re-reads (F24), and
	// it is known because this call's usage was read.
	o.usageRead = true
	// The provider's own figure and the table's band over this call (F7,
	// D2650) are recorded where the charge records the report and not
	// wherever the response carried one: a call whose response carried no
	// report at all, and a call on a route that reports no cost, are in no
	// split the run's report total carries -- but the band is the table's own
	// charge at the row's ends, no route fee and no multiple either: the
	// conservative tier and surprise multiples are what the charge adds to an
	// estimate (F12), while the band is the price a report is read against,
	// and a band carrying a multiple would sit above the floor that same
	// usage is charged at. It is taken over the usage the report is over,
	// which for a partial call is the usage the provider sent and not the
	// output it reserved.
	if !partial {
		// The report is recorded on its own terms (F7, D2650) whatever the
		// charge below turns out to be: it is what the provider said the call
		// cost, and the split and the band are over exactly the calls that
		// carried one.
		if pr != nil && t.acc.hasReported {
			o.charge.recordReport(t.acc.reported, lo, hi, u, haveRow)
		}
		switch {
		case pr == nil || !t.acc.hasReported || o.pricedAs == pricedSurprise:
			// The table's own charge: a call on the Anthropic upstream or on
			// a route that reports no cost has nothing to settle on, and a
			// call priced surprise -- a speed or a geography the request
			// chose -- keeps its penalty charge and does not settle on its
			// report either (O6), the report above naming what the provider
			// charged beside it.
			o.amount = max(table, floor)
		default:
			// A complete call on a provider route settles on what the
			// provider says it cost, plus the route's fee (D2640). The table
			// stays the reservation and the estimate: it is what the call was
			// reserved against, what a report too malformed to price anything
			// settles at, and the floor a report cannot fall below.
			rep := pricing.WithFee(t.acc.reported, fee)
			if rep > satMul(w, malformedReportMultiple) {
				// A report ten times the call's own reservation is not a price
				// (D2641): a figure that far out is a malformed field, a
				// currency the gateway doesn't know, or a provider's own bug,
				// and charging it would halt a run and write it into
				// result.json. The table's own charge stands, and the warning
				// names the figure.
				s.log.Warn("budget: provider reported cost above ten times the reservation",
					"model", logValue(serving), "reported_micros", int64(t.acc.reported), "reserved_micros", int64(w))
				o.amount = table
				break
			}
			// A report above the reservation settles in full and is counted
			// as an overrun: the provider charged it, and understating the
			// charge is what would let a capped run's spend pass its cap.
			o.amount = rep
			// Below the table's cheapest end for the same usage, a report is
			// floored there (D2651): a provider that under-reports, or reports
			// a zero, must not make a call cheaper than the table says it was.
			if haveRow {
				if loFloor := pricing.WithFee(lo.Cost(u), fee); loFloor > o.amount {
					s.log.Warn("budget: provider reported cost below the tier's cheapest end",
						"model", logValue(serving), "reported_micros", int64(t.acc.reported), "floored_micros", int64(loFloor))
					o.amount = loFloor
				}
			}
			o.pricedAs = pricedReported
		}
		o.settled = settledUsage
		return o
	}
	charged := u
	charged.Output = max(u.Output, p.maxTokens)
	o.amount = max(pricing.WithFee(satMul(rates.Cost(charged), mult), fee), floor)
	o.unreconciled = max(o.amount-table, 0)
	o.settled = settledPartial
	if floor > 0 {
		// A partial call whose charge the report floors records it exactly as
		// a complete call's does: without it the stage's Reported, the run's
		// reported_usd and the call log would leave out the one figure that
		// explains the charge, and diagnose's Tier clause -- printed only
		// where the record carries a report -- would go silent on the run
		// that needs it. A partial call the floor does not price keeps
		// recording nothing, as it always has.
		o.charge.recordReport(t.acc.reported, lo, hi, u, haveRow)
	}
	return o
}

// pinSuffix is what may follow the pin in the serving model's name for it
// to be the pin's own snapshot: a date or a short revision number.
var pinSuffix = regexp.MustCompile(`^[-@:]?(\d{8}|\d{4}-\d{2}-\d{2}|v?\d{1,3}(\.\d+)*)$`)

// pinSpelling: the serving model is the pin plus a date or revision suffix,
// so it is the pin's own model. Any other name that merely shares a prefix
// (a variant such as -ultra-pro, a shorter name, the pin as the longer one)
// is a different model.
func pinSpelling(serving, pin string) bool {
	rest, ok := strings.CutPrefix(serving, pin)
	return ok && pinSuffix.MatchString(rest)
}

// countingBody marks sent once the transport reads any byte of it.
type countingBody struct {
	r    io.Reader
	sent *atomic.Bool
}

func (c *countingBody) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.sent.Store(true)
	}
	return n, err
}

// upstreamRequest builds the upstream call: the body unchanged, the
// client's headers but its credentials and encoding wishes, the real
// credential. sent turns true once any of it may have left: the headers
// were written or a byte of the body was read.
func (s *Server) upstreamRequest(ctx context.Context, r *http.Request, rt route, body []byte) (*http.Request, *atomic.Bool, error) {
	sent := &atomic.Bool{}
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { sent.Store(true) }})
	up, err := http.NewRequestWithContext(ctx, http.MethodPost, rt.upstream, &countingBody{r: bytes.NewReader(body), sent: sent})
	if err != nil {
		return nil, nil, errors.New("the upstream URL is invalid")
	}
	up.ContentLength = int64(len(body))
	up.GetBody = nil // the transport never replays the body: the gateway's one retry builds its own request from the body it holds
	if rt.provider != nil {
		// Only what the provider needs: no cookies, no session or agent
		// IDs, no SDK telemetry.
		up.Header = providerHeaders(r.Header)
		s.scrubToken(up.Header)
		if rt.provider.Served {
			// R1/R12 (KS5): a served route's key is the credentials
			// service's, so this is a service call — the same two identities
			// every service call carries (serviceUpstream) — with the
			// provider's name on it, and no key of the job's anywhere. The
			// provider's name is set from the route and never from a header
			// the agent wrote (serviceUpstream drops any it sent).
			h, err := s.serviceUpstream(ctx, rt, up.Header)
			if err != nil {
				return nil, nil, err
			}
			h.Set(HeaderProvider, rt.provider.Name)
			up.Header = h
			return up, sent, nil
		}
		if _, err := rt.provider.attachCredential(up.Header); err != nil {
			return nil, nil, err
		}
		return up, sent, nil
	}
	if s.o.Upstream.Kind == KindOAuth {
		// Tier A (oauth.go): Check 90's header allow-list and the
		// subscription credential, and nothing else. The invariant -- an
		// OAuth token is only ever sent to Anthropic's own endpoint -- is
		// checked inside oauthUpstream, in the one place the token is
		// attached.
		h, err := s.oauthUpstream(rt, r.Header)
		if err != nil {
			return nil, nil, err
		}
		up.Header = h
		return up, sent, nil
	}
	if s.o.Upstream.Kind == KindService {
		// C1.15 (service.go): the job's Google ID token and the run's own,
		// and no credential of the job's -- which the upstream has none of
		// (validate). Both are attached inside serviceUpstream, in the one
		// place they are written.
		h, err := s.serviceUpstream(ctx, rt, r.Header)
		if err != nil {
			return nil, nil, err
		}
		up.Header = h
		return up, sent, nil
	}
	up.Header = forwardHeaders(r.Header)
	s.scrubToken(up.Header)
	switch s.o.Upstream.Kind {
	case "anthropic":
		if s.o.Upstream.APIKey == "" {
			// Defense in depth: the callers refuse a keyless Anthropic call
			// with the nicer, actionable message before they get here, but
			// this request builder must never send an empty credential --
			// x-api-key: "" is an unauthenticated call to Anthropic under
			// this run's own headers.
			return nil, nil, errors.New(config.MissingAnthropicKey)
		}
		up.Header.Set("x-api-key", s.o.Upstream.APIKey)
	case "vertex":
		tok, err := s.o.Upstream.Token.Token()
		if err != nil || tok == nil || tok.AccessToken == "" {
			return nil, nil, errors.New("the Vertex access token isn't available")
		}
		tok.SetAuthHeader(up)
	}
	return up, sent, nil
}

// Headers never forwarded upstream: the client's credentials (the real
// one is set instead), hop-by-hop headers, the encoding the client
// accepts (the upstream is asked for identity), and the Google headers
// that could bill or authorize another project with the run's token.
var dropRequestHeaders = []string{
	"X-Api-Key", "Authorization", "Proxy-Authorization", "X-Goog-Api-Key", "X-Goog-User-Project",
	"Accept-Encoding", "Content-Length", "Host", "Expect",
	"Connection", "Keep-Alive", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

func forwardHeaders(in http.Header) http.Header {
	out := in.Clone()
	for _, k := range in.Values("Connection") {
		for _, f := range strings.Split(k, ",") {
			out.Del(strings.TrimSpace(f))
		}
	}
	for _, k := range dropRequestHeaders {
		out.Del(k)
	}
	out.Set("Accept-Encoding", "identity")
	return out
}

var hopByHop = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Proxy-Connection": true, "Proxy-Authenticate": true,
	"Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
}

// dropResponseHeaders never reach the agent. The rule the list keeps is that a
// header belongs here when what it says must not reach the agent: it identifies
// the organization behind the real key, it sets state on the gateway's origin,
// it names a credential or the person whose token it is, or it is a statement
// one of the two services makes to the run's own process rather than to the
// agent. A later upstream kind that answers with such a header adds it here; a
// header whose content the agent may read does not belong here however the
// upstream came to send it.
//
// The credentials service's answer headers (C1.15, service.go) are the ones
// that name a credential, and they are dropped for every upstream kind rather
// than only under a service one: the tier is what C1.16 charges the call by,
// the name is which of the project's credentials answered, the owner is whose
// token that credential is (F16), the switch is which credential a call moved
// between, and the probe is which tiers were tried. The agent is the one party
// that must never learn the set of credentials its project holds (D143).
//
// The workspace's headroom header (W7, workspace_headroom.go) is dropped for
// the same reason, and the figure it carries is the workspace's own — its month
// across all of its members, per budget.WorkspaceRoom — which is delivered to a
// member's job and to no one else on that side (spec §5: the service answers
// the calling member's job service account "and no one else"). The gateway
// reads it where the credentials service's headers are read (before this copy,
// so the run's own process has it through DeliveredHeadroom) and the agent is
// handed the model's answer without it.
//
// The workspace's refusal marker (workspace_refusal.go) is dropped for the
// headroom's reason and one of its own: the marker is the workspace's own
// statement about itself, delivered to the calling member's job, and it is
// between the two binaries rather than part of any answer the agent is handed.
// A refusal is not relayed at all (D143), so the drop is the belt to that brace
// — a 2xx that carried the header would still not reach the agent with it.
//
// The chain wire's three answer members (chainwire.go: the source that served
// the call, the fallback flag and the served model) are dropped for the
// credential headers' reason: they are the run's own accounting of which of the
// project's sources served a call, which is the set of credentials D143 keeps
// from the agent, and they are read into the step's record hook before this
// copy (serviceAnswer). They join the list for every upstream kind and not
// only a chain-serving one, which is what the list is for: the drop is what
// makes the answer safe to relay, so it does not depend on the run's own
// option, and a service that wrote them to a gateway that asked for nothing
// still does not reach the agent with them.
var dropResponseHeaders = map[string]bool{
	"Anthropic-Organization-Id": true, "Set-Cookie": true, "Set-Cookie2": true,
	HeaderTier: true, HeaderCredential: true, HeaderCredentialOwner: true, HeaderSwitch: true, HeaderProbe: true,
	HeaderSource: true, HeaderFallback: true, HeaderModel: true,
	WorkspaceHeadroomHeader: true, WorkspaceRefusalHeader: true, UnansweredHeader: true,
}

func copyResponseHeaders(dst, src http.Header, decoded bool) {
	for k, vs := range src {
		ck := http.CanonicalHeaderKey(k)
		if hopByHop[ck] || dropResponseHeaders[ck] || ck == "Content-Length" || (decoded && ck == "Content-Encoding") {
			continue
		}
		dst[ck] = append([]string(nil), vs...)
	}
}

// providerSuccessHeaders are the headers of a provider's 2xx the agent may
// see (with the prefixes below): what it needs to read the body and back off.
// Anything else (cookies, account or generation identifiers, unknown
// headers) is the provider's own and stays at the gateway.
var providerSuccessHeaders = map[string]bool{
	"Content-Type": true, "Retry-After": true, "Request-Id": true, "X-Request-Id": true, "Anthropic-Request-Id": true,
	"Cache-Control": true,
}

var providerSuccessPrefixes = []string{"X-Ratelimit-", "Ratelimit-", "Anthropic-Ratelimit-"}

// copyProviderResponseHeaders is copyResponseHeaders for a routed 2xx: an
// allowlist. Content-Encoding goes only when the body was not decoded.
func copyProviderResponseHeaders(dst, src http.Header, decoded bool) {
	for k, vs := range src {
		ck := http.CanonicalHeaderKey(k)
		ok := providerSuccessHeaders[ck] || (ck == "Content-Encoding" && !decoded)
		for _, p := range providerSuccessPrefixes {
			ok = ok || strings.HasPrefix(ck, p)
		}
		if ok {
			dst[ck] = append([]string(nil), vs...)
		}
	}
}

// decodeBody undoes gzip, deflate and zstd, which the gateway asked not
// to get; readable is false for any other encoding, whose usage the
// gateway can't read (its bytes pass through as they are).
func decodeBody(resp *http.Response) (src io.Reader, closeFn func(), decoded, readable bool) {
	encs := resp.Header.Values("Content-Encoding")
	enc := ""
	if len(encs) == 1 {
		enc = strings.ToLower(strings.TrimSpace(encs[0]))
	} else if len(encs) > 1 {
		enc = "multiple"
	}
	nop := func() {}
	switch enc {
	case "", "identity":
		return resp.Body, nop, false, true
	case "gzip", "x-gzip":
		l := &lazyReader{open: func() (io.Reader, func(), error) {
			z, err := gzip.NewReader(resp.Body)
			if err != nil {
				return nil, nil, err
			}
			return z, func() { _ = z.Close() }, nil
		}}
		return l, l.close, true, true
	case "deflate":
		l := &lazyReader{open: func() (io.Reader, func(), error) {
			z, err := zlib.NewReader(resp.Body)
			if err != nil {
				return nil, nil, err
			}
			return z, func() { _ = z.Close() }, nil
		}}
		return l, l.close, true, true
	case "zstd":
		l := &lazyReader{open: func() (io.Reader, func(), error) {
			z, err := zstd.NewReader(resp.Body, zstd.WithDecoderConcurrency(1))
			if err != nil {
				return nil, nil, err
			}
			return z, z.Close, nil
		}}
		return l, l.close, true, true
	}
	return resp.Body, nop, false, false
}

// lazyReader opens its decoder on the first Read, so a decoder that
// reads a header waits for the body like any other read.
type lazyReader struct {
	open func() (io.Reader, func(), error)
	r    io.Reader
	done func()
	err  error
}

func (l *lazyReader) Read(p []byte) (int, error) {
	if l.r == nil && l.err == nil {
		l.r, l.done, l.err = l.open()
	}
	if l.err != nil {
		return 0, l.err
	}
	return l.r.Read(p)
}

func (l *lazyReader) close() {
	if l.done != nil {
		l.done()
	}
}

func isSSE(h http.Header, requested bool) bool {
	mt, _, err := mime.ParseMediaType(h.Get("Content-Type"))
	switch {
	case err != nil:
		return requested
	case mt == "text/event-stream":
		return true
	case mt == "application/json":
		return false
	}
	return requested
}

// pumpEnd is how a response copy ended: which of the two ends of it stopped
// the copy, and which way. err is that read's or write's own error, and it
// never reaches a log line as it stands: it is the transport's text and can
// carry words the peer chose (an HTTP/2 GOAWAY's debug data), so a cut
// stream is reported by the closed set streamEndError makes of it and by
// the side streamCutSide names.
type pumpEnd struct {
	eof      bool  // the upstream's body ended (io.EOF)
	readErr  bool  // reading the upstream's body failed
	writeErr bool  // writing to the agent failed: it went away, or the flush did
	err      error // the read's or the write's error; nil when the body simply ended
}

// pump copies src to the client, flushing after every write, and hands
// each chunk to tee after it was written. It stops when src ends (eof)
// or fails, or the client goes away.
func pump(w io.Writer, rc *http.ResponseController, src io.Reader, tee func([]byte)) pumpEnd {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			_, werr := w.Write(buf[:n])
			if werr == nil {
				werr = rc.Flush()
			}
			tee(buf[:n])
			if werr != nil {
				return pumpEnd{writeErr: true, err: werr}
			}
		}
		if errors.Is(err, io.EOF) {
			// The body ended where its sender meant it to, so there is no
			// error to report: a stream cut here was cut by whatever the
			// upstream decided to send, not by a failure.
			return pumpEnd{eof: true}
		}
		if err != nil {
			return pumpEnd{readErr: true, err: err}
		}
	}
}

// streamCut names which end of the call ended a streamed response before its
// terminal event, from a closed set: what a `budget: stream ended before its
// terminal event` line reports, so the next occurrence says whether the
// upstream, the agent or this gateway stopped the stream.
const (
	cutUpstream = "upstream" // the provider's end, or the network's, ended the body
	cutClient   = "client"   // the agent's end went away: it stopped reading
	cutGateway  = "gateway"  // this gateway cancelled the call (a halt, or Close)
)

// streamCutSide is which end ended a streamed response, from the closed set
// above. The gateway's own cancellation is asked first: a halt or a close
// cancels the call, which then surfaces as both a failed read and a failed
// write, and a reader has to know that it was neither end's fault. The
// request's own context is live while the handler runs, so it is the client
// going away that sets it, not this gateway's cancel (the child context
// forward builds is the one the upstream call carries).
func (s *Server) streamCutSide(r *http.Request, e pumpEnd) string {
	switch {
	case s.hctx.Err() != nil || s.base.Err() != nil:
		return cutGateway
	case r.Context().Err() != nil || e.writeErr:
		return cutClient
	}
	return cutUpstream
}

// The values streamEndError reports, a closed set: what a `budget: stream
// ended before its terminal event` line says in its `error` attribute about
// the read or the write that ended the stream.
const (
	endUnexpectedEOF = "unexpected_eof"   // the body ended mid-message: the connection went away
	endCanceled      = "context_canceled" // the call's own context ended
	endDeadline      = "deadline"         // a clock on the call ran out
	endReset         = "conn_reset"       // reset by the peer's end, or a broken pipe
	endGoAway        = "http2_goaway"     // + ":" + the error code the peer sent
	endStreamError   = "http2_stream"     // + ":" + the error code the peer sent
	endWriteFailed   = "write_failed"     // the write to the agent failed, and nothing named why
	endOther         = "other"
)

// The two HTTP/2 codes, and each is read from the one position the transport
// writes it in and from nothing else: that slot holds ErrCode.String, a name
// from the transport's fixed list, and every other word the message says --
// the GOAWAY's `debug` data above all -- is the peer's text and is never
// taken. Both patterns are anchored on the message's own first byte for that
// reason, spelling out the transport's wording up to the code's slot: an
// unregistered code prints as "unknown error code 0x.." and so matches at
// neither, which leaves the code out, and a word shaped like one further
// along (in the debug data, which follows the GOAWAY's slot, or in the cause
// the stream message appends) is out of a roving scan's reach. A GOAWAY
// spells its code two ways -- "ErrCode=" in the error a body read fails with,
// "ErrCode:" in the one a stream is aborted with -- and each is fixed here to
// the message that uses it.
var (
	goAwayCodeRE = regexp.MustCompile(
		`^(?:http2: server sent GOAWAY and closed the connection; LastStreamID=[0-9]+, ErrCode=` +
			`|http2: Transport received GOAWAY from server ErrCode:)([A-Z0-9_]{1,32})`)
	streamCodeRE = regexp.MustCompile(`^stream error: stream ID [0-9]+; ([A-Z0-9_]{1,32})`)
)

// h2Code is the message's code as the attribute carries it, ":" and all, or
// "" when the message names none.
func h2Code(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); m != nil {
		return ":" + m[1]
	}
	return ""
}

// streamEndError is what the read or the write that ended a streamed
// response failed with, from the closed set above: "" when neither failed,
// so a body that simply ended at an event boundary says so by saying
// nothing.
//
// The set is closed, and the transport's own wording is never logged, for
// the reason nothing else in that line is free text either: those words are
// not this gateway's. An HTTP/2 GOAWAY is what makes that concrete -- the
// transport prints the peer's own `debug` data into its message -- so a
// provider could name anything it liked in the line, exactly as a provider
// must not be able to name an event (usageTee.lastEvent). What is left is
// the kind of failure, and for the two HTTP/2 failures that carry one, the
// code the peer sent, which is a name from a fixed list.
func streamEndError(e pumpEnd) string {
	if e.err == nil {
		return ""
	}
	switch {
	case errors.Is(e.err, context.Canceled):
		return endCanceled
	case errors.Is(e.err, context.DeadlineExceeded):
		return endDeadline
	case errors.Is(e.err, io.ErrUnexpectedEOF):
		return endUnexpectedEOF
	case errors.Is(e.err, syscall.ECONNRESET), errors.Is(e.err, syscall.EPIPE):
		return endReset
	}
	s := e.err.Error()
	switch {
	// The HTTP/2 transport's own words, and the openings it fixes them to:
	// it is bundled unexported (net/http/internal/http2), so its errors
	// cannot be matched as values and are recognized here as the text it
	// writes. All three of its GOAWAY messages are this one case -- a server
	// restarting or shutting down sends the frame and the body read fails
	// with whichever of them the transport was in -- and the frame's word is
	// the transport's, not the peer's, which is why it may be matched at all.
	case strings.HasPrefix(s, "http2:") && strings.Contains(s, "GOAWAY"):
		return endGoAway + h2Code(goAwayCodeRE, s)
	case strings.HasPrefix(s, "stream error: stream ID "):
		return endStreamError + h2Code(streamCodeRE, s)
	}
	if e.writeErr {
		return endWriteFailed
	}
	return endOther
}

func isRedirect(status int) bool { return status >= 300 && status <= 399 }

// maxCountsInFlight bounds the token counts forwarded at once: they are
// free, but each spends the organization's rate limit with the real key.
const maxCountsInFlight = 4

// forwardFree forwards a token count: free, no reservation, and a log line
// with only its status and sizes.
func (s *Server) forwardFree(w http.ResponseWriter, r *http.Request, rt route) {
	select {
	case s.countSlots <- struct{}{}:
		defer func() { <-s.countSlots }()
	default:
		writeError(w, http.StatusTooManyRequests, "rate_limit_error", "fugaro: too many token counts in flight; retry shortly")
		s.log.Info("token count refused", "stage", s.stageName(), "status", http.StatusTooManyRequests)
		return
	}
	body, status, msg := readBody(r)
	if status != 0 {
		writeError(w, status, errorTypeFor(status), msg)
		return
	}
	m, err := s.countRoutedModel(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "fugaro: "+err.Error())
		s.log.Info("token count", "stage", s.stageName(), "status", http.StatusBadRequest, "request_bytes", len(body), "response_bytes", 0)
		return
	}
	if m != "" {
		// The only upstream here is Anthropic's, and a provider's model's
		// conversation is not sent there; counting is not proven on the
		// provider, so the agent estimates by itself.
		writeError(w, http.StatusNotFound, "not_found_error", "fugaro: token counting isn't available for model "+logValue(m))
		s.log.Info("token count", "stage", s.stageName(), "status", http.StatusNotFound, "request_bytes", len(body), "response_bytes", 0)
		return
	}
	if s.o.Upstream.Kind == "anthropic" && s.o.Upstream.APIKey == "" {
		// A count for a model no route claims goes to Anthropic, which needs
		// the key the run may not have (§6.1). The same refusal as a
		// messages call's -- 400 invalid_request_error, recorded as a
		// violation -- so the two paths of one missing key read alike.
		s.violationNow(missingAnthropicKey)
		writeError(w, http.StatusBadRequest, "invalid_request_error", "fugaro: "+missingAnthropicKey)
		s.log.Warn("budget: request refused", "stage", s.stageName(), "violation", missingAnthropicKey)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.base, cancel)
	defer stop()
	stopHalt := context.AfterFunc(s.hctx, cancel)
	defer stopHalt()
	up, _, err := s.upstreamRequest(ctx, r, rt, body)
	if err != nil {
		if s.o.Upstream.Kind == KindService && errors.Is(err, errServiceUnidentified) {
			// C1.15 (service.go), D143: as a Messages call's, a count this
			// job cannot present its identity on halts the run rather than
			// being answered 502 per call. Nothing was sent.
			s.haltService(w, stateDetailUnidentified)
			return
		}
		writeError(w, http.StatusBadGateway, "api_error", "fugaro: "+err.Error())
		return
	}
	resp, err := s.client.Do(up)
	if err != nil {
		if s.o.Upstream.Kind == KindService && s.serviceUnreachable(w, s.base, r.Context()) {
			// C1.15 (service.go), D2983: as a Messages call's, a count that
			// could not reach the service is what ends the stage in flight and
			// starts the run's wait, and the halt comes when the bound is
			// spent. It is never retried here and never fallen back from. A
			// count holds no reservation, so there is nothing to settle either
			// way.
			return
		}
		if r.Context().Err() == nil {
			writeError(w, http.StatusBadGateway, "api_error", "fugaro: the upstream request failed")
		}
		return
	}
	defer resp.Body.Close()
	if s.o.Upstream.Kind == KindService {
		// C1.15 (service.go): a count is free and settles nothing, so its
		// answer is not asked for a tier -- but a refusal is the service's
		// own answer here too, and is acted on rather than copied to the
		// agent (D143). A model answer passed through.
		if _, done, _, _, _ := s.serviceAnswer(w, resp, false, false, ""); done {
			return
		}
	}
	src, closeSrc, decoded, _ := decodeBody(resp)
	defer closeSrc()
	copyResponseHeaders(w.Header(), resp.Header, decoded)
	var out io.Writer = w
	var rw *redactWriter
	if s.o.Upstream.Kind == KindOAuth || s.o.Upstream.Kind == KindService {
		// Tier A (oauth.go), and a service call (C1.15): a token count goes
		// upstream with a credential too, and this path copies the answer
		// through unread -- so an answer that echoes the credential is
		// scrubbed here exactly as a messages call's is. Without this a
		// count_tokens call would hand the token to the agent.
		key := keyFrom(up.Header)
		redactHeaders(w.Header(), key)
		if s.o.Upstream.Kind == KindService {
			// The run's identity is on this call too (HeaderRunIdentity),
			// and is dropped from an answer that echoes it -- headers and
			// body both, as in forward.
			run := up.Header.Get(HeaderRunIdentity)
			redactHeaders(w.Header(), run)
			rw = newRedactWriter(w, key, run)
		} else {
			rw = newRedactWriter(w, key)
		}
		out = rw
	}
	w.WriteHeader(resp.StatusCode)
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	var n int64
	pump(out, rc, src, func(b []byte) { n += int64(len(b)) })
	if rw != nil {
		_ = rw.Close()
	}
	s.log.Info("token count", "stage", s.stageName(), "status", resp.StatusCode, "request_bytes", len(body), "response_bytes", n)
}

func errorTypeFor(status int) string {
	if status == http.StatusRequestEntityTooLarge {
		return "request_too_large"
	}
	return "invalid_request_error"
}

// jsonString quotes s as a JSON string.
func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// countRoutedModel is the model of a count_tokens body when a route claims
// it ("" when none does). With routes, a body that is not one clean JSON
// object (duplicate or odd keys, malformed) is an error: it never falls
// through to Anthropic, which may read it differently than the gateway
// did. Any spelling of the key "model" counts.
func (s *Server) countRoutedModel(body []byte) (string, error) {
	if len(s.o.Routes) == 0 {
		return "", nil
	}
	if err := checkKeys(body); err != nil {
		return "", errors.New("the request body is not acceptable: " + err.Error())
	}
	var top map[string]any
	if err := json.Unmarshal(body, &top); err != nil {
		return "", errors.New("the request body is not a JSON object")
	}
	for k, v := range top {
		if m, ok := v.(string); ok && strings.EqualFold(k, "model") && routeFor(m, s.o.Routes) != nil {
			return m, nil
		}
	}
	return "", nil
}
