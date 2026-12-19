package providers

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pill-tech/pill-legal-cli/internal/cache"
	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
	"github.com/pill-tech/pill-legal-cli/internal/safeparse"
)

const (
	twURL      = "https://law.moj.gov.tw/api/Ch/Law/JSON"
	twCacheKey = "tw-chlaw.zip"
	twMaxAge   = 24 * time.Hour
)

var twPolicy = httpx.Policy{Hosts: []string{"law.moj.gov.tw"}}

const twRights = "Source: Ministry of Justice, Laws & Regulations Database of the Republic of China (Taiwan), Open Government Data License, version 1.0 (https://law.moj.gov.tw/Service/Copyright.aspx). Attribution required; excluded content is not covered."

var (
	twPcodeRE = regexp.MustCompile(`^[A-Z][0-9]{7}$`)
	twDateRE  = regexp.MustCompile(`([0-9]{4})/([0-9]{1,2})/([0-9]{1,2})`)
)

func taiwanCommands() []Command {
	return []Command{
		{Group: "taiwan", Name: "search", Usage: "taiwan search <law name words> [--limit N]", MinArgs: 1, MaxArgs: 1, Flags: []string{"limit"}, Run: twSearch},
		{Group: "taiwan", Name: "get", Usage: "taiwan get <law-name-or-pcode>", MinArgs: 1, MaxArgs: 1, Run: twGet},
	}
}

type twLaw struct {
	LawLevel         string `json:"LawLevel"`
	LawName          string `json:"LawName"`
	LawURL           string `json:"LawURL"`
	LawCategory      string `json:"LawCategory"`
	LawModifiedDate  string `json:"LawModifiedDate"`
	LawEffectiveDate string `json:"LawEffectiveDate"`
	LawEffectiveNote string `json:"LawEffectiveNote"`
	LawAbandonNote   string `json:"LawAbandonNote"`
	LawHasEngVersion string `json:"LawHasEngVersion"`
	EngLawName       string `json:"EngLawName"`
	LawHistories     string `json:"LawHistories"`
	LawForeword      string `json:"LawForeword"`
	LawArticles      []struct {
		ArticleType    string `json:"ArticleType"`
		ArticleNo      string `json:"ArticleNo"`
		ArticleContent string `json:"ArticleContent"`
	} `json:"LawArticles"`
}

type twDB struct {
	UpdateDate string  `json:"UpdateDate"`
	Laws       []twLaw `json:"Laws"`
}

func (l twLaw) pcode() string {
	u, err := url.Parse(l.LawURL)
	if err != nil {
		return ""
	}
	return u.Query().Get("pcode")
}

// twDateKey normalizes "2026/12/11 上午 12:00:00" to "20261211".
func twDateKey(s string) string {
	m := twDateRE.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	pad := func(x string) string {
		if len(x) == 1 {
			return "0" + x
		}
		return x
	}
	return m[1] + pad(m[2]) + pad(m[3])
}

func parseTW(zipData []byte) (*twDB, error) {
	z, err := safeparse.OpenZip(zipData)
	if err != nil {
		return nil, parsef("taiwan: %v", err)
	}
	b, err := z.Read("ChLaw.json")
	if err != nil {
		return nil, parsef("taiwan: %v", err)
	}
	var db twDB
	if err := decodeJSON(b, &db, "taiwan ChLaw.json"); err != nil {
		return nil, err
	}
	if len(db.Laws) == 0 || twDateKey(db.UpdateDate) == "" {
		return nil, parsef("taiwan: ChLaw.json missing Laws or UpdateDate")
	}
	return &db, nil
}

