package providers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pill-tech/pill-legal-cli/internal/cache"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
)

func isUsage(err error) bool {
	var u *UsageError
	return errors.As(err, &u)
}

func TestValidLEI(t *testing.T) {
	for _, l := range []string{"529900T8BM49AURSDO55", "5493001KJTIIGC8Y1R12"} {
		if !ValidLEI(l) {
			t.Errorf("%s should be valid", l)
		}
	}
	for _, l := range []string{"529900T8BM49AURSDO56", "529900T8BM49AURSDO5", "529900t8bm49aursdo55", "../../../etc/passwd0"} {
		if ValidLEI(l) {
			t.Errorf("%s should be invalid", l)
		}
	}
}

func TestGLEIF(t *testing.T) {
	f := newFakeNet(t)
	f.file("api.gleif.org/api/v1/lei-records/529900T8BM49AURSDO55", "gleif_lookup.body", "application/vnd.api+json")
	f.file("api.gleif.org/api/v1/lei-records", "gleif_search.body", "application/vnd.api+json")
	rt := f.runtime()
	env, err := run(t, rt, "gleif", "lookup", "529900t8bm49aursdo55")
	if err != nil {
		t.Fatal(err)
	}
	d := dataMap(t, env)
	if d["legal_name"] != "Ubisecure Oy" || d["registration_status"] != "ISSUED" || env.Version != "golden-copy:2026-12-19T00:00:00Z" {
		t.Fatalf("lookup %+v %s", d, env.Version)
	}
	if _, err := run(t, rt, "gleif", "search", "ubisecure", "--country", "FI", "--limit", "2"); err != nil {
		t.Fatal(err)
	}
	last := f.reqs()[len(f.reqs())-1]
	q, _ := url.ParseQuery(last.Query)
	if q.Get("filter[fulltext]") != "ubisecure" || q.Get("filter[entity.legalAddress.country]") != "FI" || q.Get("page[size]") != "2" {
		t.Fatalf("query %v", q)
	}
	if _, err := run(t, rt, "gleif", "search", "x", "--country", "Finland"); !isUsage(err) {
		t.Fatalf("bad country accepted: %v", err)
	}
	if _, err := run(t, rt, "gleif", "lookup", "529900T8BM49AURSDO56"); !isUsage(err) {
		t.Fatal("bad checksum accepted")
	}
}

func TestEurLexInjectionRejected(t *testing.T) {
	rt := newFakeNet(t).runtime()
	for _, c := range []string{`32016R0679") } SELECT * WHERE { ?s ?p ?o`, "32016R0679;", "DROP", "3201R0679"} {
		if _, err := run(t, rt, "eur-lex", "celex", c); !isUsage(err) {
			t.Errorf("celex %q accepted: %v", c, err)
		}
	}
	for _, q := range []string{`data" } ?s ?p ?o {`, `a\b`, "x", "SELECT * WHERE {?s ?p ?o}"} {
		if _, err := run(t, rt, "eur-lex", "search", q); !isUsage(err) {
			t.Errorf("search %q accepted: %v", q, err)
		}
	}
	if _, err := run(t, rt, "eur-lex", "celex", "32016R0679", "--lang", "XXX"); !isUsage(err) {
		t.Error("bad lang accepted")
	}
}

func TestEurLexLanguageMap(t *testing.T) {
	want := map[string]string{"BUL": "bg", "CES": "cs", "DAN": "da", "DEU": "de", "ELL": "el", "ENG": "en", "EST": "et", "FIN": "fi",
		"FRA": "fr", "GLE": "ga", "HRV": "hr", "HUN": "hu", "ITA": "it", "LAV": "lv", "LIT": "lt", "MLT": "mt",
		"NLD": "nl", "POL": "pl", "POR": "pt", "RON": "ro", "SLK": "sk", "SLV": "sl", "SPA": "es", "SWE": "sv"}
	if len(euLangs) != 24 {
		t.Fatalf("%d languages", len(euLangs))
	}
	for iso3, iso1 := range want {
		env := eurlexEnv("eu_act", "32016R0679", iso3, nil)
		if env.Language != iso1 || !strings.Contains(env.OfficialURL, "/legal-content/"+strings.ToUpper(iso1)+"/TXT/") {
			t.Errorf("%s -> %s %s", iso3, env.Language, env.OfficialURL)
		}
	}
}

