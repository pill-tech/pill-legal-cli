package providers

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
	"github.com/pill-tech/pill-legal-cli/internal/safeparse"
)

// euCountry describes one jurisdiction in the European national selector.
// Exactly one country is queried per call; there is no broadcast mode.
type euCountry struct {
	code      string
	name      string
	authority string
	language  string
	hosts     []string
	rights    string
	caveats   []string
	search    func(context.Context, *Runtime, *euCountry, string, int, Args) (*envelope.Envelope, error)
	get       func(context.Context, *Runtime, *euCountry, string, Args) (*envelope.Envelope, error)
	list      func(context.Context, *Runtime, *euCountry, int) (*envelope.Envelope, error)
	getUsage  string
}

var euCountries map[string]*euCountry

func init() {
	euCountries = map[string]*euCountry{
		"at": {code: "AT", name: "Austria", authority: "Bundeskanzleramt — Rechtsinformationssystem des Bundes (RIS)", language: "de",
			hosts:   []string{"data.bka.gv.at", "ogd.ris.bka.gv.at"},
			rights:  "Quelle: RIS (https://www.ris.bka.gv.at), Open Government Data, CC BY 4.0. Attribution required.",
			caveats: []string{"Consolidated federal law (BrKons); resolve the text version (Inkrafttretensdatum/Ausserkrafttretensdatum) before quoting."},
			search:  atSearch, get: atGet, getUsage: "NOR document number, e.g. NOR40198929"},
		"de": {code: "DE", name: "Germany", authority: "Bundesamt für Justiz — Gesetze im Internet", language: "de",
			hosts:   []string{"www.gesetze-im-internet.de", "www.rechtsprechung-im-internet.de"},
			rights:  "Official text of federal statutes is not copyright-protected (UrhG § 5). Editorial additions (footnotes, Stand notes) are excluded or labelled. Source: www.gesetze-im-internet.de.",
			caveats: []string{"Federal legislation only. Gesetze im Internet is not the promulgation gazette (BGBl); verify against the BGBl for legal effect."},
			search:  deSearch, get: deGet, list: deCourts, getUsage: "statute abbreviation as in its URL, e.g. gg, bgb, urhg"},
		"es": {code: "ES", name: "Spain", authority: "Agencia Estatal Boletín Oficial del Estado (BOE)", language: "es",
			hosts:   []string{"www.boe.es"},
			rights:  "Fuente: Agencia Estatal Boletín Oficial del Estado (https://www.boe.es). Reuse permitted with source credit, link, and update date (https://www.boe.es/informacion/aviso_legal/index.php#reutilizacion).",
			caveats: []string{"Consolidated texts are informational only and have no legal validity; only the BOE publication is official (texto consolidado: solo a efectos informativos)."},
			search:  esSearch, get: esGet, getUsage: "BOE identifier, e.g. BOE-A-1978-31229"},
		"se": {code: "SE", name: "Sweden", authority: "Sveriges riksdag — Riksdagens öppna data (SFS)", language: "sv",
			hosts:   []string{"data.riksdagen.se"},
			rights:  "Källa: Sveriges riksdag, Riksdagens öppna data (https://www.riksdagen.se/sv/dokument-och-lagar/riksdagens-oppna-data/). Free use with source credit.",
			caveats: []string{"Preserve the SFS number; the authentic version is published in Svensk författningssamling."},
			search:  seSearch, get: seGet, getUsage: "SFS number, e.g. 2018:218"},
		"no": {code: "NO", name: "Norway", authority: "Lovdata — public data (Norsk Lovtidend)", language: "no",
			hosts:   []string{"api.lovdata.no"},
			rights:  "Contains data under the Norwegian Licence for Open Government Data (NLOD 2.0), made available by Lovdata (https://api.lovdata.no/om-api-tjenesten/).",
			caveats: []string{"Public gazette archive inventory only; archive bodies are not downloaded or validated and no subscription endpoints are used."},
			list:    noList},
		"dk": {code: "DK", name: "Denmark", authority: "Civilstyrelsen — Retsinformation", language: "da",
			hosts:   []string{"www.retsinformation.dk"},
			rights:  "Statutes are not protected by copyright (ophavsretsloven § 9); independent contributions in documents are excluded. Source: www.retsinformation.dk.",
			caveats: []string{"Retsinformation is the official legal information system; check Status/EndDate for the version in force."},
			get:     dkGet, getUsage: "ELI year/number of an LTA document, e.g. 2023/1093"},
		"fi": {code: "FI", name: "Finland", authority: "Oikeusministeriö — Finlex avoin data", language: "fi",
			hosts:   []string{"opendata.finlex.fi"},
			rights:  "Statutes are not protected by copyright (tekijänoikeuslaki 9 §). Source: Finlex open data (https://www.finlex.fi/en/open-data). Commentary and translations are excluded.",
			caveats: []string{"Original statute as enacted (alkuperäinen); amendments are not consolidated into this text."},
			get:     fiGet, getUsage: "statute year/number, e.g. 1999/731"},
		"pl": {code: "PL", name: "Poland", authority: "Kancelaria Sejmu — ELI API (Dziennik Ustaw / Monitor Polski)", language: "pl",
			hosts:   []string{"api.sejm.gov.pl"},
			rights:  "Official normative acts are not subject to copyright (ustawa o prawie autorskim art. 4). Source: Sejm ELI API (https://api.sejm.gov.pl); the database itself is not relicensed.",
			caveats: []string{"Metadata and official text links; the authentic text is the published Journal of Laws PDF."},
			search:  plSearch, get: plGet, getUsage: "publisher/year/position, e.g. DU/1997/483"},
		"ie": {code: "IE", name: "Ireland", authority: "Office of the Attorney General — electronic Irish Statute Book; Houses of the Oireachtas", language: "en",
			hosts:   []string{"www.irishstatutebook.ie", "api.oireachtas.ie"},
			rights:  "Re-use under the PSI licence / CC BY 4.0 with stated exclusions (https://www.oireachtas.ie/en/open-data/license/). Source: eISB and Houses of the Oireachtas.",
			caveats: []string{"Distinguish bill, as-enacted and revised text: eISB acts here are as enacted; Oireachtas entries are bills."},
			get:     ieGet, list: ieBills, getUsage: "act year/number, e.g. 2024/1"},
	}
}

