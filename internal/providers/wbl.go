package providers

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/pill-tech/pill-legal-cli/internal/cache"
	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
	"github.com/pill-tech/pill-legal-cli/internal/safeparse"
)

const (
	wblEdition  = "2026"
	wblURL      = "https://wbl.worldbank.org/content/dam/sites/wbl/documents/2026/WBL26_FINAL_ALL.xlsx"
	wblPage     = "https://wbl.worldbank.org/en/wbl-data"
	wblCacheKey = "wbl-2026.xlsx"
	wblMaxAge   = 7 * 24 * time.Hour
	wblScores   = "WBL Economy Scores"
)

var wblPolicy = httpx.Policy{Hosts: []string{"wbl.worldbank.org"}}

const wblRights = "Women, Business and the Law 2026 © World Bank, CC BY 4.0 (https://datacatalog.worldbank.org/public-licenses). Cite the World Bank as source; third-party content may carry other terms."

// wblTopics maps --topic values to worksheet names.
var wblTopics = map[string]string{
	"safety": "1. Safety", "mobility": "2. Mobility", "work": "3. Work", "pay": "4. Pay",
	"marriage": "5. Marriage", "parenthood": "6. Parenthood", "childcare": "7. Childcare",
	"entrepreneurship": "8. Entrepreneurship", "assets": "9. Assets", "pension": "10. Pension",
}

var economyRE = regexp.MustCompile(`^[\p{L}\p{N} .,'’()&-]{2,80}$`)

func wblCommands() []Command {
	return []Command{
		{Group: "wbl", Name: "economies", Usage: "wbl economies", MinArgs: 0, MaxArgs: 0, Run: wblEconomies},
		{Group: "wbl", Name: "score", Usage: "wbl score <economy-name-or-ISO3> [--topic safety|mobility|work|pay|marriage|parenthood|childcare|entrepreneurship|assets|pension]",
			MinArgs: 1, MaxArgs: 1, Flags: []string{"topic"}, Run: wblScore},
	}
}

func wblEnvelope(kind string, data any) *envelope.Envelope {
	return &envelope.Envelope{
		Country:      "WORLD",
		Authority:    "World Bank — Women, Business and the Law",
		Kind:         kind,
		OfficialURL:  wblPage,
		Language:     "en",
		Citation:     "World Bank. 2026. Women, Business and the Law 2026. Washington, DC: World Bank.",
		Version:      "WBL " + wblEdition + " edition",
		RightsNotice: wblRights,
		Caveats: []string{
			"WBL scores are comparative indicators of laws and their implementation, not statutory text or citations; verify against the economy's official legal sources.",
		},
		Data: data,
	}
}

// fetchCached returns a bulk download from cache, revalidating with
// ETag/Last-Modified once maxAge has passed.
func fetchCached(ctx context.Context, rt *Runtime, c *httpx.Client, key, rawURL string, maxAge time.Duration) ([]byte, *cache.Meta, error) {
	store, err := rt.Cache()
	if err != nil {
		return nil, nil, err
	}
	data, meta, cerr := store.Get(key)
	if cerr == nil && meta.URL == rawURL && meta.Age() < maxAge {
		return data, meta, nil
	}
	hdr := map[string]string{}
	if cerr == nil && meta.URL == rawURL {
		if meta.ETag != "" {
			hdr["If-None-Match"] = meta.ETag
		}
		if meta.LastModified != "" {
			hdr["If-Modified-Since"] = meta.LastModified
		}
	}
	res, err := c.Get(ctx, rawURL, hdr)
	if err != nil {
		return nil, nil, err
	}
	if res.Status == 304 && cerr == nil {
		_ = store.Touch(key, meta)
		return data, meta, nil
	}
	if res.Status == 304 {
		return nil, nil, parsef("unexpected 304 without a cached copy")
	}
	m := cache.Meta{URL: rawURL, ETag: res.Header.Get("ETag"), LastModified: res.Header.Get("Last-Modified")}
	if err := store.Put(key, res.Body, m); err != nil {
		return nil, nil, err
	}
	_, nm, err := store.Get(key)
	if err != nil {
		return nil, nil, err
	}
	return res.Body, nm, nil
}

func wblWorkbook(ctx context.Context, rt *Runtime) (*safeparse.XLSX, *cache.Meta, error) {
	c := rt.Client("wbl", wblPolicy)
	data, meta, err := fetchCached(ctx, rt, c, wblCacheKey, wblURL, wblMaxAge)
	if err != nil {
		return nil, nil, err
	}
	x, err := safeparse.OpenXLSX(data)
	if err != nil {
		return nil, nil, parsef("wbl workbook: %v", err)
	}
	return x, meta, nil
}

