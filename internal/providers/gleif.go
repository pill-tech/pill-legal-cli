package providers

import (
	"context"
	"math/big"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
)

const gleifBase = "https://api.gleif.org/api/v1"

var gleifPolicy = httpx.Policy{Hosts: []string{"api.gleif.org"}, MinInterval: time.Second} // 60 req/min published

const gleifRights = "LEI data © GLEIF, available under CC0 1.0 (https://www.gleif.org/en/meta/lei-data-terms-of-use). Identity/registration data only; not a legal opinion."

var (
	leiRE  = regexp.MustCompile(`^[A-Z0-9]{18}[0-9]{2}$`)
	iso2RE = regexp.MustCompile(`^[A-Z]{2}$`)
)

func gleifCommands() []Command {
	return []Command{
		{Group: "gleif", Name: "lookup", Usage: "gleif lookup <lei>", MinArgs: 1, MaxArgs: 1, Run: gleifLookup},
		{Group: "gleif", Name: "search", Usage: "gleif search <query> [--country <ISO2>] [--limit N]", MinArgs: 1, MaxArgs: 1,
			Flags: []string{"country", "limit"}, Run: gleifSearch},
	}
}

// ValidLEI checks ISO 17442 format and the ISO 7064 mod 97-10 checksum.
func ValidLEI(lei string) bool {
	if !leiRE.MatchString(lei) {
		return false
	}
	var digits strings.Builder
	for _, r := range lei {
		if r >= 'A' && r <= 'Z' {
			digits.WriteString(big.NewInt(int64(r - 'A' + 10)).String())
		} else {
			digits.WriteRune(r)
		}
	}
	n, ok := new(big.Int).SetString(digits.String(), 10)
	return ok && new(big.Int).Mod(n, big.NewInt(97)).Int64() == 1
}

type gleifRecord struct {
	ID         string `json:"id"`
	Attributes struct {
		LEI    string `json:"lei"`
		Entity struct {
			LegalName struct {
				Name     string `json:"name"`
				Language string `json:"language"`
			} `json:"legalName"`
			LegalAddress struct {
				Country string `json:"country"`
				City    string `json:"city"`
			} `json:"legalAddress"`
			Jurisdiction string `json:"jurisdiction"`
			Category     string `json:"category"`
			Status       string `json:"status"`
			LegalForm    struct {
				ID    string `json:"id"`
				Other string `json:"other"`
			} `json:"legalForm"`
			RegisteredAs string `json:"registeredAs"`
		} `json:"entity"`
		Registration struct {
			InitialRegistrationDate string `json:"initialRegistrationDate"`
			LastUpdateDate          string `json:"lastUpdateDate"`
			Status                  string `json:"status"`
			NextRenewalDate         string `json:"nextRenewalDate"`
			ManagingLou             string `json:"managingLou"`
			CorroborationLevel      string `json:"corroborationLevel"`
		} `json:"registration"`
	} `json:"attributes"`
}

type gleifMeta struct {
	GoldenCopy struct {
		PublishDate string `json:"publishDate"`
	} `json:"goldenCopy"`
	Pagination struct {
		Total int `json:"total"`
	} `json:"pagination"`
}

func gleifSummary(r gleifRecord) map[string]any {
	a := r.Attributes
	return map[string]any{
		"lei":                       a.LEI,
		"legal_name":                a.Entity.LegalName.Name,
		"legal_name_language":       a.Entity.LegalName.Language,
		"country":                   a.Entity.LegalAddress.Country,
		"city":                      a.Entity.LegalAddress.City,
		"jurisdiction":              a.Entity.Jurisdiction,
		"category":                  a.Entity.Category,
		"entity_status":             a.Entity.Status,
		"legal_form":                a.Entity.LegalForm.ID,
		"registered_as":             a.Entity.RegisteredAs,
		"registration_status":       a.Registration.Status,
		"initial_registration_date": a.Registration.InitialRegistrationDate,
		"last_update_date":          a.Registration.LastUpdateDate,
		"next_renewal_date":         a.Registration.NextRenewalDate,
		"managing_lou":              a.Registration.ManagingLou,
		"corroboration_level":       a.Registration.CorroborationLevel,
	}
}

func gleifEnvelope(kind, official, citation string, meta gleifMeta, data any) *envelope.Envelope {
	return &envelope.Envelope{
		Country:       "WORLD",
		Authority:     "Global Legal Entity Identifier Foundation (GLEIF)",
		Kind:          kind,
		OfficialURL:   official,
		Language:      "en",
		Citation:      citation,
		Version:       "golden-copy:" + meta.GoldenCopy.PublishDate,
		EffectiveDate: "",
		RightsNotice:  gleifRights,
		Caveats: []string{
			"LEI reference data identifies an entity and its registration status; it is not evidence of legal standing, licensing or sanctions status.",
			"Country codes in GLEIF include territories and do not prove entity presence in every jurisdiction.",
		},
		Data: data,
	}
}

func gleifLookup(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	lei := strings.ToUpper(strings.TrimSpace(a.Pos[0]))
	if !ValidLEI(lei) {
		return nil, usagef("invalid LEI %q (20 characters, ISO 17442 checksum)", a.Pos[0])
	}
	c := rt.Client("gleif", gleifPolicy)
	u := buildURL(gleifBase, []string{"lei-records", lei}, nil)
	res, err := c.Get(ctx, u, map[string]string{"Accept": "application/vnd.api+json"})
	if err != nil {
		return nil, err
	}
	var body struct {
		Data gleifRecord `json:"data"`
		Meta gleifMeta   `json:"meta"`
	}
	if err := decodeJSON(res.Body, &body, "gleif"); err != nil {
		return nil, err
	}
	if body.Data.Attributes.LEI != lei {
		return nil, parsef("gleif: response LEI %q does not match request", body.Data.Attributes.LEI)
	}
	env := gleifEnvelope("lei_record", "https://search.gleif.org/#/record/"+lei, "LEI "+lei, body.Meta, gleifSummary(body.Data))
	env.EffectiveDate = body.Data.Attributes.Registration.LastUpdateDate
	return env, nil
}

func gleifSearch(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	q, err := cleanQuery(a.Pos[0])
	if err != nil {
		return nil, err
	}
	limit, err := parseLimit(a, 10, 100)
	if err != nil {
		return nil, err
	}
	v := url.Values{}
	v.Set("filter[fulltext]", q)
	v.Set("page[size]", itoa(limit))
	if cc := strings.ToUpper(a.Flag("country", "")); cc != "" {
		if !iso2RE.MatchString(cc) {
			return nil, usagef("--country must be an ISO 3166-1 alpha-2 code")
		}
		v.Set("filter[entity.legalAddress.country]", cc)
	}
	c := rt.Client("gleif", gleifPolicy)
	u := buildURL(gleifBase, []string{"lei-records"}, v)
	res, err := c.Get(ctx, u, map[string]string{"Accept": "application/vnd.api+json"})
	if err != nil {
		return nil, err
	}
	var body struct {
		Data []gleifRecord `json:"data"`
		Meta gleifMeta     `json:"meta"`
	}
	if err := decodeJSON(res.Body, &body, "gleif"); err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(body.Data))
	for _, r := range body.Data {
		items = append(items, gleifSummary(r))
	}
	return gleifEnvelope("lei_search", "https://search.gleif.org/", "", body.Meta, map[string]any{
		"query": q, "total": body.Meta.Pagination.Total, "results": items,
	}), nil
}