func TestSPARQLQueryShape(t *testing.T) {
	q := CelexQuery("32016R0679", "ENG")
	if !strings.Contains(q, `FILTER(str(?celex) = "32016R0679")`) || !strings.HasSuffix(q, "LIMIT 5") {
		t.Fatal(q)
	}
	s := SearchQuery(`General "Data"`, "ENG", 10)
	if !strings.Contains(s, `"general \"data\""`) || !strings.HasSuffix(s, "LIMIT 10") {
		t.Fatal(s)
	}
	if sparqlLiteral("a\\\"\n") != `"a\\\"\n"` {
		t.Fatal(sparqlLiteral("a\\\"\n"))
	}
}

func TestEurLex(t *testing.T) {
	f := newFakeNet(t)
	f.file("publications.europa.eu/webapi/rdf/sparql", "eurlex_celex2.body", "application/sparql-results+json")
	rt := f.runtime()
	env, err := run(t, rt, "eur-lex", "celex", "32016r0679")
	if err != nil {
		t.Fatal(err)
	}
	d := dataMap(t, env)
	if !strings.HasSuffix(d["cellar_uri"].(string), "3e485e15-11bd-11e6-ba9a-01aa75ed71a1") || !strings.Contains(d["title"].(string), "General Data Protection Regulation") {
		t.Fatalf("%+v", d)
	}
	q, _ := url.ParseQuery(f.reqs()[0].Query)
	if q.Get("query") != CelexQuery("32016R0679", "ENG") || f.reqs()[0].Method != http.MethodGet {
		t.Fatalf("unexpected request %+v", f.reqs()[0])
	}
}