func euNationalCommands() []Command {
	cc := "--country at|de|es|se|no|dk|fi|pl|ie"
	return []Command{
		{Group: "eu-national", Name: "search", Usage: "eu-national search " + cc + " <query> [--limit N] (at de es se pl)", MinArgs: 1, MaxArgs: 1,
			Flags: []string{"country", "limit"}, Required: []string{"country"}, Run: euSearch},
		{Group: "eu-national", Name: "get", Usage: "eu-national get " + cc + " <id> [--section <s>] [--lang <l>] (at de es se dk fi pl ie)", MinArgs: 1, MaxArgs: 1,
			Flags: []string{"country", "section", "lang"}, Required: []string{"country"}, Run: euGet},
		{Group: "eu-national", Name: "list", Usage: "eu-national list " + cc + " [--limit N] (no: gazette inventory, ie: bills, de: court decisions)", MinArgs: 0, MaxArgs: 0,
			Flags: []string{"country", "limit"}, Required: []string{"country"}, Run: euList},
	}
}

func euLookup(a Args) (*euCountry, error) {
	v := strings.ToLower(strings.TrimSpace(a.Flag("country", "")))
	if strings.ContainsAny(v, ", ") || v == "all" || v == "*" {
		return nil, usagef("--country takes exactly one country; broadcast queries are not supported")
	}
	c, ok := euCountries[v]
	if !ok {
		return nil, usagef("--country must be one of at, de, es, se, no, dk, fi, pl, ie")
	}
	return c, nil
}

func (c *euCountry) client(rt *Runtime) *httpx.Client {
	return rt.Client("eu-national-"+strings.ToLower(c.code), httpx.Policy{Hosts: c.hosts})
}

func (c *euCountry) env(kind, official, citation string, data any) *envelope.Envelope {
	return &envelope.Envelope{Country: c.code, Authority: c.authority, Kind: kind, OfficialURL: official, Language: c.language,
		Citation: citation, RightsNotice: c.rights, Caveats: append([]string{}, c.caveats...), Data: data}
}

func euSearch(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	c, err := euLookup(a)
	if err != nil {
		return nil, err
	}
	if c.search == nil {
		return nil, usagef("search is not available for %s; use: %s", c.name, euAvailable(c))
	}
	q, err := cleanQuery(a.Pos[0])
	if err != nil {
		return nil, err
	}
	limit, err := parseLimit(a, 10, 50)
	if err != nil {
		return nil, err
	}
	return c.search(ctx, rt, c, q, limit, a)
}

func euGet(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	c, err := euLookup(a)
	if err != nil {
		return nil, err
	}
	if c.get == nil {
		return nil, usagef("get is not available for %s; use: %s", c.name, euAvailable(c))
	}
	return c.get(ctx, rt, c, strings.TrimSpace(a.Pos[0]), a)
}

func euList(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	c, err := euLookup(a)
	if err != nil {
		return nil, err
	}
	if c.list == nil {
		return nil, usagef("list is not available for %s; use: %s", c.name, euAvailable(c))
	}
	limit, err := parseLimit(a, 20, 200)
	if err != nil {
		return nil, err
	}
	return c.list(ctx, rt, c, limit)
}

func euAvailable(c *euCountry) string {
	var s []string
	if c.search != nil {
		s = append(s, "search")
	}
	if c.get != nil {
		s = append(s, "get <"+c.getUsage+">")
	}
	if c.list != nil {
		s = append(s, "list")
	}
	return strings.Join(s, ", ")
}

func getXML(ctx context.Context, cl *httpx.Client, u, what string) (*safeparse.Node, error) {
	res, err := cl.Get(ctx, u, map[string]string{"Accept": "application/xml"})
	if err != nil {
		return nil, err
	}
	root, err := safeparse.ParseXML(res.Body)
	if err != nil {
		return nil, parsef("%s: %v", what, err)
	}
	return root, nil
}

func getJSON(ctx context.Context, cl *httpx.Client, u, what string, v any) error {
	res, err := cl.Get(ctx, u, map[string]string{"Accept": "application/json"})
	if err != nil {
		return err
	}
	return decodeJSON(res.Body, v, what)
}

// oneOrMany decodes a JSON value that may be an object or an array of them.
func oneOrMany(raw json.RawMessage) []json.RawMessage {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if raw[0] == '[' {
		var out []json.RawMessage
		_ = json.Unmarshal(raw, &out)
		return out
	}
	return []json.RawMessage{raw}
}

// ---------- Austria ----------

var atNorRE = regexp.MustCompile(`^NOR[0-9]{8}$`)

