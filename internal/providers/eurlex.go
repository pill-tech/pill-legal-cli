package providers

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
)

const eurlexSPARQL = "https://publications.europa.eu/webapi/rdf/sparql"

var eurlexPolicy = httpx.Policy{Hosts: []string{"publications.europa.eu"}}

const eurlexRights = "© European Union, https://eur-lex.europa.eu. Reuse authorised per the Publications Office legal notice (https://op.europa.eu/en/web/about-us/legal-notices/publications-office-of-the-european-union-copyright); only EU-owned documents are covered and item-level notices prevail. Only the Official Journal is authentic."

var (
	celexRE      = regexp.MustCompile(`^[0-9CE][0-9]{4}[A-Z]{1,2}[0-9]{4}(?:[A-Z]?\([0-9]{2}\))?$`)
	sparqlTermRE = regexp.MustCompile(`^[\p{L}\p{N} .,'’()/-]{3,120}$`)
	// euLangs maps the 24 EU official languages from the ISO 639-2/B codes
	// CELLAR uses to ISO 639-1 (EUR-Lex URLs take them upper-case).
	euLangs = map[string]string{
		"BUL": "bg", "CES": "cs", "DAN": "da", "DEU": "de", "ELL": "el", "ENG": "en", "EST": "et", "FIN": "fi",
		"FRA": "fr", "GLE": "ga", "HRV": "hr", "HUN": "hu", "ITA": "it", "LAV": "lv", "LIT": "lt", "MLT": "mt",
		"NLD": "nl", "POL": "pl", "POR": "pt", "RON": "ro", "SLK": "sk", "SLV": "sl", "SPA": "es", "SWE": "sv",
	}
)

func eurlexCommands() []Command {
	return []Command{
		{Group: "eur-lex", Name: "celex", Usage: "eur-lex celex <celex> [--lang ENG]", MinArgs: 1, MaxArgs: 1, Flags: []string{"lang"}, Run: eurlexCelex},
		{Group: "eur-lex", Name: "search", Usage: "eur-lex search <title words> [--limit N] [--lang ENG]", MinArgs: 1, MaxArgs: 1, Flags: []string{"limit", "lang"}, Run: eurlexSearch},
	}
}

// sparqlLiteral renders a validated string as a SPARQL double-quoted
// literal. Inputs are pre-restricted by regex; escaping is defence in depth.
func sparqlLiteral(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}

func eurlexLang(a Args) (string, error) {
	l := strings.ToUpper(a.Flag("lang", "ENG"))
	if _, ok := euLangs[l]; !ok {
		return "", usagef("--lang must be an EU language code such as ENG, FRA, DEU")
	}
	return l, nil
}

// CelexQuery builds the fixed lookup query (exported for tests).
func CelexQuery(celex, lang string) string {
	return `PREFIX cdm: <http://publications.europa.eu/ontology/cdm#> ` +
		`SELECT ?work ?celex ?title ?date ?force WHERE { ` +
		`?work cdm:resource_legal_id_celex ?celex . FILTER(str(?celex) = ` + sparqlLiteral(celex) + `) ` +
		`OPTIONAL { ?work cdm:work_date_document ?date } ` +
		`OPTIONAL { ?work cdm:resource_legal_in-force ?force } ` +
		`OPTIONAL { ?exp cdm:expression_belongs_to_work ?work ; cdm:expression_title ?title ; ` +
		`cdm:expression_uses_language <http://publications.europa.eu/resource/authority/language/` + lang + `> } ` +
		`} LIMIT 5`
}

// SearchQuery builds the fixed title search query (exported for tests).
func SearchQuery(term, lang string, limit int) string {
	return `PREFIX cdm: <http://publications.europa.eu/ontology/cdm#> ` +
		`SELECT DISTINCT ?work ?celex ?title WHERE { ` +
		`?exp cdm:expression_belongs_to_work ?work ; cdm:expression_title ?title ; ` +
		`cdm:expression_uses_language <http://publications.europa.eu/resource/authority/language/` + lang + `> . ` +
		`?work cdm:resource_legal_id_celex ?celex . ` +
		`FILTER(CONTAINS(LCASE(STR(?title)), ` + sparqlLiteral(strings.ToLower(term)) + `)) ` +
		`} LIMIT ` + itoa(limit)
}

