package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
)

// KoreaMCPURL is the only URL pill-legal ever POSTs to.
const KoreaMCPURL = "https://www.law.go.kr/lawmcp"

var koreaPolicy = httpx.Policy{Hosts: []string{"www.law.go.kr"}, PostURLs: []string{KoreaMCPURL},
	AcceptEmpty202POST: true, MinInterval: 2 * time.Second}

// KoreaAllowedTools is the hard allowlist of MCP tools this client calls.
var KoreaAllowedTools = map[string]bool{"search_law_name": true, "get_article": true}

const koreaRights = "Source: Ministry of Government Legislation, National Law Information Center (OPEN LAW MCP, https://open.law.go.kr). Statutes are not protected works under Copyright Act art. 7(1); commentary and other content are excluded."

var (
	krMSTRE    = regexp.MustCompile(`^[0-9]{1,10}$`)
	krDateRE   = regexp.MustCompile(`^[0-9]{8}$`)
	krBranchRE = regexp.MustCompile(`^[0-9]{1,2}$`)
)

func koreaCommands() []Command {
	return []Command{
		{Group: "korea", Name: "search", Usage: "korea search <law name>", MinArgs: 1, MaxArgs: 1, Run: krSearch},
		{Group: "korea", Name: "article", Usage: "korea article <mst> [--jo <article>] [--branch <n>] [--ef-yd YYYYMMDD]",
			MinArgs: 1, MaxArgs: 1, Flags: []string{"jo", "branch", "ef-yd"}, Run: krArticle},
	}
}

