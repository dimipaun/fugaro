package gateway

import (
	"regexp"
	"strings"

	"github.com/dimipaun/fugaro/internal/pricing"
)

// callLog is one model call's log line. It holds no header but the two
// Claude Code IDs and no byte of any body: only the error type of an
// upstream error.
type callLog struct {
	stage, model, servingModel string
	route                      string // the provider the call went to; "" is the Anthropic upstream
	status                     int    // the upstream's, or the gateway's own refusal; 0: no status
	stream                     bool
	usage                      pricing.Usage // reported
	reserved, charged          pricing.Micros
	reported                   pricing.Micros // what the provider said the call cost, and what a complete provider call settles at (D2640)
	pricedAs, settled          string
	sessionID, agentID         string
	errorType                  string
	providerDetail             string // a refusing provider's scrubbed words
	maxTokens                  int64  // the request's
	toolTypes                  string // the request's distinct tool types ("custom" for a client tool)
	// serviceTier is the usage.service_tier a response reported that the
	// table has no multiplier for: the call was charged conservatively and
	// the tier is recorded here under the provider's own name. "" for a
	// priced tier, the standard one included.
	serviceTier string
}

func (s *Server) logCall(c callLog) {
	u := c.usage
	attrs := []any{
		"stage", c.stage,
		"model", logValue(c.model),
		"serving_model", logValue(c.servingModel),
		"status", c.status,
		"stream", c.stream,
		"max_tokens", c.maxTokens,
		"tool_types", logValue(c.toolTypes),
		"in", u.Input,
		"cache_write_5m", u.CacheWrite5m,
		"cache_write_1h", u.CacheWrite1h,
		"cache_read", u.CacheRead,
		"out", u.Output,
		"web_searches", u.WebSearches,
		"reserved_micros", int64(c.reserved),
		"charged_micros", int64(c.charged),
		"priced_as", c.pricedAs,
		"settled", c.settled,
		"session_id", logValue(c.sessionID),
		"agent_id", logValue(c.agentID),
	}
	if c.route != "" {
		attrs = append(attrs, "route", c.route)
	}
	if c.serviceTier != "" {
		attrs = append(attrs, "service_tier", logValue(c.serviceTier))
	}
	if c.reported > 0 {
		attrs = append(attrs, "reported_micros", int64(c.reported))
	}
	if c.errorType != "" {
		attrs = append(attrs, "error_type", errorTypeValue(c.errorType))
	}
	if c.providerDetail != "" {
		attrs = append(attrs, "provider_error", c.providerDetail)
	}
	s.log.Info("model call", attrs...)
}

// maxLogValue bounds a client-chosen string in a log line or a message.
const maxLogValue = 128

func logValue(s string) string {
	if len(s) > maxLogValue {
		s = strings.ToValidUTF8(s[:maxLogValue], "")
	}
	return s
}

var errorTypeRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// errorTypeValue keeps an upstream error.type only when it looks like
// one, so nothing else an error body says reaches the log.
func errorTypeValue(s string) string {
	if errorTypeRE.MatchString(s) {
		return s
	}
	return "unrecognized"
}