type sparqlResult struct {
	Results struct {
		Bindings []map[string]struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"bindings"`
	} `json:"results"`
}

func runSPARQL(ctx context.Context, rt *Runtime, q string) (*sparqlResult, error) {
	v := url.Values{}
	v.Set("query", q)
	v.Set("format", "application/sparql-results+json")
	c := rt.Client("eur-lex", eurlexPolicy)
	res, err := c.Get(ctx, buildURL(eurlexSPARQL, nil, v), map[string]string{"Accept": "application/sparql-results+json"})
	if err != nil {
		return nil, err
	}
	var out sparqlResult
	if err := decodeJSON(res.Body, &out, "eur-lex sparql"); err != nil {
		return nil, err
	}
	return &out, nil
}

func eurlexEnv(kind, celex, lang string, data any) *envelope.Envelope {
	official := "https://eur-lex.europa.eu/"
	if celex != "" {
		official = "https://eur-lex.europa.eu/legal-content/" + strings.ToUpper(euLangs[lang]) + "/TXT/?uri=CELEX:" + url.QueryEscape(celex)
	}
	cit := ""
	if celex != "" {
		cit = "CELEX " + celex
	}
	return &envelope.Envelope{
		Country: "EU", Authority: "Publications Office of the European Union (CELLAR)", Kind: kind,
		OfficialURL: official, Language: euLangs[lang], Citation: cit, RightsNotice: eurlexRights,
		Caveats: []string{"EU law only; this does not provide the domestic law of any member state.",
			"Metadata from CELLAR; consult the Official Journal for the authentic text."},
		Data: data,
	}
}

func eurlexCelex(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	celex := strings.ToUpper(strings.TrimSpace(a.Pos[0]))
	if err := match(celexRE, celex, "CELEX number"); err != nil {
		return nil, err
	}
	lang, err := eurlexLang(a)
	if err != nil {
		return nil, err
	}
	r, err := runSPARQL(ctx, rt, CelexQuery(celex, lang))
	if err != nil {
		return nil, err
	}
	if len(r.Results.Bindings) == 0 {
		return nil, notFoundf("CELEX %s not found in CELLAR", celex)
	}
	b := r.Results.Bindings[0]
	if b["celex"].Value != celex {
		return nil, parsef("eur-lex: CELLAR returned CELEX %q for %q", b["celex"].Value, celex)
	}
	data := map[string]any{"celex": celex, "cellar_uri": b["work"].Value, "title": b["title"].Value,
		"document_date": b["date"].Value, "in_force": b["force"].Value}
	env := eurlexEnv("eu_act", celex, lang, data)
	env.EffectiveDate = b["date"].Value
	return env, nil
}

func eurlexSearch(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	term, err := cleanQuery(a.Pos[0])
	if err != nil {
		return nil, err
	}
	if !sparqlTermRE.MatchString(term) {
		return nil, usagef("eur-lex search accepts 3-120 letters, digits, spaces and . , ' ( ) / - only")
	}
	limit, err := parseLimit(a, 10, 50)
	if err != nil {
		return nil, err
	}
	lang, err := eurlexLang(a)
	if err != nil {
		return nil, err
	}
	r, err := runSPARQL(ctx, rt, SearchQuery(term, lang, limit))
	if err != nil {
		return nil, err
	}
	items := []map[string]string{}
	for _, b := range r.Results.Bindings {
		items = append(items, map[string]string{"celex": b["celex"].Value, "cellar_uri": b["work"].Value, "title": b["title"].Value})
	}
	return eurlexEnv("eu_act_search", "", lang, map[string]any{"query": term, "results": items}), nil
}