func atSearch(ctx context.Context, rt *Runtime, c *euCountry, q string, limit int, _ Args) (*envelope.Envelope, error) {
	v := url.Values{}
	v.Set("Applikation", "BrKons")
	v.Set("Titel", q)
	var body struct {
		OgdSearchResult struct {
			OgdDocumentResults struct {
				Hits struct {
					Text string `json:"#text"`
				} `json:"Hits"`
				Refs json.RawMessage `json:"OgdDocumentReference"`
			} `json:"OgdDocumentResults"`
		} `json:"OgdSearchResult"`
	}
	if err := getJSON(ctx, c.client(rt), buildURL("https://data.bka.gv.at/ris/api/v2.6/Bundesrecht", nil, v), "austria", &body); err != nil {
		return nil, err
	}
	items := []map[string]string{}
	for _, raw := range oneOrMany(body.OgdSearchResult.OgdDocumentResults.Refs) {
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		md := map[string]any{}
		if d, ok := m["Data"].(map[string]any); ok {
			md, _ = d["Metadaten"].(map[string]any)
		}
		items = append(items, map[string]string{
			"id": str(md, "Technisch", "ID"), "short_title": str(md, "Bundesrecht", "Kurztitel"),
			"abbreviation": str(md, "Bundesrecht", "BrKons", "Abkuerzung"), "provision": str(md, "Bundesrecht", "BrKons", "ArtikelParagraphAnlage"),
			"law_number": str(md, "Bundesrecht", "BrKons", "Gesetzesnummer"), "in_force_from": str(md, "Bundesrecht", "BrKons", "Inkrafttretensdatum"),
			"in_force_until": str(md, "Bundesrecht", "BrKons", "Ausserkrafttretensdatum"), "eli": str(md, "Bundesrecht", "Eli"),
			"changed": str(md, "Allgemein", "Geaendert"), "url": str(md, "Allgemein", "DokumentUrl"),
		})
		if len(items) >= limit {
			break
		}
	}
	return c.env("statute_search", "https://www.ris.bka.gv.at/", "", map[string]any{"query": q, "total": body.OgdSearchResult.OgdDocumentResults.Hits.Text, "results": items}), nil
}

func atGet(ctx context.Context, rt *Runtime, c *euCountry, id string, _ Args) (*envelope.Envelope, error) {
	id = strings.ToUpper(id)
	if err := match(atNorRE, id, "RIS document number (NOR + 8 digits)"); err != nil {
		return nil, err
	}
	u := buildURL("https://ogd.ris.bka.gv.at/Dokumente/Bundesnormen", []string{id, id + ".xml"}, nil)
	root, err := getXML(ctx, c.client(rt), u, "austria")
	if err != nil {
		return nil, err
	}
	// kzinhalt/fzinhalt are the printed page header and footer.
	text := root.TextWith(safeparse.TextOptions{Skip: map[string]bool{"metadaten": true, "kzinhalt": true, "fzinhalt": true},
		Block: map[string]bool{"absatz": true, "ueberschrift": true, "abs": true, "p": true, "liste": true, "aufzaehlung": true}})
	if text == "" {
		return nil, parsef("austria: document %s has no text", id)
	}
	env := c.env("statute_provision", "https://www.ris.bka.gv.at/Dokumente/Bundesnormen/"+id+"/"+id+".html", "RIS "+id, nil)
	env.Data = map[string]any{"id": id, "text": clip(text, &env.Caveats, "text"), "source_xml": u}
	return env, nil
}

// ---------- Germany ----------

var (
	deAbbrRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,60}$`)
	deLinkRE = regexp.MustCompile(`^https?://www\.gesetze-im-internet\.de/([a-z0-9][a-z0-9_.-]{0,60})/xml\.zip$`)
)

const (
	deTOC    = "https://www.gesetze-im-internet.de/gii-toc.xml"
	deRiiTOC = "https://www.rechtsprechung-im-internet.de/rii-toc.xml"
)

func deSearch(ctx context.Context, rt *Runtime, c *euCountry, q string, limit int, _ Args) (*envelope.Envelope, error) {
	data, meta, err := fetchCached(ctx, rt, c.client(rt), "de-gii-toc.xml", deTOC, 24*time.Hour)
	if err != nil {
		return nil, err
	}
	lq := strings.ToLower(q)
	items := []map[string]string{}
	err = safeparse.StreamElements(data, "item", func(it *safeparse.Node) bool {
		title := it.Child("title").AllText()
		if !strings.Contains(strings.ToLower(title), lq) {
			return true
		}
		link := strings.TrimSpace(it.Child("link").AllText())
		abbr := ""
		if m := deLinkRE.FindStringSubmatch(link); m != nil {
			abbr = m[1]
		}
		items = append(items, map[string]string{"title": title, "abbreviation": abbr, "xml_zip": "https://www.gesetze-im-internet.de/" + abbr + "/xml.zip"})
		return len(items) < limit
	})
	if err != nil {
		return nil, parsef("germany toc: %v", err)
	}
	env := c.env("statute_search", "https://www.gesetze-im-internet.de/", "", map[string]any{"query": q, "results": items, "toc_fetched_at": meta.FetchedAt})
	return env, nil
}