// twLoad returns the law database, replacing the cached copy only when the
// downloaded UpdateDate is not older than the cached one.
func twLoad(ctx context.Context, rt *Runtime) (*twDB, []string, error) {
	store, err := rt.Cache()
	if err != nil {
		return nil, nil, err
	}
	var caveats []string
	cached, meta, cerr := store.Get(twCacheKey)
	if cerr == nil && meta.Age() < twMaxAge {
		db, err := parseTW(cached)
		if err == nil {
			return db, caveats, nil
		}
	}
	hdr := map[string]string{}
	if cerr == nil {
		if meta.ETag != "" {
			hdr["If-None-Match"] = meta.ETag
		}
		if meta.LastModified != "" {
			hdr["If-Modified-Since"] = meta.LastModified
		}
	}
	c := rt.Client("taiwan", twPolicy)
	res, err := c.Get(ctx, twURL, hdr)
	if err != nil {
		return nil, nil, err
	}
	if res.Status == 304 && cerr == nil {
		_ = store.Touch(twCacheKey, meta)
		db, err := parseTW(cached)
		return db, caveats, err
	}
	db, err := parseTW(res.Body)
	if err != nil {
		return nil, nil, err
	}
	if cerr == nil && meta.Edition != "" && twDateKey(db.UpdateDate) < meta.Edition {
		caveats = append(caveats, "Downloaded database is older than the cached copy; kept the cached edition "+meta.Edition+".")
		old, perr := parseTW(cached)
		if perr == nil {
			_ = store.Touch(twCacheKey, meta)
			return old, caveats, nil
		}
	}
	_ = store.Put(twCacheKey, res.Body, cache.Meta{URL: twURL, ETag: res.Header.Get("ETag"), LastModified: res.Header.Get("Last-Modified"), Edition: twDateKey(db.UpdateDate)})
	return db, caveats, nil
}

func twEnv(kind, official, citation string, db *twDB, caveats []string, data any) *envelope.Envelope {
	return &envelope.Envelope{Country: "TW", Authority: "Ministry of Justice — Laws & Regulations Database", Kind: kind,
		OfficialURL: official, Language: "zh-Hant", Citation: citation, Version: "UpdateDate:" + twDateKey(db.UpdateDate),
		RightsNotice: twRights, Caveats: append([]string{"Central government legislation only; English names are reference translations."}, caveats...), Data: data}
}

func twSearch(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	q, err := cleanQuery(a.Pos[0])
	if err != nil {
		return nil, err
	}
	limit, err := parseLimit(a, 10, 100)
	if err != nil {
		return nil, err
	}
	db, cav, err := twLoad(ctx, rt)
	if err != nil {
		return nil, err
	}
	lq := strings.ToLower(q)
	items := []map[string]string{}
	for _, l := range db.Laws {
		if strings.Contains(l.LawName, q) || strings.Contains(strings.ToLower(l.EngLawName), lq) {
			items = append(items, map[string]string{"pcode": l.pcode(), "name": l.LawName, "english_name": l.EngLawName,
				"level": l.LawLevel, "category": l.LawCategory, "modified_date": l.LawModifiedDate, "url": l.LawURL, "abandoned": l.LawAbandonNote})
			if len(items) >= limit {
				break
			}
		}
	}
	return twEnv("statute_search", "https://law.moj.gov.tw/", "", db, cav, map[string]any{"query": q, "results": items}), nil
}

func twGet(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	key, err := cleanQuery(a.Pos[0])
	if err != nil {
		return nil, err
	}
	db, cav, err := twLoad(ctx, rt)
	if err != nil {
		return nil, err
	}
	isCode := twPcodeRE.MatchString(key)
	for _, l := range db.Laws {
		if (isCode && l.pcode() == key) || (!isCode && l.LawName == key) {
			env := twEnv("statute", l.LawURL, l.LawName, db, cav, nil)
			env.EffectiveDate = l.LawEffectiveDate
			arts := []map[string]string{}
			total := 0
			for _, ar := range l.LawArticles {
				total += utf8.RuneCountInString(ar.ArticleContent)
				if total > textLimit {
					env.Caveats = append(env.Caveats, "Articles truncated at the output text limit.")
					break
				}
				arts = append(arts, map[string]string{"type": ar.ArticleType, "number": strings.TrimSpace(ar.ArticleNo), "text": safeparse.Collapse(ar.ArticleContent)})
			}
			env.Data = map[string]any{"pcode": l.pcode(), "name": l.LawName, "english_name": l.EngLawName, "level": l.LawLevel,
				"category": l.LawCategory, "modified_date": l.LawModifiedDate, "effective_date": l.LawEffectiveDate,
				"effective_note": l.LawEffectiveNote, "abandon_note": l.LawAbandonNote, "histories": l.LawHistories,
				"foreword": l.LawForeword, "article_count": len(l.LawArticles), "articles": arts}
			if l.LawAbandonNote != "" {
				env.Caveats = append(env.Caveats, "This law is marked abandoned/repealed: "+l.LawAbandonNote)
			}
			return env, nil
		}
	}
	return nil, notFoundf("taiwan: no law named or coded %q (try: pill-legal taiwan search)", key)
}
