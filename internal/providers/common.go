// Package providers implements the eleven fixed, read-only command groups.
// Each provider builds its own httpx.Client from a fixed Policy; no command
// accepts a URL, host, query language or file path from the caller.
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pill-tech/pill-legal-cli/internal/cache"
	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
)

// Runtime carries process-wide dependencies into commands.
type Runtime struct {
	CacheRoot string
	// HTTPOptions is the zero value in production; tests inject a dialer.
	HTTPOptions httpx.Options
	// Intervals overrides per-host spacing (tests only; nil in production).
	Intervals map[string]time.Duration
	clients   map[string]*httpx.Client
}

// Client returns the policy-bound client for one provider key.
func (rt *Runtime) Client(key string, p httpx.Policy) *httpx.Client {
	if rt.clients == nil {
		rt.clients = map[string]*httpx.Client{}
	}
	if c, ok := rt.clients[key]; ok {
		return c
	}
	if rt.Intervals != nil {
		if d, ok := rt.Intervals[key]; ok {
			p.MinInterval = d
		}
	}
	o := rt.HTTPOptions
	if o.StateDir == "" && rt.CacheRoot != "" {
		o.StateDir = filepath.Join(rt.CacheRoot, "ratelimit")
	}
	c := httpx.New(p, o)
	rt.clients[key] = c
	return c
}

// Cache opens the bulk-download cache.
func (rt *Runtime) Cache() (*cache.Store, error) {
	if rt.CacheRoot == "" {
		return nil, errors.New("no cache directory")
	}
	return cache.Open(rt.CacheRoot)
}

// Args are parsed positionals and flags for one command.
type Args struct {
	Pos   []string
	Flags map[string]string
}

// Flag returns a flag value or def.
func (a Args) Flag(name, def string) string {
	if v, ok := a.Flags[name]; ok {
		return v
	}
	return def
}

// Command is one fixed subcommand.
type Command struct {
	Group    string
	Name     string // empty when the group has no subcommands
	Usage    string
	MinArgs  int
	MaxArgs  int
	Flags    []string
	Required []string
	Run      func(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error)
}

// Error kinds surfaced to the CLI.
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

type ParseError struct{ Msg string }

func (e *ParseError) Error() string { return e.Msg }

type NotFoundError struct{ Msg string }

func (e *NotFoundError) Error() string { return e.Msg }

func usagef(f string, a ...any) error    { return &UsageError{Msg: fmt.Sprintf(f, a...)} }
func parsef(f string, a ...any) error    { return &ParseError{Msg: fmt.Sprintf(f, a...)} }
func notFoundf(f string, a ...any) error { return &NotFoundError{Msg: fmt.Sprintf(f, a...)} }

// Registry lists every command, in help order.
func Registry() []Command {
	var out []Command
	out = append(out, gleifCommands()...)
	out = append(out, wblCommands()...)
	out = append(out, eurlexCommands()...)
	out = append(out, euNationalCommands()...)
	out = append(out, ukCommands()...)
	out = append(out, canadaCommands()...)
	out = append(out, australiaCommands()...)
	out = append(out, japanCommands()...)
	out = append(out, koreaCommands()...)
	out = append(out, taiwanCommands()...)
	out = append(out, uruguayCommands()...)
	return out
}

// ---------- validation helpers ----------

const maxQueryRunes = 200

// cleanQuery validates a free-text search term: printable, bounded, no
// control characters. It is only ever placed into a URL via url.Values or a
// JSON string, never concatenated into a query language.
func cleanQuery(q string) (string, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return "", usagef("search query must not be empty")
	}
	if !utf8.ValidString(q) {
		return "", usagef("search query must be valid UTF-8")
	}
	if utf8.RuneCountInString(q) > maxQueryRunes {
		return "", usagef("search query longer than %d characters", maxQueryRunes)
	}
	for _, r := range q {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return "", usagef("search query contains control characters")
		}
	}
	return q, nil
}

func parseLimit(a Args, def, max int) (int, error) {
	v := a.Flag("limit", "")
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > max {
		return 0, usagef("--limit must be an integer between 1 and %d", max)
	}
	return n, nil
}

func match(re *regexp.Regexp, v, what string) error {
	if !re.MatchString(v) {
		return usagef("invalid %s %q", what, v)
	}
	return nil
}

// buildURL joins a fixed base with escaped path segments and query values.
// Segments are validated by each command before they get here.
func buildURL(base string, segments []string, q url.Values) string {
	s := base
	if len(segments) > 0 {
		s = strings.TrimSuffix(base, "/")
	}
	for _, seg := range segments {
		s += "/" + url.PathEscape(seg)
	}
	if len(q) > 0 {
		s += "?" + q.Encode()
	}
	return s
}

func decodeJSON(b []byte, v any, what string) error {
	b = []byte(strings.TrimPrefix(string(b), "\ufeff"))
	if err := json.Unmarshal(b, v); err != nil {
		return parsef("%s: invalid JSON: %v", what, err)
	}
	return nil
}

// textLimit bounds statute text placed in output.
const textLimit = 200_000

func clip(s string, caveats *[]string, what string) string {
	if utf8.RuneCountInString(s) <= textLimit {
		return s
	}
	*caveats = append(*caveats, fmt.Sprintf("%s truncated to %d characters; fetch a narrower element/section for the rest", what, textLimit))
	r := []rune(s)
	return string(r[:textLimit])
}

func str(m map[string]any, keys ...string) string {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = mm[k]
	}
	switch v := cur.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case nil:
		return ""
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func sortedKeys(m map[string]string) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func itoa(n int) string { return strconv.Itoa(n) }