func deGet(ctx context.Context, rt *Runtime, c *euCountry, abbr string, a Args) (*envelope.Envelope, error) {
	abbr = strings.ToLower(abbr)
	if err := match(deAbbrRE, abbr, "statute abbreviation"); err != nil {
		return nil, err
	}
	res, err := c.client(rt).Get(ctx, "https://www.gesetze-im-internet.de/"+abbr+"/xml.zip", nil)
	if err != nil {
		return nil, err
	}
	z, err := safeparse.OpenZip(res.Body)
	if err != nil {
		return nil, parsef("germany: %v", err)
	}
	var xmlName string
	for _, n := range z.Names() {
		if strings.HasSuffix(strings.ToLower(n), ".xml") && path.Base(n) == n {
			xmlName = n
			break
		}
	}
	if xmlName == "" {
		return nil, parsef("germany: archive has no XML document")
	}
	b, err := z.Read(xmlName)
	if err != nil {
		return nil, parsef("germany: %v", err)
	}
	root, err := safeparse.ParseXML(b)
	if err != nil {
		return nil, parsef("germany: %v", err)
	}
	norms := root.FindAll("norm", 0)
	if len(norms) == 0 {
		return nil, parsef("germany: no <norm> elements")
	}
	head := norms[0].Child("metadaten")
	opts := safeparse.TextOptions{Skip: map[string]bool{"fussnoten": true, "Footnotes": true, "FnR": true},
		Block: map[string]bool{"P": true, "DL": true, "DT": true, "DD": true, "LA": true, "Title": true, "row": true}}
	stand := []string{}
	for _, s := range head.FindAll("standangabe", 0) {
		stand = append(stand, s.FindText("standtyp")+": "+s.FindText("standkommentar"))
	}
	jurabk := head.FindText("jurabk")
	env := c.env("statute", "https://www.gesetze-im-internet.de/"+abbr+"/", jurabk, nil)
	env.EffectiveDate = head.FindText("ausfertigung-datum")
	env.Version = strings.Join(stand, "; ")
	data := map[string]any{"abbreviation": abbr, "jurabk": jurabk, "title": head.FindText("langue"),
		"enactment_date": head.FindText("ausfertigung-datum"), "status_notes": stand}
	if sec := strings.TrimSpace(a.Flag("section", "")); sec != "" {
		if _, err := cleanQuery(sec); err != nil {
			return nil, err
		}
		want := safeparse.Collapse(strings.ToLower(sec))
		for _, n := range norms[1:] {
			md := n.Child("metadaten")
			if safeparse.Collapse(strings.ToLower(md.FindText("enbez"))) == want {
				data["provision"] = md.FindText("enbez")
				data["heading"] = md.FindText("titel")
				data["text"] = clip(n.Child("textdaten").Find("text").TextWith(opts), &env.Caveats, "text")
				env.Kind = "statute_provision"
				env.Citation = md.FindText("enbez") + " " + jurabk
				env.Data = data
				return env, nil
			}
		}
		return nil, notFoundf("germany: provision %q not found in %s", sec, abbr)
	}
	toc := []map[string]string{}
	for _, n := range norms[1:] {
		md := n.Child("metadaten")
		if e := md.FindText("enbez"); e != "" {
			toc = append(toc, map[string]string{"provision": e, "heading": md.FindText("titel")})
		}
	}
	data["provisions"] = toc
	env.Data = data
	return env, nil
}

func deCourts(ctx context.Context, rt *Runtime, c *euCountry, limit int) (*envelope.Envelope, error) {
	data, meta, err := fetchCached(ctx, rt, c.client(rt), "de-rii-toc.xml", deRiiTOC, 24*time.Hour)
	if err != nil {
		return nil, err
	}
	// The federal court index is large (well over a million XML nodes), so
	// stream it and keep only the newest `limit` entries in a ring.
	ring := make([]map[string]string, 0, limit)
	total := 0
	err = safeparse.StreamElements(data, "item", func(it *safeparse.Node) bool {
		e := map[string]string{"court": it.FindText("gericht"), "date": it.FindText("entsch-datum"),
			"docket": it.FindText("aktenzeichen"), "link": it.FindText("link"), "modified": it.FindText("modified")}
		if len(ring) < limit {
			ring = append(ring, e)
		} else {
			ring[total%limit] = e
		}
		total++
		return true
	})
	if err != nil {
		return nil, parsef("germany rii toc: %v", err)
	}
	items := []map[string]string{}
	for i := 0; i < len(ring); i++ { // newest first
		idx := (total - 1 - i) % limit
		if len(ring) < limit {
			idx = len(ring) - 1 - i
		}
		items = append(items, ring[idx])
	}
	env := c.env("court_decision_index", "https://www.rechtsprechung-im-internet.de/", "", map[string]any{"total": total, "results": items, "toc_fetched_at": meta.FetchedAt})
	env.Caveats = append(env.Caveats, "Federal court decision index for discovery only; decision bodies are not retrieved.")
	return env, nil
}

// ---------- Spain ----------

var (
	boeIDRE    = regexp.MustCompile(`^BOE-A-[0-9]{4}-[0-9]{1,6}$`)
	boeBlockRE = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)
	boeTermRE  = regexp.MustCompile(`^[\p{L}\p{N} ]{2,120}$`)
)

const boeBase = "https://www.boe.es/datosabiertos/api/legislacion-consolidada"

type boeItem struct {
	Fecha  string `json:"fecha_actualizacion"`
	ID     string `json:"identificador"`
	Titulo string `json:"titulo"`
	Rango  struct {
		Texto string `json:"texto"`
	} `json:"rango"`
	Dpto struct {
		Texto string `json:"texto"`
	} `json:"departamento"`
	FechaPub string `json:"fecha_publicacion"`
	Vigencia string `json:"fecha_vigencia"`
	Derog    string `json:"estatus_derogacion"`
	Consolid struct {
		Texto string `json:"texto"`
	} `json:"estado_consolidacion"`
	ELI        string `json:"url_eli"`
	HTML       string `json:"url_html_consolidada"`
	NumOficial string `json:"numero_oficial"`
}

func (b boeItem) summary() map[string]string {
	return map[string]string{"id": b.ID, "title": b.Titulo, "rank": b.Rango.Texto, "department": b.Dpto.Texto, "official_number": b.NumOficial,
		"publication_date": b.FechaPub, "in_force_from": b.Vigencia, "repealed": b.Derog, "consolidation": b.Consolid.Texto,
		"updated": b.Fecha, "eli": b.ELI, "url": b.HTML}
}

