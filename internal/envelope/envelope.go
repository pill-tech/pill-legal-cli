// Package envelope defines the single JSON shape every pill-legal command
// prints on stdout, and the structured error printed on stderr.
package envelope

import (
	"encoding/json"
	"io"
	"time"
)

// Envelope is the stable output contract. Every field is always present.
type Envelope struct {
	Country       string   `json:"country"`
	Authority     string   `json:"authority"`
	Kind          string   `json:"kind"`
	OfficialURL   string   `json:"official_url"`
	Language      string   `json:"language"`
	Citation      string   `json:"citation"`
	Version       string   `json:"version"`
	EffectiveDate string   `json:"effective_date"`
	RetrievedAt   string   `json:"retrieved_at"`
	RightsNotice  string   `json:"rights_notice"`
	Caveats       []string `json:"caveats"`
	Data          any      `json:"data"`
}

// Fields lists the envelope keys in contract order (used by tests).
var Fields = []string{"country", "authority", "kind", "official_url", "language", "citation",
	"version", "effective_date", "retrieved_at", "rights_notice", "caveats", "data"}

// Now is replaceable in tests.
var Now = func() time.Time { return time.Now().UTC() }

// Stamp fills RetrievedAt and normalizes nil slices.
func (e *Envelope) Stamp() {
	if e.RetrievedAt == "" {
		e.RetrievedAt = Now().Format(time.RFC3339)
	}
	if e.Caveats == nil {
		e.Caveats = []string{}
	}
	if e.Data == nil {
		e.Data = map[string]any{}
	}
}

// Write prints e as indented JSON.
func Write(w io.Writer, e *Envelope) error {
	e.Stamp()
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(e)
}

// ErrorBody is the stderr error contract.
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail describes one failure.
type ErrorDetail struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	Command           string `json:"command,omitempty"`
	HTTPStatus        int    `json:"http_status,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

// WriteError prints a structured error.
func WriteError(w io.Writer, d ErrorDetail) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(ErrorBody{Error: d})
}