type mcpSession struct {
	c       *httpx.Client
	session string
	nextID  int
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// decodeRPC accepts a JSON body or an SSE stream carrying one JSON-RPC
// message in its data: lines.
func decodeRPC(body []byte, wantID int) (*rpcResponse, error) {
	body = bytes.TrimSpace(body)
	var payloads [][]byte
	if bytes.HasPrefix(body, []byte("{")) {
		payloads = [][]byte{body}
	} else {
		var cur []byte
		for _, line := range bytes.Split(body, []byte("\n")) {
			line = bytes.TrimRight(line, "\r")
			if d, ok := bytes.CutPrefix(line, []byte("data:")); ok {
				cur = append(cur, bytes.TrimSpace(d)...)
			} else if len(line) == 0 && len(cur) > 0 {
				payloads = append(payloads, cur)
				cur = nil
			}
		}
		if len(cur) > 0 {
			payloads = append(payloads, cur)
		}
	}
	for _, p := range payloads {
		var r rpcResponse
		if json.Unmarshal(p, &r) != nil || r.JSONRPC != "2.0" {
			continue
		}
		if string(r.ID) != strconv.Itoa(wantID) {
			continue
		}
		if r.Error != nil {
			return nil, &ParseError{Msg: fmt.Sprintf("korea mcp error %d: %s", r.Error.Code, r.Error.Message)}
		}
		return &r, nil
	}
	return nil, parsef("korea mcp: no JSON-RPC response with id %d", wantID)
}

func (s *mcpSession) post(ctx context.Context, msg map[string]any) (*httpx.Response, error) {
	b, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	hdr := map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2025-03-26"}
	if s.session != "" {
		hdr["Mcp-Session-Id"] = s.session
	}
	return s.c.Post(ctx, KoreaMCPURL, b, hdr)
}

var sessionRE = regexp.MustCompile(`^[\x21-\x7e]{1,200}$`)

// koreaConnect performs the mandatory initialize handshake.
func koreaConnect(ctx context.Context, rt *Runtime) (*mcpSession, error) {
	s := &mcpSession{c: rt.Client("korea", koreaPolicy), nextID: 1}
	res, err := s.post(ctx, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-03-26", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "pill-legal", "version": strings.TrimPrefix(strings.Fields(httpx.UserAgent)[0], "pill-legal/")}}})
	if err != nil {
		return nil, err
	}
	r, err := decodeRPC(res.Body, 1)
	if err != nil {
		return nil, err
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools *json.RawMessage `json:"tools"`
		} `json:"capabilities"`
	}
	if json.Unmarshal(r.Result, &init) != nil || init.ProtocolVersion == "" || init.Capabilities.Tools == nil {
		return nil, parsef("korea mcp: initialize result lacks protocolVersion/tools capability")
	}
	if sid := res.Header.Get("Mcp-Session-Id"); sid != "" {
		if !sessionRE.MatchString(sid) {
			return nil, parsef("korea mcp: invalid session id")
		}
		s.session = sid
	}
	if _, err := s.post(ctx, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		return nil, err
	}
	s.nextID = 2
	return s, nil
}

// callTool invokes one allowlisted tool and returns its text content.
func (s *mcpSession) callTool(ctx context.Context, name string, args map[string]any) (string, error) {
	if !KoreaAllowedTools[name] {
		return "", &UsageError{Msg: "korea mcp: tool " + strconv.Quote(name) + " is not allowlisted"}
	}
	id := s.nextID
	s.nextID++
	res, err := s.post(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	if err != nil {
		return "", err
	}
	r, err := decodeRPC(res.Body, id)
	if err != nil {
		return "", err
	}
	var out struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(r.Result, &out); err != nil {
		return "", parsef("korea mcp: bad tools/call result")
	}
	var b strings.Builder
	for _, c := range out.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	if out.IsError {
		return "", parsef("korea mcp tool error: %s", truncate(b.String(), 300))
	}
	if b.Len() == 0 {
		return "", parsef("korea mcp: empty tool result")
	}
	return b.String(), nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func krEnv(kind, citation string, data any) *envelope.Envelope {
	return &envelope.Envelope{Country: "KR", Authority: "Ministry of Government Legislation — National Law Information Center", Kind: kind,
		OfficialURL: "https://www.law.go.kr/", Language: "ko", Citation: citation, RightsNotice: koreaRights,
		Caveats: []string{"Statutory text only; exclude commentary. Articles marked 삭제 (deleted) have no effect."}, Data: data}
}

func parseMaybeJSON(s string) any {
	var v any
	if json.Unmarshal([]byte(s), &v) == nil {
		return v
	}
	return s
}

func krSearch(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	q, err := cleanQuery(a.Pos[0])
	if err != nil {
		return nil, err
	}
	s, err := koreaConnect(ctx, rt)
	if err != nil {
		return nil, err
	}
	text, err := s.callTool(ctx, "search_law_name", map[string]any{"query": q})
	if err != nil {
		return nil, err
	}
	var body struct {
		Total   string           `json:"총건수"`
		Results []map[string]any `json:"결과"`
	}
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		return nil, parsef("korea: search result is not JSON")
	}
	items := []map[string]any{}
	for _, r := range body.Results {
		items = append(items, map[string]any{"mst": r["MST"], "name": r["법령명"], "effective_date": r["시행일자"], "ef_yd": r["ef_yd"],
			"promulgation_date": r["공포일자"], "law_type": r["법령구분"], "ministry": r["소관부처"], "amendment": r["제개정"]})
	}
	return krEnv("statute_search", "", map[string]any{"query": q, "total": body.Total, "results": items}), nil
}

func krArticle(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	mst := strings.TrimSpace(a.Pos[0])
	if err := match(krMSTRE, mst, "MST"); err != nil {
		return nil, err
	}
	jo := 1
	if v := a.Flag("jo", ""); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 9999 {
			return nil, usagef("--jo must be an article number between 1 and 9999")
		}
		jo = n
	}
	args := map[string]any{"mst": mst, "no": jo}
	cit := "MST " + mst + " 제" + strconv.Itoa(jo) + "조"
	if b := a.Flag("branch", ""); b != "" {
		if !krBranchRE.MatchString(b) {
			return nil, usagef("--branch must be 1-2 digits")
		}
		args["branch"] = b
		cit += "의" + b
	}
	if d := a.Flag("ef-yd", ""); d != "" {
		if !krDateRE.MatchString(d) {
			return nil, usagef("--ef-yd must be YYYYMMDD")
		}
		args["ef_yd"] = d
	}
	s, err := koreaConnect(ctx, rt)
	if err != nil {
		return nil, err
	}
	text, err := s.callTool(ctx, "get_article", args)
	if err != nil {
		return nil, err
	}
	env := krEnv("statute_article", cit, map[string]any{"mst": mst, "article": jo, "branch": a.Flag("branch", ""), "result": parseMaybeJSON(text)})
	if a.Flag("jo", "") == "" {
		env.Caveats = append(env.Caveats, "No --jo given; returned article 1.")
	}
	if strings.Contains(text, "법령명_주의") {
		env.Caveats = append(env.Caveats, "Provider warns the returned law differs from the request (법령명_주의).")
	}
	env.EffectiveDate = a.Flag("ef-yd", "")
	return env, nil
}