func esSearch(ctx context.Context, rt *Runtime, c *euCountry, q string, limit int, _ Args) (*envelope.Envelope, error) {
	if !boeTermRE.MatchString(q) {
		return nil, usagef("Spain search accepts letters, digits and spaces only")
	}
	qb, _ := json.Marshal(map[string]any{"query": map[string]any{"query_string": map[string]any{"query": "titulo:(" + q + ")"}}})
	v := url.Values{}
	v.Set("query", string(qb))
	v.Set("limit", itoa(limit))
	var body struct {
		Data []boeItem `json:"data"`
	}
	if err := getJSON(ctx, c.client(rt), buildURL(boeBase, nil, v), "spain", &body); err != nil {
		return nil, err
	}
	items := []map[string]string{}
	for _, b := range body.Data {
		items = append(items, b.summary())
	}
	return c.env("statute_search", "https://www.boe.es/buscar/legislacion.php", "", map[string]any{"query": q, "results": items}), nil
}

func esGet(ctx context.Context, rt *Runtime, c *euCountry, id string, a Args) (*envelope.Envelope, error) {
	id = strings.ToUpper(id)
	if err := match(boeIDRE, id, "BOE identifier (BOE-A-YYYY-N)"); err != nil {
		return nil, err
	}
	cl := c.client(rt)
	var meta struct {
		Data []boeItem `json:"data"`
	}
	if err := getJSON(ctx, cl, buildURL(boeBase, []string{"id", id, "metadatos"}, nil), "spain", &meta); err != nil {
		return nil, err
	}
	if len(meta.Data) == 0 || meta.Data[0].ID != id {
		return nil, notFoundf("spain: %s not found", id)
	}
	m := meta.Data[0]
	env := c.env("consolidated_statute", m.HTML, m.Titulo+" ("+id+")", nil)
	env.Version = "actualizado:" + m.Fecha
	env.EffectiveDate = m.Vigencia
	data := map[string]any{"metadata": m.summary()}
	if blk := strings.ToLower(a.Flag("section", "")); blk != "" {
		if !boeBlockRE.MatchString(blk) {
			return nil, usagef("--section must be a BOE block id such as a1, preambulo, tpreliminar")
		}
		root, err := getXML(ctx, cl, buildURL(boeBase, []string{"id", id, "texto", "bloque", blk}, nil), "spain")
		if err != nil {
			return nil, err
		}
		bl := root.Find("bloque")
		if bl == nil {
			return nil, notFoundf("spain: block %s not found", blk)
		}
		versions := bl.FindAll("version", 0)
		if len(versions) == 0 {
			return nil, parsef("spain: block %s has no version text", blk)
		}
		last := versions[len(versions)-1]
		data["block"] = blk
		data["block_title"] = bl.Attr["titulo"]
		data["version_in_force_from"] = last.Attr["fecha_vigencia"]
		data["version_publication"] = last.Attr["id_norma"]
		data["text"] = clip(last.TextWith(safeparse.TextOptions{Block: map[string]bool{"p": true}}), &env.Caveats, "text")
		env.Kind = "consolidated_provision"
		env.Citation += ", " + blk
		env.Data = data
		return env, nil
	}
	root, err := getXML(ctx, cl, buildURL(boeBase, []string{"id", id, "texto", "indice"}, nil), "spain")
	if err != nil {
		return nil, err
	}
	blocks := []map[string]string{}
	for _, b := range root.FindAll("bloque", 0) {
		blocks = append(blocks, map[string]string{"id": b.FindText("id"), "title": b.FindText("titulo"), "updated": b.FindText("fecha_actualizacion")})
	}
	data["blocks"] = blocks
	env.Data = data
	return env, nil
}

// ---------- Sweden ----------

var sfsRE = regexp.MustCompile(`^([0-9]{4}):([0-9]{1,5})$`)

type seDoc struct {
	DokID      string `json:"dok_id"`
	Beteckning string `json:"beteckning"`
	Titel      string `json:"titel"`
	Undertitel string `json:"undertitel"`
	Datum      string `json:"datum"`
	Publicerad string `json:"publicerad"`
	Organ      string `json:"organ"`
	Subtyp     string `json:"subtyp"`
}

func seList(ctx context.Context, rt *Runtime, c *euCountry, v url.Values) ([]seDoc, string, error) {
	v.Set("doktyp", "sfs")
	v.Set("utformat", "json")
	var body struct {
		Lista struct {
			Traffar string          `json:"@traffar"`
			Dok     json.RawMessage `json:"dokument"`
		} `json:"dokumentlista"`
	}
	if err := getJSON(ctx, c.client(rt), buildURL("https://data.riksdagen.se/dokumentlista/", nil, v), "sweden", &body); err != nil {
		return nil, "", err
	}
	var docs []seDoc
	for _, raw := range oneOrMany(body.Lista.Dok) {
		var d seDoc
		if json.Unmarshal(raw, &d) == nil {
			docs = append(docs, d)
		}
	}
	return docs, body.Lista.Traffar, nil
}

func (d seDoc) summary() map[string]string {
	return map[string]string{"sfs": d.Beteckning, "id": d.DokID, "title": d.Titel, "amended_through": d.Undertitel,
		"date": d.Datum, "published": d.Publicerad, "ministry": d.Organ, "subtype": d.Subtyp}
}