func TestUKLegislation(t *testing.T) {
	f := newFakeNet(t)
	doc := `<?xml version="1.0" encoding="UTF-8"?><Legislation xmlns="http://www.legislation.gov.uk/namespaces/legislation" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dct="http://purl.org/dc/terms/" xmlns:ukm="http://www.legislation.gov.uk/namespaces/metadata" DocumentURI="http://www.legislation.gov.uk/ukpga/2010/15/section/1" RestrictExtent="E+W+S" RestrictStartDate="2021-12-03"><ukm:Metadata><dc:title>Equality Act 2010</dc:title><dc:modified>2026-10-30</dc:modified><dct:valid>2026-10-30</dct:valid></ukm:Metadata><Primary><Body><P1group RestrictExtent="E+W+S"><Title>Public sector duty regarding socio-economic inequalities</Title><P1><Pnumber><CommentaryRef Ref="k"/>1</Pnumber><P1para><P2><Pnumber>1</Pnumber><P2para><Text>An authority must have due regard.</Text></P2para></P2></P1para></P1></P1group></Body></Primary><Commentaries><Commentary id="k"><Para><Text>Editorial note</Text></Para></Commentary></Commentaries></Legislation>`
	f.route("www.legislation.gov.uk/ukpga/2010/15/section/1/data.xml", fixture{body: []byte(doc), ctype: "application/xml"})
	contents := `<Legislation xmlns="http://www.legislation.gov.uk/namespaces/legislation" RestrictExtent="E+W+S+N.I."><Metadata><title>Equality Act 2010</title><valid>2026-10-30</valid></Metadata><Contents><ContentsTitle>Equality Act 2010</ContentsTitle><ContentsItem ContentRef="section-1" RestrictExtent="E+W+S"><ContentsNumber>1</ContentsNumber><ContentsTitle>Public sector duty</ContentsTitle></ContentsItem></Contents></Legislation>`
	f.route("www.legislation.gov.uk/ukpga/2010/15/contents/data.xml", fixture{body: []byte(contents), ctype: "application/xml"})
	f.route("www.legislation.gov.uk/ukpga/2010/16/data.xml", fixture{status: http.StatusAccepted})
	rt := f.runtime()
	env, err := run(t, rt, "uk-leg", "get", "ukpga/2010/15", "--section", "1")
	if err != nil {
		t.Fatal(err)
	}
	d := dataMap(t, env)
	text := d["text"].(string)
	if !strings.Contains(text, "An authority must have due regard.") || strings.Contains(text, "Editorial note") {
		t.Fatalf("text %q", text)
	}
	if d["territorial_extent"] != "E+W+S" || env.Citation != "Equality Act 2010 (ukpga/2010/15 s.1)" {
		t.Fatalf("%+v %s", d, env.Citation)
	}
	env, err = run(t, rt, "uk-leg", "contents", "ukpga/2010/15")
	if err != nil || dataMap(t, env)["count"].(float64) != 1 {
		t.Fatalf("contents %v", err)
	}
	var he *httpx.Error
	if _, err := run(t, rt, "uk-leg", "get", "ukpga/2010/16"); !errors.As(err, &he) || he.Status != 202 {
		t.Fatalf("empty 202 should fail closed: %v", err)
	}
	for _, bad := range []string{"ukpga/2010", "evil/2010/15", "ukpga/2010/15/../../x", "https://www.legislation.gov.uk/ukpga/2010/15"} {
		if _, err := run(t, rt, "uk-leg", "get", bad); !isUsage(err) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCanada(t *testing.T) {
	f := newFakeNet(t)
	sha := strings.Repeat("ab", 20)
	f.route("api.github.com/repos/justicecanada/laws-lois-xml/commits", fixture{ctype: "application/json",
		body: []byte(`[{"sha":"` + sha + `","commit":{"committer":{"date":"2026-12-11T15:53:51Z"}}}]`)})
	statute := "\ufeff" + `<?xml version="1.0" encoding="utf-8"?><Statute lims:pit-date="2026-07-18" in-force="yes" xmlns:lims="http://justice.gc.ca/lims"><Identification><LongTitle>An Act respecting the Criminal Law</LongTitle><ShortTitle status="official">Criminal Code</ShortTitle><Chapter><ConsolidatedNumber official="yes">C-46</ConsolidatedNumber></Chapter></Identification><Body><Section lims:inforce-start-date="2003-01-01"><MarginalNote>Short title</MarginalNote><Label>1</Label><Text>This Act may be cited as the <XRefExternal>Criminal Code</XRefExternal>.</Text><HistoricalNote>R.S., c. C-34, s. 1.</HistoricalNote></Section><Section><MarginalNote>Definitions</MarginalNote><Label>2</Label><Subsection><Label>(1)</Label><Text>In this Act,</Text><Paragraph><Label>(a)</Label><Text>first thing, and</Text><Subparagraph><Label>(i)</Label><Text>a detail;</Text></Subparagraph></Paragraph><Paragraph><Label>(b)</Label><Text>second thing.</Text></Paragraph></Subsection></Section></Body></Statute>`
	f.route("raw.githubusercontent.com/justicecanada/laws-lois-xml/"+sha+"/eng/acts/C-46.xml", fixture{body: []byte(statute)})
	rt := f.runtime()
	env, err := run(t, rt, "canada", "get", "c-46", "--section", "1")
	if err != nil {
		t.Fatal(err)
	}
	d := dataMap(t, env)
	if d["source_commit"] != sha || d["pit_date"] != "2026-07-18" || d["text"] != "This Act may be cited as the Criminal Code." {
		t.Fatalf("%+v", d)
	}
	if !strings.Contains(env.Version, sha) {
		t.Fatal(env.Version)
	}
	env, err = run(t, rt, "canada", "get", "C-46", "--section", "2", "--revision", sha)
	if err != nil {
		t.Fatal(err)
	}
	if got := dataMap(t, env)["text"]; got != "(1) In this Act,\n(a) first thing, and\n(i) a detail;\n(b) second thing." {
		t.Fatalf("enumerators not preserved: %q", got)
	}
	q, _ := url.ParseQuery(f.reqs()[0].Query)
	if q.Get("path") != "eng/acts/C-46.xml" {
		t.Fatal(q)
	}
	if _, err := run(t, rt, "canada", "get", "C-46", "--revision", "main"); !isUsage(err) {
		t.Fatal("non-sha revision accepted")
	}
}

func TestAustralia(t *testing.T) {
	f := newFakeNet(t)
	f.file("api.prod.legislation.gov.au/v1/titles/C2004A03712", "au_title.body", "application/json")
	f.file("api.prod.legislation.gov.au/v1/titles", "au_search.body", "application/json")
	rt := f.runtime()
	env, err := run(t, rt, "australia", "get", "C2004A03712")
	if err != nil || dataMap(t, env)["name"] != "Privacy Act 1988" || env.Version != "InForce" {
		t.Fatalf("%v %+v", err, env)
	}
	if _, err := run(t, rt, "australia", "search", "O'Privacy"); err != nil {
		t.Fatal(err)
	}
	q, _ := url.ParseQuery(f.reqs()[1].Query)
	if q.Get("$filter") != "contains(name,'O''Privacy')" || q.Get("$top") != "10" {
		t.Fatalf("odata literal not escaped: %q", q.Get("$filter"))
	}
	if got := auSearchURL("Privacy Act & x", 3); got != "https://api.prod.legislation.gov.au/v1/titles?$filter=contains(name,'Privacy%20Act%20%26%20x')&$top=3" {
		t.Fatalf("search url %s", got)
	}
	if _, err := run(t, rt, "australia", "search", "x;$top=1000"); !isUsage(err) {
		t.Fatal("odata injection accepted")
	}
}

func TestJapan(t *testing.T) {
	f := newFakeNet(t)
	f.file("laws.e-gov.go.jp/api/2/law_data/345AC0000000048", "jp_elm.body", "application/json")
	f.file("laws.e-gov.go.jp/api/2/laws", "jp_search.body", "application/json")
	rt := f.runtime()
	env, err := run(t, rt, "japan", "get", "345AC0000000048", "--elm", "Article_13")
	if err != nil {
		t.Fatal(err)
	}
	d := dataMap(t, env)
	if d["title"] != "著作権法" || !strings.Contains(d["text"].(string), "第十三条") {
		t.Fatalf("%+v", d)
	}
	if env.Language != "ja" {
		t.Fatal(env.Language)
	}
	if _, err := run(t, rt, "japan", "search", "著作権"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, rt, "japan", "get", "345AC0000000048", "--elm", "../x"); !isUsage(err) {
		t.Fatal("bad elm accepted")
	}
}

func TestKoreaHandshakeAndAllowlist(t *testing.T) {
	f := newFakeNet(t)
	var methods []string
	initBody, _ := readTestdata("kr_init.body")
	searchBody, _ := readTestdata("kr_search.body")
	f.routes["www.law.go.kr/lawmcp"] = func(r *http.Request, body []byte) fixture {
		var msg struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		json.Unmarshal(body, &msg)
		methods = append(methods, msg.Method+":"+msg.Params.Name)
		switch msg.Method {
		case "initialize":
			return fixture{body: initBody, ctype: "application/json", headers: map[string]string{"Mcp-Session-Id": "abc123"}}
		case "notifications/initialized":
			if r.Header.Get("Mcp-Session-Id") != "abc123" {
				return fixture{status: 400}
			}
			return fixture{status: http.StatusAccepted}
		case "tools/call":
			if r.Header.Get("Mcp-Session-Id") != "abc123" {
				return fixture{status: 400}
			}
			// Exercise the SSE response path.
			sse := "event: message\ndata: " + strings.ReplaceAll(string(searchBody), `"id": 3`, `"id": 2`) + "\n\n"
			return fixture{body: []byte(sse), ctype: "text/event-stream"}
		}
		return fixture{status: 400}
	}
	rt := f.runtime()
	env, err := run(t, rt, "korea", "search", "대한민국헌법")
	if err != nil {
		t.Fatal(err)
	}
	res := dataMap(t, env)["results"].([]any)
	if len(res) != 1 || res[0].(map[string]any)["mst"] != "61603" {
		t.Fatalf("%+v", res)
	}
	want := []string{"initialize:", "notifications/initialized:", "tools/call:search_law_name"}
	if strings.Join(methods, ",") != strings.Join(want, ",") {
		t.Fatalf("handshake order %v", methods)
	}
	for _, r := range f.reqs() {
		if r.Method != http.MethodPost || r.Path != "/lawmcp" {
			t.Fatalf("unexpected request %+v", r)
		}
	}
	s, err := koreaConnect(t.Context(), rt)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"search_precedent", "get_law_info", "tools/list", ""} {
		if _, err := s.callTool(t.Context(), tool, nil); !isUsage(err) {
			t.Errorf("tool %q not refused: %v", tool, err)
		}
	}
	if _, err := run(t, rt, "korea", "article", "61603; rm -rf /"); !isUsage(err) {
		t.Fatal("bad mst accepted")
	}
	if _, err := run(t, rt, "korea", "article", "61603", "--jo", "0"); !isUsage(err) {
		t.Fatal("bad jo accepted")
	}
}

func TestKoreaGETNeverPOSTsElsewhere(t *testing.T) {
	c := httpx.New(koreaPolicy, httpx.Options{})
	if _, err := c.Post(t.Context(), "https://www.law.go.kr/other", nil, nil); err == nil {
		t.Fatal("POST to non-MCP path allowed")
	}
}

func TestUruguayLatin1(t *testing.T) {
	f := newFakeNet(t)
	f.file("www.impo.com.uy/bases/leyes/18331-2008/1", "uy_art.body", "application/json; charset=ISO-8859-1")
	rt := f.runtime()
	env, err := run(t, rt, "uruguay", "article", "18.331", "2008", "1")
	if err != nil {
		t.Fatal(err)
	}
	d := dataMap(t, env)
	if d["law_number"] != "18331" || d["article_name"] != "Artículo 1" || !strings.Contains(d["text"].(string), "protección de datos") {
		t.Fatalf("%+v", d)
	}
	if strings.Contains(d["references"].(string), "<a") {
		t.Fatal("html not stripped")
	}
	if _, err := run(t, rt, "uruguay", "article", "18331", "2008", "../../x"); !isUsage(err) {
		t.Fatal("bad article accepted")
	}
}

func TestTaiwanZipAndUpdateDate(t *testing.T) {
	f := newFakeNet(t)
	mk := func(update, name string) []byte {
		js := `{"UpdateDate":"` + update + `","Laws":[{"LawLevel":"憲法","LawName":"` + name + `","LawURL":"https://law.moj.gov.tw/LawClass/LawAll.aspx?pcode=A0000001","EngLawName":"Constitution of the Republic of China (Taiwan)","LawArticles":[{"ArticleType":"A","ArticleNo":"第 1 條","ArticleContent":"中華民國基於三民主義，為民有民治民享之民主共和國。"}]}]}`
		return mkZip(t, map[string][]byte{"ChLaw.json": append([]byte("\ufeff"), js...), "manifest.csv": []byte("x")})
	}
	f.route("law.moj.gov.tw/api/Ch/Law/JSON", fixture{body: mk("2026/12/11 上午 12:00:00", "中華民國憲法"), ctype: "application/octet-stream"})
	rt := f.runtime()
	env, err := run(t, rt, "taiwan", "get", "A0000001")
	if err != nil {
		t.Fatal(err)
	}
	if env.Version != "UpdateDate:20261211" || dataMap(t, env)["name"] != "中華民國憲法" {
		t.Fatalf("%+v", env)
	}
	env, err = run(t, rt, "taiwan", "search", "constitution")
	if err != nil || len(dataMap(t, env)["results"].([]any)) != 1 {
		t.Fatalf("search %v", err)
	}
	if n := len(f.reqs()); n != 1 {
		t.Fatalf("expected cached second call, got %d requests", n)
	}
	// An older download must not replace the cached edition.
	store, _ := rt.Cache()
	_, meta, err := store.Get(twCacheKey)
	if err != nil || meta.Edition != "20261211" {
		t.Fatalf("cache meta %v %+v", err, meta)
	}
	meta.FetchedAt = "2000-01-01T00:00:00Z"
	mb, _ := json.Marshal(meta)
	if err := cache.WriteAtomic(filepath.Join(store.Root(), twCacheKey+".meta.json"), mb); err != nil {
		t.Fatal(err)
	}
	f.route("law.moj.gov.tw/api/Ch/Law/JSON", fixture{body: mk("2025/01/01 上午 12:00:00", "OLD")})
	env, err = run(t, rt, "taiwan", "get", "中華民國憲法")
	if err != nil {
		t.Fatal(err)
	}
	if env.Version != "UpdateDate:20261211" {
		t.Fatalf("older edition replaced cache: %s", env.Version)
	}
}

func TestWBL(t *testing.T) {
	f := newFakeNet(t)
	ss := `<sst><si><t>Economy</t></si><si><t>Economy Code</t></si><si><t>Region</t></si><si><t>Income Group</t></si><si><t>Report Year</t></si><si><t>WBL Index Score</t></si><si><t>Kenya</t></si><si><t>KEN</t></si><si><t>Sub-Saharan Africa</t></si><si><t>Lower middle income</t></si><si><t>Legal basis</t></si></sst>`
	row := func(r string, cells ...string) string {
		return `<row r="` + r + `">` + strings.Join(cells, "") + `</row>`
	}
	s := func(ref, idx string) string { return `<c r="` + ref + `" t="s"><v>` + idx + `</v></c>` }
	n := func(ref, v string) string { return `<c r="` + ref + `"><v>` + v + `</v></c>` }
	sheet := `<worksheet><sheetData>` + row("1", `<c r="A1" t="inlineStr"><is><t>Title</t></is></c>`) +
		row("3", s("A3", "0"), s("B3", "1"), s("C3", "2"), s("D3", "3"), s("E3", "4"), s("F3", "5"), s("G3", "10")) +
		row("4", s("A4", "6"), s("B4", "7"), s("C4", "8"), s("D4", "9"), n("E4", "2026"), n("F4", "81.25"), `<c r="G4" t="str"><f>A1</f><v>Art. 5</v></c>`) +
		row("5", s("A5", "6"), s("B5", "7"), s("C5", "8"), s("D5", "9"), n("E5", "2024"), n("F5", "70"), `<c r="G5" t="str"><v>old</v></c>`) + `</sheetData></worksheet>`
	files := map[string][]byte{
		"xl/workbook.xml":            []byte(`<workbook xmlns:r="r"><sheets><sheet name="About" sheetId="1" r:id="rId1"/><sheet name="WBL Economy Scores" sheetId="2" r:id="rId2"/><sheet name="1. Safety" sheetId="3" r:id="rId3"/></sheets></workbook>`),
		"xl/_rels/workbook.xml.rels": []byte(`<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Target="worksheets/sheet2.xml"/><Relationship Id="rId3" Target="worksheets/sheet3.xml"/></Relationships>`),
		"xl/sharedStrings.xml":       []byte(ss),
		"xl/worksheets/sheet1.xml":   []byte(`<worksheet><sheetData/></worksheet>`),
		"xl/worksheets/sheet2.xml":   []byte(sheet),
		"xl/worksheets/sheet3.xml":   []byte(sheet),
	}
	f.route("wbl.worldbank.org/content/dam/sites/wbl/documents/2026/WBL26_FINAL_ALL.xlsx", fixture{body: mkZip(t, files), headers: map[string]string{"ETag": `"v1"`}})
	rt := f.runtime()
	env, err := run(t, rt, "wbl", "score", "ken")
	if err != nil {
		t.Fatal(err)
	}
	d := dataMap(t, env)
	if d["economy"] != "Kenya" || d["code"] != "KEN" || env.Version != "WBL 2026 edition" {
		t.Fatalf("%+v", d)
	}
	fields := d["fields"].([]any)
	if fields[5].(map[string]any)["value"] != "81.25" || fields[6].(map[string]any)["value"] != "Art. 5" {
		t.Fatalf("fields %+v", fields)
	}
	if !strings.Contains(env.Caveats[0], "not statutory text") {
		t.Fatal("missing comparative-indicator caveat")
	}
	if _, err := run(t, rt, "wbl", "score", "Kenya", "--topic", "safety"); err != nil {
		t.Fatal(err)
	}
	env, err = run(t, rt, "wbl", "economies")
	if err != nil || dataMap(t, env)["count"].(float64) != 1 {
		t.Fatalf("economies must list only the latest edition: %v %+v", err, env)
	}
	if n := len(f.reqs()); n != 1 {
		t.Fatalf("workbook should be fetched once and cached, got %d", n)
	}
	if _, err := run(t, rt, "wbl", "score", "Atlantis"); err == nil {
		t.Fatal("unknown economy accepted")
	}
	if _, err := run(t, rt, "wbl", "score", "Kenya", "--topic", "taxes"); !isUsage(err) {
		t.Fatal("unknown topic accepted")
	}
}

func readTestdata(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join("testdata", name))
}
