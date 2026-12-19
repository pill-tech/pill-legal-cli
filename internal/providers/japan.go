package providers

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
	"github.com/pill-tech/pill-legal-cli/internal/safeparse"
)

const jpBase = "https://laws.e-gov.go.jp/api/2"

var jpPolicy = httpx.Policy{Hosts: []string{"laws.e-gov.go.jp"}}

const jpRights = "Source: e-Gov Laws (Digital Agency, Japan). Statutory text is not subject to copyright under Copyright Act art. 13; e-Gov site terms apply to other content. Japanese is the authoritative language."

var (
	jpLawIDRE = regexp.MustCompile(`^[0-9]{3}[A-Z0-9_]{4,60}$`)
	jpElmRE   = regexp.MustCompile(`^[A-Za-z]+(?:_[0-9_]+)?(?:-[A-Za-z]+(?:_[0-9_]+)?){0,5}$`)
)

func japanCommands() []Command {
	return []Command{
		{Group: "japan", Name: "get", Usage: "japan get <law-id> [--elm <element>]", MinArgs: 1, MaxArgs: 1, Flags: []string{"elm"}, Run: jpGet},
		{Group: "japan", Name: "search", Usage: "japan search <title words> [--limit N]", MinArgs: 1, MaxArgs: 1, Flags: []string{"limit"}, Run: jpSearch},
	}
}

type jpLawInfo struct {
	LawType          string `json:"law_type"`
	LawID            string `json:"law_id"`
	LawNum           string `json:"law_num"`
	PromulgationDate string `json:"promulgation_date"`
}

type jpRevision struct {
	LawRevisionID            string `json:"law_revision_id"`
	LawTitle                 string `json:"law_title"`
	LawTitleKana             string `json:"law_title_kana"`
	Category                 string `json:"category"`
	Updated                  string `json:"updated"`
	AmendmentEnforcementDate string `json:"amendment_enforcement_date"`
	RepealStatus             string `json:"repeal_status"`
	CurrentRevisionStatus    string `json:"current_revision_status"`
}

// jpText renders the e-Gov JSON element tree ({tag, attr, children}).
func jpText(raw json.RawMessage) string {
	var b strings.Builder
	block := map[string]bool{"Article": true, "Paragraph": true, "Item": true, "Subitem1": true, "Subitem2": true,
		"ArticleCaption": true, "ChapterTitle": true, "SectionTitle": true, "PartTitle": true, "LawTitle": true, "Preamble": true, "TableRow": true}
	var walk func(json.RawMessage, int)
	walk = func(m json.RawMessage, depth int) {
		if depth > 256 {
			return
		}
		var s string
		if json.Unmarshal(m, &s) == nil {
			b.WriteString(s)
			return
		}
		var n struct {
			Tag      string            `json:"tag"`
			Children []json.RawMessage `json:"children"`
		}
		if json.Unmarshal(m, &n) != nil || n.Tag == "Rt" {
			return
		}
		if block[n.Tag] {
			b.WriteByte('\n')
		}
		for _, c := range n.Children {
			walk(c, depth+1)
		}
		if strings.HasSuffix(n.Tag, "Title") || strings.HasSuffix(n.Tag, "Num") {
			b.WriteByte(' ')
		}
	}
	walk(raw, 0)
	var lines []string
	for _, l := range strings.Split(b.String(), "\n") {
		if l = safeparse.Collapse(l); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

func jpEnv(kind string, info jpLawInfo, rev jpRevision, data any) *envelope.Envelope {
	return &envelope.Envelope{Country: "JP", Authority: "Digital Agency — e-Gov Laws", Kind: kind,
		OfficialURL: "https://laws.e-gov.go.jp/law/" + info.LawID, Language: "ja",
		Citation: strings.TrimSpace(rev.LawTitle + "（" + info.LawNum + "）"), Version: rev.LawRevisionID,
		EffectiveDate: rev.AmendmentEnforcementDate, RightsNotice: jpRights,
		Caveats: []string{"Statutory text only; preserve the as-of revision and the Japanese source. Translations are unofficial."}, Data: data}
}

func jpGet(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	id := strings.ToUpper(strings.TrimSpace(a.Pos[0]))
	if err := match(jpLawIDRE, id, "law id (e.g. 321CONSTITUTION)"); err != nil {
		return nil, err
	}
	v := url.Values{}
	kind := "statute"
	if elm := a.Flag("elm", ""); elm != "" {
		if !jpElmRE.MatchString(elm) {
			return nil, usagef("invalid --elm %q (e.g. Article_13)", elm)
		}
		v.Set("elm", elm)
		kind = "statute_element"
	}
	c := rt.Client("japan", jpPolicy)
	res, err := c.Get(ctx, buildURL(jpBase, []string{"law_data", id}, v), map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	var body struct {
		LawInfo      jpLawInfo       `json:"law_info"`
		RevisionInfo jpRevision      `json:"revision_info"`
		LawFullText  json.RawMessage `json:"law_full_text"`
	}
	if err := decodeJSON(res.Body, &body, "japan"); err != nil {
		return nil, err
	}
	if body.LawInfo.LawID != id {
		return nil, parsef("japan: response law_id %q does not match %q", body.LawInfo.LawID, id)
	}
	env := jpEnv(kind, body.LawInfo, body.RevisionInfo, nil)
	text := jpText(body.LawFullText)
	if text == "" {
		return nil, parsef("japan: empty law text")
	}
	env.Data = map[string]any{
		"law_id": id, "law_num": body.LawInfo.LawNum, "law_type": body.LawInfo.LawType, "title": body.RevisionInfo.LawTitle,
		"title_kana": body.RevisionInfo.LawTitleKana, "promulgation_date": body.LawInfo.PromulgationDate,
		"revision_id": body.RevisionInfo.LawRevisionID, "updated": body.RevisionInfo.Updated,
		"repeal_status": body.RevisionInfo.RepealStatus, "current_revision_status": body.RevisionInfo.CurrentRevisionStatus,
		"element": a.Flag("elm", ""), "text": clip(text, &env.Caveats, "text"),
	}
	return env, nil
}

func jpSearch(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	q, err := cleanQuery(a.Pos[0])
	if err != nil {
		return nil, err
	}
	limit, err := parseLimit(a, 10, 100)
	if err != nil {
		return nil, err
	}
	v := url.Values{}
	v.Set("law_title", q)
	v.Set("limit", itoa(limit))
	c := rt.Client("japan", jpPolicy)
	res, err := c.Get(ctx, buildURL(jpBase, []string{"laws"}, v), map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	var body struct {
		TotalCount int `json:"total_count"`
		Laws       []struct {
			LawInfo         jpLawInfo  `json:"law_info"`
			RevisionInfo    jpRevision `json:"revision_info"`
			CurrentRevision jpRevision `json:"current_revision_info"`
		} `json:"laws"`
	}
	if err := decodeJSON(res.Body, &body, "japan"); err != nil {
		return nil, err
	}
	items := []map[string]string{}
	for _, l := range body.Laws {
		items = append(items, map[string]string{"law_id": l.LawInfo.LawID, "law_num": l.LawInfo.LawNum, "title": l.CurrentRevision.LawTitle,
			"law_type": l.LawInfo.LawType, "promulgation_date": l.LawInfo.PromulgationDate, "revision_id": l.CurrentRevision.LawRevisionID})
	}
	env := jpEnv("statute_search", jpLawInfo{}, jpRevision{}, map[string]any{"query": q, "total": body.TotalCount, "results": items})
	env.OfficialURL = "https://laws.e-gov.go.jp/"
	env.Citation = ""
	return env, nil
}