func seSearch(ctx context.Context, rt *Runtime, c *euCountry, q string, limit int, _ Args) (*envelope.Envelope, error) {
	v := url.Values{}
	v.Set("sok", q)
	v.Set("sz", itoa(limit))
	docs, hits, err := seList(ctx, rt, c, v)
	if err != nil {
		return nil, err
	}
	items := []map[string]string{}
	for _, d := range docs {
		items = append(items, d.summary())
	}
	return c.env("statute_search", "https://www.riksdagen.se/sv/dokument-och-lagar/", "", map[string]any{"query": q, "total": hits, "results": items}), nil
}

func seGet(ctx context.Context, rt *Runtime, c *euCountry, sfs string, _ Args) (*envelope.Envelope, error) {
	m := sfsRE.FindStringSubmatch(sfs)
	if m == nil {
		return nil, usagef("SFS number must look like 2018:218")
	}
	id := "sfs-" + m[1] + "-" + m[2]
	cl := c.client(rt)
	var status struct {
		Dokumentstatus struct {
			Dokument seDoc `json:"dokument"`
		} `json:"dokumentstatus"`
	}
	if err := getJSON(ctx, cl, buildURL("https://data.riksdagen.se/dokumentstatus", []string{id + ".json"}, nil), "sweden", &status); err != nil {
		return nil, err
	}
	doc := status.Dokumentstatus.Dokument
	if doc.DokID != id || doc.Beteckning != sfs {
		return nil, notFoundf("sweden: SFS %s not found (got %q)", sfs, doc.Beteckning)
	}
	res, err := cl.Get(ctx, buildURL("https://data.riksdagen.se/dokument", []string{id + ".text"}, nil), nil)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(strings.ReplaceAll(string(res.Body), "\r\n", "\n"))
	if text == "" {
		return nil, parsef("sweden: SFS %s has no text", sfs)
	}
	env := c.env("statute", "https://www.riksdagen.se/sv/dokument-och-lagar/dokument/svensk-forfattningssamling/_"+id+"/", "SFS "+sfs, nil)
	env.Version = doc.Undertitel
	env.EffectiveDate = doc.Datum
	env.Data = map[string]any{"metadata": doc.summary(), "text": clip(text, &env.Caveats, "text")}
	return env, nil
}

// ---------- Norway ----------

func noList(ctx context.Context, rt *Runtime, c *euCountry, limit int) (*envelope.Envelope, error) {
	var files []struct {
		Filename     string `json:"filename"`
		Description  string `json:"description"`
		SizeBytes    string `json:"sizeBytes"`
		LastModified string `json:"lastModified"`
	}
	if err := getJSON(ctx, c.client(rt), "https://api.lovdata.no/v1/publicData/list", "norway", &files); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, parsef("norway: empty inventory")
	}
	if len(files) > limit {
		files = files[:limit]
	}
	return c.env("gazette_archive_inventory", "https://api.lovdata.no/", "", map[string]any{"files": files}), nil
}

// ---------- Denmark ----------

var dkRefRE = regexp.MustCompile(`^([0-9]{4})/([0-9]{1,5})$`)

func dkGet(ctx context.Context, rt *Runtime, c *euCountry, ref string, a Args) (*envelope.Envelope, error) {
	m := dkRefRE.FindStringSubmatch(ref)
	if m == nil {
		return nil, usagef("Denmark id must be year/number, e.g. 2023/1093")
	}
	u := buildURL("https://www.retsinformation.dk/eli/lta", []string{m[1], m[2], "xml"}, nil)
	root, err := getXML(ctx, c.client(rt), u, "denmark")
	if err != nil {
		return nil, err
	}
	meta := root.Child("Meta")
	if meta == nil {
		return nil, parsef("denmark: no Meta element")
	}
	paras := root.FindAll("Paragraf", 0)
	if len(paras) == 0 {
		return nil, parsef("denmark: metadata-only response; full statute text not present")
	}
	title := meta.FindText("DocumentTitle")
	env := c.env("statute", "https://www.retsinformation.dk/eli/lta/"+m[1]+"/"+m[2], title+" (LBK/LOV nr "+m[2]+" af "+m[1]+")", nil)
	env.EffectiveDate = meta.FindText("StartDate")
	env.Version = meta.FindText("AccessionNumber") + " status:" + meta.FindText("Status")
	data := map[string]any{"accession_number": meta.FindText("AccessionNumber"), "title": title, "popular_title": meta.FindText("PopularTitle"),
		"document_type": meta.FindText("DocumentType"), "status": meta.FindText("Status"), "start_date": meta.FindText("StartDate"),
		"end_date": meta.FindText("EndDate"), "signed": meta.FindText("DiesSigni"), "announced_in": meta.FindText("AnnouncedIn")}
	opts := safeparse.TextOptions{Skip: map[string]bool{"Meta": true}, Block: map[string]bool{"Stk": true, "Exitus": true, "Indentatio": true, "Paragraf": true, "Rubrica": true, "Linea": true}}
	if sec := strings.TrimSpace(a.Flag("section", "")); sec != "" {
		want := strings.Trim(strings.TrimPrefix(strings.TrimSpace(sec), "§"), " .")
		for _, p := range paras {
			label := p.FindText("Explicatus")
			if strings.Trim(strings.TrimPrefix(label, "§"), " .") == want {
				data["section"] = label
				data["text"] = clip(p.TextWith(opts), &env.Caveats, "text")
				env.Kind = "statute_section"
				env.Citation += ", " + label
				env.Data = data
				return env, nil
			}
		}
		return nil, notFoundf("denmark: § %s not found", want)
	}
	body := root
	data["paragraph_count"] = len(paras)
	data["text"] = clip(body.TextWith(opts), &env.Caveats, "text")
	env.Data = data
	return env, nil
}

