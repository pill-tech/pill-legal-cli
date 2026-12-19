package providers

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
)

const auBase = "https://api.prod.legislation.gov.au/v1"

var auPolicy = httpx.Policy{Hosts: []string{"api.prod.legislation.gov.au"}}

const auRights = "Federal Register of Legislation, © Commonwealth of Australia, CC BY 4.0 (https://www.legislation.gov.au/terms-of-use) except the Commonwealth Coat of Arms and content marked otherwise. Pill has not modified the source data beyond reformatting."

var (
	auTitleRE = regexp.MustCompile(`^[A-Z][0-9]{4}[A-Z][0-9]{5}$`)
	odataRE   = regexp.MustCompile(`^[\p{L}\p{N} .,'’()&/-]{2,120}$`)
)

func australiaCommands() []Command {
	return []Command{
		{Group: "australia", Name: "get", Usage: "australia get <title-id>", MinArgs: 1, MaxArgs: 1, Run: auGet},
		{Group: "australia", Name: "search", Usage: "australia search <title words> [--limit N]", MinArgs: 1, MaxArgs: 1, Flags: []string{"limit"}, Run: auSearch},
	}
}

type auTitle struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	MakingDate    string `json:"makingDate"`
	Collection    string `json:"collection"`
	IsPrincipal   bool   `json:"isPrincipal"`
	IsInForce     bool   `json:"isInForce"`
	Status        string `json:"status"`
	Year          int    `json:"year"`
	Number        int    `json:"number"`
	SeriesType    string `json:"seriesType"`
	StatusHistory []struct {
		Status string `json:"status"`
		Start  string `json:"start"`
	} `json:"statusHistory"`
}

func auSummary(t auTitle) map[string]any {
	return map[string]any{"title_id": t.ID, "name": t.Name, "collection": t.Collection, "status": t.Status,
		"in_force": t.IsInForce, "principal": t.IsPrincipal, "making_date": dateOnly(t.MakingDate), "year": t.Year,
		"number": t.Number, "series_type": t.SeriesType, "register_url": "https://www.legislation.gov.au/" + t.ID + "/latest/text"}
}

func dateOnly(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

func auEnv(kind, official, citation string, data any) *envelope.Envelope {
	return &envelope.Envelope{Country: "AU", Authority: "Office of Parliamentary Counsel — Federal Register of Legislation", Kind: kind,
		OfficialURL: official, Language: "en", Citation: citation, RightsNotice: auRights,
		Caveats: []string{"Commonwealth legislation only; no state or territory law."}, Data: data}
}

func auGet(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	id := strings.ToUpper(strings.TrimSpace(a.Pos[0]))
	if err := match(auTitleRE, id, "title id (e.g. C2004A03712)"); err != nil {
		return nil, err
	}
	c := rt.Client("australia", auPolicy)
	res, err := c.Get(ctx, buildURL(auBase, []string{"titles", id}, nil), map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	var t auTitle
	if err := decodeJSON(res.Body, &t, "australia"); err != nil {
		return nil, err
	}
	if t.ID != id {
		return nil, parsef("australia: response id %q does not match %q", t.ID, id)
	}
	d := auSummary(t)
	d["status_history"] = t.StatusHistory
	env := auEnv("title", "https://www.legislation.gov.au/"+id+"/latest/text", t.Name+" ("+id+")", d)
	env.Version = t.Status
	env.EffectiveDate = dateOnly(t.MakingDate)
	return env, nil
}

func auSearch(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	q, err := cleanQuery(a.Pos[0])
	if err != nil {
		return nil, err
	}
	if !odataRE.MatchString(q) {
		return nil, usagef("australia search accepts letters, digits, spaces and . , ' ( ) & / - only")
	}
	limit, err := parseLimit(a, 10, 50)
	if err != nil {
		return nil, err
	}
	c := rt.Client("australia", auPolicy)
	res, err := c.Get(ctx, auSearchURL(q, limit), map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	var body struct {
		Value []auTitle `json:"value"`
	}
	if err := decodeJSON(res.Body, &body, "australia"); err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for _, t := range body.Value {
		items = append(items, auSummary(t))
	}
	return auEnv("title_search", "https://www.legislation.gov.au/", "", map[string]any{"query": q, "results": items}), nil
}

// auSearchURL renders the OData query in the form verified against the live
// API: literal $ keys and OData punctuation, with the (regex-restricted)
// term percent-encoded and single quotes doubled per OData literal rules.
func auSearchURL(q string, limit int) string {
	lit := strings.ReplaceAll(q, "'", "''")
	esc := strings.NewReplacer("+", "%20", "%27", "'").Replace(url.QueryEscape(lit))
	return auBase + "/titles?$filter=contains(name,'" + esc + "')&$top=" + itoa(limit)
}