type wblTable struct {
	header []string
	rows   [][]string
	year   string
}

// wblSheet finds the header row (first cell "Economy") and the data rows.
func wblSheet(x *safeparse.XLSX, name string) (*wblTable, error) {
	sh, err := x.Sheet(name)
	if err != nil {
		return nil, parsef("wbl: %v", err)
	}
	for i, r := range sh.Rows {
		if len(r) > 2 && strings.TrimSpace(r[0]) == "Economy" && strings.Contains(strings.Join(r, "|"), "Code") {
			t := &wblTable{header: r}
			for _, d := range sh.Rows[i+1:] {
				if len(d) > 0 && strings.TrimSpace(d[0]) != "" {
					t.rows = append(t.rows, d)
				}
			}
			t.latestEdition()
			if len(t.rows) == 0 {
				return nil, parsef("wbl: sheet %q has no economies", name)
			}
			return t, nil
		}
	}
	return nil, parsef("wbl: no header row in sheet %q", name)
}

// latestEdition keeps only rows from the newest Report Year: the workbook
// carries several editions' scores for each economy.
func (t *wblTable) latestEdition() {
	ry := t.col("Report Year")
	if ry < 0 {
		return
	}
	max := ""
	for _, r := range t.rows {
		if y := cell(r, ry); len(y) == 4 && y > max {
			max = y
		}
	}
	if max == "" {
		return
	}
	var keep [][]string
	for _, r := range t.rows {
		if cell(r, ry) == max {
			keep = append(keep, r)
		}
	}
	t.rows = keep
	t.year = max
}

func (t *wblTable) col(name string) int {
	for i, h := range t.header {
		if strings.EqualFold(strings.TrimSpace(h), name) {
			return i
		}
	}
	return -1
}

func cell(r []string, i int) string {
	if i < 0 || i >= len(r) {
		return ""
	}
	return strings.TrimSpace(r[i])
}

func wblEconomies(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	x, meta, err := wblWorkbook(ctx, rt)
	if err != nil {
		return nil, err
	}
	t, err := wblSheet(x, wblScores)
	if err != nil {
		return nil, err
	}
	ci, rg, ig := t.col("Economy Code"), t.col("Region"), t.col("Income Group")
	out := []map[string]string{}
	for _, r := range t.rows {
		out = append(out, map[string]string{"economy": cell(r, 0), "code": cell(r, ci), "region": cell(r, rg), "income_group": cell(r, ig)})
	}
	env := wblEnvelope("comparative_indicator_list", map[string]any{"count": len(out), "report_year": t.year, "economies": out, "workbook_sha256": meta.SHA256})
	if t.year != "" {
		env.Version = "WBL " + t.year + " edition"
	}
	return env, nil
}

func wblScore(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	q := strings.TrimSpace(a.Pos[0])
	if !economyRE.MatchString(q) {
		return nil, usagef("invalid economy %q", q)
	}
	sheet := wblScores
	topic := strings.ToLower(a.Flag("topic", ""))
	if topic != "" {
		s, ok := wblTopics[topic]
		if !ok {
			return nil, usagef("unknown --topic %q", topic)
		}
		sheet = s
	}
	x, meta, err := wblWorkbook(ctx, rt)
	if err != nil {
		return nil, err
	}
	t, err := wblSheet(x, sheet)
	if err != nil {
		return nil, err
	}
	ci := t.col("Economy Code")
	var row []string
	for _, r := range t.rows {
		if strings.EqualFold(cell(r, 0), q) || (ci >= 0 && strings.EqualFold(cell(r, ci), q)) {
			row = r
			break
		}
	}
	if row == nil {
		return nil, notFoundf("economy %q not found in WBL %s (run: pill-legal wbl economies)", q, wblEdition)
	}
	type field struct {
		Column string `json:"column"`
		Value  string `json:"value"`
	}
	var fields []field
	for i, h := range t.header {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		fields = append(fields, field{Column: h, Value: cell(row, i)})
	}
	env := wblEnvelope("comparative_indicator", map[string]any{
		"economy": cell(row, 0), "code": cell(row, ci), "sheet": sheet, "fields": fields, "workbook_sha256": meta.SHA256,
	})
	if ry := t.col("Report Year"); ry >= 0 {
		env.Version = "WBL " + cell(row, ry) + " edition"
	}
	return env, nil
}