// ---------- Finland ----------

var fiRefRE = regexp.MustCompile(`^([0-9]{4})/([0-9]{1,5})$`)

func fiGet(ctx context.Context, rt *Runtime, c *euCountry, ref string, a Args) (*envelope.Envelope, error) {
	m := fiRefRE.FindStringSubmatch(ref)
	if m == nil {
		return nil, usagef("Finland id must be year/number, e.g. 1999/731")
	}
	lang := strings.ToLower(a.Flag("lang", "fin"))
	if lang != "fin" && lang != "swe" {
		return nil, usagef("--lang must be fin or swe for Finland")
	}
	u := buildURL("https://opendata.finlex.fi/finlex/avoindata/v1/akn/fi/act/statute", []string{m[1], m[2], lang + "@"}, nil)
	root, err := getXML(ctx, c.client(rt), u, "finland")
	if err != nil {
		return nil, err
	}
	if root.Name != "akomaNtoso" {
		return nil, parsef("finland: unexpected root <%s>", root.Name)
	}
	act := root.Child("act")
	title := act.Find("preface").FindText("docTitle")
	issued := ""
	for _, d := range act.Find("FRBRWork").FindAll("FRBRdate", 0) {
		if d.Attr["name"] == "dateIssued" {
			issued = d.Attr["date"]
		}
	}
	env := c.env("statute_original", "https://www.finlex.fi/fi/lainsaadanto/"+m[1]+"/"+m[2], title+" ("+m[2]+"/"+m[1]+")", nil)
	env.Language = map[string]string{"fin": "fi", "swe": "sv"}[lang]
	env.EffectiveDate = issued
	env.Version = act.Attr["contains"]
	body := act.Child("body")
	if body == nil {
		return nil, parsef("finland: no body")
	}
	opts := safeparse.TextOptions{Block: map[string]bool{"chapter": true, "section": true, "subsection": true, "paragraph": true, "heading": true, "num": true, "p": true}}
	data := map[string]any{"number": m[2] + "/" + m[1], "title": title, "date_issued": issued, "contains": act.Attr["contains"]}
	if sec := strings.TrimSpace(a.Flag("section", "")); sec != "" {
		want := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(sec), "§"))
		for _, s := range body.FindAll("section", 0) {
			n := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s.Child("num").AllText()), "§"))
			if n == want {
				data["section"] = s.Child("num").AllText()
				data["heading"] = s.Child("heading").AllText()
				data["text"] = clip(s.TextWith(opts), &env.Caveats, "text")
				env.Kind = "statute_original_section"
				env.Citation += " " + want + " §"
				env.Data = data
				return env, nil
			}
		}
		return nil, notFoundf("finland: § %s not found", want)
	}
	data["text"] = clip(body.TextWith(opts), &env.Caveats, "text")
	env.Data = data
	return env, nil
}

// ---------- Poland ----------

var plRefRE = regexp.MustCompile(`^(DU|MP)/([0-9]{4})/([0-9]{1,5})$`)

const plBase = "https://api.sejm.gov.pl/eli/acts"

type plAct struct {
	Address          string   `json:"address"`
	DisplayAddress   string   `json:"displayAddress"`
	ELI              string   `json:"ELI"`
	Title            string   `json:"title"`
	Type             string   `json:"type"`
	Status           string   `json:"status"`
	InForce          string   `json:"inForce"`
	AnnouncementDate string   `json:"announcementDate"`
	EntryIntoForce   string   `json:"entryIntoForce"`
	ValidFrom        string   `json:"validFrom"`
	ChangeDate       string   `json:"changeDate"`
	TextHTML         bool     `json:"textHTML"`
	TextPDF          bool     `json:"textPDF"`
	ReleasedBy       []string `json:"releasedBy"`
}

func (p plAct) summary() map[string]any {
	return map[string]any{"eli": p.ELI, "address": p.Address, "display_address": p.DisplayAddress, "title": p.Title, "type": p.Type,
		"status": p.Status, "in_force": p.InForce, "announcement_date": p.AnnouncementDate, "entry_into_force": p.EntryIntoForce,
		"valid_from": p.ValidFrom, "change_date": p.ChangeDate, "released_by": p.ReleasedBy}
}

func plGet(ctx context.Context, rt *Runtime, c *euCountry, ref string, _ Args) (*envelope.Envelope, error) {
	m := plRefRE.FindStringSubmatch(strings.ToUpper(ref))
	if m == nil {
		return nil, usagef("Poland id must be DU|MP/year/position, e.g. DU/1997/483")
	}
	var act plAct
	if err := getJSON(ctx, c.client(rt), buildURL(plBase, m[1:], nil), "poland", &act); err != nil {
		return nil, err
	}
	if act.ELI != strings.Join(m[1:], "/") {
		return nil, parsef("poland: response ELI %q does not match request", act.ELI)
	}
	d := act.summary()
	base := buildURL(plBase, m[1:], nil)
	if act.TextPDF {
		d["text_pdf"] = base + "/text.pdf"
	}
	if act.TextHTML {
		d["text_html"] = base + "/text.html"
	}
	env := c.env("normative_act", "https://isap.sejm.gov.pl/isap.nsf/DocDetails.xsp?id="+url.QueryEscape(act.Address), act.DisplayAddress+" — "+act.Title, d)
	env.EffectiveDate = act.EntryIntoForce
	env.Version = "changeDate:" + act.ChangeDate
	return env, nil
}

func plSearch(ctx context.Context, rt *Runtime, c *euCountry, q string, limit int, _ Args) (*envelope.Envelope, error) {
	v := url.Values{}
	v.Set("title", q)
	v.Set("limit", itoa(limit))
	var body struct {
		Count int     `json:"count"`
		Items []plAct `json:"items"`
	}
	if err := getJSON(ctx, c.client(rt), buildURL(plBase, []string{"search"}, v), "poland", &body); err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for _, a := range body.Items {
		items = append(items, a.summary())
	}
	return c.env("normative_act_search", "https://isap.sejm.gov.pl/", "", map[string]any{"query": q, "total": body.Count, "results": items}), nil
}

// ---------- Ireland ----------

var (
	ieRefRE = regexp.MustCompile(`^([0-9]{4})/([0-9]{1,4})$`)
	ieChars = map[string]string{"afada": "á", "efada": "é", "ifada": "í", "ofada": "ó", "ufada": "ú",
		"Afada": "Á", "Efada": "É", "Ifada": "Í", "Ofada": "Ó", "Ufada": "Ú", "emdash": "—", "endash": "–",
		"odq": "“", "cdq": "”", "osq": "‘", "csq": "’", "euro": "€", "pound": "£", "hr1": "", "hr": "", "graphic": ""}
)

func ieGet(ctx context.Context, rt *Runtime, c *euCountry, ref string, a Args) (*envelope.Envelope, error) {
	m := ieRefRE.FindStringSubmatch(ref)
	if m == nil {
		return nil, usagef("Ireland id must be year/number, e.g. 2024/1")
	}
	u := buildURL("https://www.irishstatutebook.ie/eli", []string{m[1], "act", m[2], "enacted", "en", "xml"}, nil)
	root, err := getXML(ctx, c.client(rt), u, "ireland")
	if err != nil {
		return nil, err
	}
	md := root.Child("metadata")
	if root.Name != "act" || md == nil {
		return nil, parsef("ireland: unexpected document structure")
	}
	title := md.FindText("title")
	if md.FindText("number") != m[2] || md.FindText("year") != m[1] {
		return nil, parsef("ireland: response is act %s/%s, not %s", md.FindText("number"), md.FindText("year"), ref)
	}
	opts := safeparse.TextOptions{Chars: ieChars, Block: map[string]bool{"p": true, "sect": true, "title": true, "part": true, "chapter": true}}
	env := c.env("act_as_enacted", "https://www.irishstatutebook.ie/eli/"+m[1]+"/act/"+m[2]+"/enacted/en/html", title+" (No. "+m[2]+" of "+m[1]+")", nil)
	env.EffectiveDate = md.FindText("dateofenactment")
	env.Version = "as enacted"
	data := map[string]any{"title": title, "number": m[2], "year": m[1], "date_of_enactment": md.FindText("dateofenactment"), "text_status": "enacted"}
	body := root.Child("body")
	if body == nil {
		return nil, parsef("ireland: no body")
	}
	if sec := strings.TrimSpace(a.Flag("section", "")); sec != "" {
		want := strings.TrimSuffix(sec, ".")
		for _, s := range body.FindAll("sect", 0) {
			if strings.TrimSuffix(s.FindText("number"), ".") == want {
				data["section"] = want
				data["text"] = clip(s.TextWith(opts), &env.Caveats, "text")
				env.Kind = "act_as_enacted_section"
				env.Citation += ", s. " + want
				env.Data = data
				return env, nil
			}
		}
		return nil, notFoundf("ireland: section %s not found", want)
	}
	data["text"] = clip(body.TextWith(opts), &env.Caveats, "text")
	env.Data = data
	return env, nil
}

func ieBills(ctx context.Context, rt *Runtime, c *euCountry, limit int) (*envelope.Envelope, error) {
	v := url.Values{}
	v.Set("limit", itoa(limit))
	var body struct {
		Head struct {
			Counts struct {
				BillCount int `json:"billCount"`
			} `json:"counts"`
		} `json:"head"`
		Results []struct {
			Bill struct {
				BillNo       string `json:"billNo"`
				BillYear     string `json:"billYear"`
				ShortTitleEn string `json:"shortTitleEn"`
				Status       string `json:"status"`
				Source       string `json:"source"`
				URI          string `json:"uri"`
				LastUpdated  string `json:"lastUpdated"`
				Act          *struct {
					ActNo   string `json:"actNo"`
					ActYear string `json:"actYear"`
				} `json:"act"`
				MostRecentStage struct {
					Event struct {
						ShowAs string `json:"showAs"`
					} `json:"event"`
				} `json:"mostRecentStage"`
			} `json:"bill"`
		} `json:"results"`
	}
	if err := getJSON(ctx, c.client(rt), buildURL("https://api.oireachtas.ie/v1/legislation", nil, v), "ireland bills", &body); err != nil {
		return nil, err
	}
	items := []map[string]string{}
	for _, r := range body.Results {
		b := r.Bill
		enacted := ""
		if b.Act != nil && b.Act.ActNo != "" {
			enacted = b.Act.ActYear + "/" + b.Act.ActNo
		}
		items = append(items, map[string]string{"bill": b.BillYear + "/" + b.BillNo, "title": b.ShortTitleEn, "status": b.Status,
			"source": b.Source, "stage": b.MostRecentStage.Event.ShowAs, "uri": b.URI, "updated": b.LastUpdated,
			"enacted_as": enacted, "text_status": "bill"})
	}
	env := c.env("bill_list", "https://www.oireachtas.ie/en/bills/", "", map[string]any{"total": body.Head.Counts.BillCount, "results": items})
	env.Authority = "Houses of the Oireachtas"
	env.Caveats = append(env.Caveats, "Bills are proposals, not law; enacted_as names the resulting Act where one exists.")
	return env, nil
}
