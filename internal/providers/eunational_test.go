package providers

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEUNationalCountrySelector(t *testing.T) {
	rt := newFakeNet(t).runtime()
	for _, cc := range []string{"at,de", "all", "*", "fr", "", "at de"} {
		if _, err := run(t, rt, "eu-national", "search", "--country", cc, "abgb"); !isUsage(err) {
			t.Errorf("country %q accepted: %v", cc, err)
		}
	}
	if _, err := run(t, rt, "eu-national", "search", "--country", "dk", "x"); !isUsage(err) || !strings.Contains(err.Error(), "get") {
		t.Errorf("dk search should be refused with guidance: %v", err)
	}
	if _, err := run(t, rt, "eu-national", "get", "--country", "no", "x"); !isUsage(err) {
		t.Errorf("no get should be refused: %v", err)
	}
	if _, err := run(t, rt, "eu-national", "list", "--country", "se"); !isUsage(err) {
		t.Errorf("se list should be refused: %v", err)
	}
}

func TestEUNationalAustria(t *testing.T) {
	f := newFakeNet(t)
	f.file("data.bka.gv.at/ris/api/v2.6/Bundesrecht", "at_search.body", "application/json")
	f.route("ogd.ris.bka.gv.at/Dokumente/Bundesnormen/NOR12017691/NOR12017691.xml", fixture{body: []byte(
		`<?xml version="1.0" encoding="UTF-8"?><risdok><metadaten><x>meta</x></metadaten><nutzdaten><abschnitt><absatz typ="erltext">Jedermann ist ein Recht.</absatz></abschnitt></nutzdaten></risdok>`)})
	rt := f.runtime()
	env, err := run(t, rt, "eu-national", "search", "--country", "at", "ABGB", "--limit", "2")
	if err != nil {
		t.Fatal(err)
	}
	res := dataMap(t, env)["results"].([]any)
	if len(res) != 2 || res[0].(map[string]any)["id"] != "NOR40198929" || env.Country != "AT" {
		t.Fatalf("%+v", res)
	}
	env, err = run(t, rt, "eu-national", "get", "--country", "at", "NOR12017691")
	if err != nil || dataMap(t, env)["text"] != "Jedermann ist ein Recht." {
		t.Fatalf("%v %+v", err, env)
	}
	if _, err := run(t, rt, "eu-national", "get", "--country", "at", "NOR1/../x"); !isUsage(err) {
		t.Fatal("bad NOR accepted")
	}
}

func TestEUNationalGermany(t *testing.T) {
	f := newFakeNet(t)
	f.route("www.gesetze-im-internet.de/gii-toc.xml", fixture{body: []byte(`<?xml version="1.0" encoding="UTF-8"?><items><item><title>Grundgesetz für die Bundesrepublik Deutschland</title><link>http://www.gesetze-im-internet.de/gg/xml.zip</link></item><item><title>Bürgerliches Gesetzbuch</title><link>http://www.gesetze-im-internet.de/bgb/xml.zip</link></item></items>`)})
	gg := `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE dokumente SYSTEM "http://www.gesetze-im-internet.de/dtd/1.01/gii-norm.dtd"><dokumente><norm><metadaten><jurabk>GG</jurabk><langue>Grundgesetz für die Bundesrepublik Deutschland</langue><ausfertigung-datum>1949-05-23</ausfertigung-datum><standangabe><standtyp>Stand</standtyp><standkommentar>Zuletzt geändert durch Art. 1 G v. 20.12.2026</standkommentar></standangabe></metadaten></norm><norm><metadaten><jurabk>GG</jurabk><enbez>Art 1</enbez></metadaten><textdaten><text><Content><P>(1) Die Würde des Menschen ist unantastbar.</P></Content></text><fussnoten><Content><P>Editorial footnote</P></Content></fussnoten></textdaten></norm></dokumente>`
	f.route("www.gesetze-im-internet.de/gg/xml.zip", fixture{body: mkZip(t, map[string][]byte{"BJNR000010949.xml": []byte(gg)})})
	var rii strings.Builder
	rii.WriteString(`<?xml version="1.0" encoding="UTF-8"?><items>`)
	for i := 1; i <= 5; i++ {
		rii.WriteString(`<item><gericht>BGH</gericht><aktenzeichen>AZ ` + string(rune('0'+i)) + `</aktenzeichen></item>`)
	}
	rii.WriteString(`</items>`)
	f.route("www.rechtsprechung-im-internet.de/rii-toc.xml", fixture{body: []byte(rii.String())})
	rt := f.runtime()
	env, err := run(t, rt, "eu-national", "list", "--country", "de", "--limit", "2")
	if err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(dataMap(t, env)["results"]); got != `[{"court":"BGH","date":"","docket":"AZ 5","link":"","modified":""},{"court":"BGH","date":"","docket":"AZ 4","link":"","modified":""}]` || dataMap(t, env)["total"].(float64) != 5 {
		t.Fatalf("court index newest-first: %s", got)
	}
	env, err = run(t, rt, "eu-national", "search", "--country", "de", "grundgesetz")
	if err != nil {
		t.Fatal(err)
	}
	res := dataMap(t, env)["results"].([]any)
	if len(res) != 1 || res[0].(map[string]any)["abbreviation"] != "gg" {
		t.Fatalf("%+v", res)
	}
	env, err = run(t, rt, "eu-national", "get", "--country", "de", "gg", "--section", "art 1")
	if err != nil {
		t.Fatal(err)
	}
	d := dataMap(t, env)
	if d["text"] != "(1) Die Würde des Menschen ist unantastbar." || env.Citation != "Art 1 GG" || env.EffectiveDate != "1949-05-23" {
		t.Fatalf("%+v %s", d, env.Citation)
	}
	if _, err := run(t, rt, "eu-national", "get", "--country", "de", "../gg"); !isUsage(err) {
		t.Fatal("bad abbreviation accepted")
	}
}

func TestEUNationalSpain(t *testing.T) {
	f := newFakeNet(t)
	f.file("www.boe.es/datosabiertos/api/legislacion-consolidada/id/BOE-A-1978-31229/metadatos", "es_meta.body", "application/json")
	f.file("www.boe.es/datosabiertos/api/legislacion-consolidada/id/BOE-A-1978-31229/texto/indice", "es_text.body", "application/xml")
	f.route("www.boe.es/datosabiertos/api/legislacion-consolidada/id/BOE-A-1978-31229/texto/bloque/a1", fixture{body: []byte(
		`<?xml version="1.0" encoding="utf-8"?><response><status><code>200</code></status><data><bloque id="a1" tipo="precepto" titulo="Artículo 1"><version id_norma="BOE-A-1978-31229" fecha_publicacion="19781229" fecha_vigencia="19781229"><p class="articulo">Artículo 1</p><p class="parrafo">1. España se constituye en un Estado social y democrático de Derecho.</p></version></bloque></data></response>`)})
	rt := f.runtime()
	env, err := run(t, rt, "eu-national", "get", "--country", "es", "BOE-A-1978-31229")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(env.Caveats, " "), "informational only") || env.Version != "actualizado:20261104T091715Z" {
		t.Fatalf("missing consolidation caveat/version: %+v", env)
	}
	if len(dataMap(t, env)["blocks"].([]any)) < 5 {
		t.Fatal("blocks not parsed")
	}
	env, err = run(t, rt, "eu-national", "get", "--country", "es", "BOE-A-1978-31229", "--section", "a1")
	if err != nil || !strings.Contains(dataMap(t, env)["text"].(string), "Estado social") {
		t.Fatalf("%v %+v", err, env)
	}
	if _, err := run(t, rt, "eu-national", "search", "--country", "es", "titulo:* OR x"); !isUsage(err) {
		t.Fatal("query syntax accepted")
	}
}

func TestEUNationalSweden(t *testing.T) {
	f := newFakeNet(t)
	f.route("data.riksdagen.se/dokumentstatus/sfs-2026-2163.json", fixture{ctype: "application/json", body: []byte(
		`{"dokumentstatus":{"dokument":{"dok_id":"sfs-2026-2163","beteckning":"2026:2163","titel":"Lag (2026:2163) om domstolar och domare","datum":"2026-12-17","organ":"Justitiedepartementet DÅ","subtyp":"sfst"}}}`)})
	f.file("data.riksdagen.se/dokumentlista/", "se_list.body", "application/json")
	f.route("data.riksdagen.se/dokument/sfs-2026-2163.text", fixture{body: []byte("Lag (2026:2163) om domstolar och domare\r\n1 § Denna lag ...")})
	rt := f.runtime()
	env, err := run(t, rt, "eu-national", "get", "--country", "se", "2026:2163")
	if err != nil {
		t.Fatal(err)
	}
	if env.Citation != "SFS 2026:2163" || !strings.HasPrefix(dataMap(t, env)["text"].(string), "Lag (2026:2163)") {
		t.Fatalf("%+v", env)
	}
	if _, err := run(t, rt, "eu-national", "get", "--country", "se", "2026-2163"); !isUsage(err) {
		t.Fatal("bad SFS accepted")
	}
	env, err = run(t, rt, "eu-national", "search", "--country", "se", "domstolar")
	if err != nil || len(dataMap(t, env)["results"].([]any)) != 1 {
		t.Fatalf("sweden search %v", err)
	}
}

func TestEUNationalNorwayPolandIrelandFinlandDenmark(t *testing.T) {
	f := newFakeNet(t)
	f.file("api.lovdata.no/v1/publicData/list", "no_list.body", "application/json")
	f.file("api.sejm.gov.pl/eli/acts/DU/1997/483", "pl_act.body", "application/json")
	f.file("api.oireachtas.ie/v1/legislation", "ie_bills.body", "application/json")
	f.file("opendata.finlex.fi/finlex/avoindata/v1/akn/fi/act/statute/1999/731/fin@", "fi_akn.body", "application/xml")
	f.route("www.irishstatutebook.ie/eli/2024/act/1/enacted/en/xml", fixture{body: []byte(
		`<?xml version="1.0"?><act><metadata><title>POLICING ACT 2024</title><number>1</number><year>2024</year><dateofenactment>20240207</dateofenactment></metadata><body><sect><number>1.</number><p>An Garda S<ifada/>och<afada/>na <odq/>x<cdq/><emdash/>y</p></sect></body></act>`)})
	f.route("www.retsinformation.dk/eli/lta/2023/1093/xml", fixture{body: []byte(
		`<Dokument><Meta><AccessionNumber>A20230109329</AccessionNumber><DocumentTitle>Bekendtgørelse af lov om ophavsret</DocumentTitle><Status>Valid</Status><StartDate>2023-08-21</StartDate></Meta><DokumentIndhold><Paragraf><Explicatus>§ 9.</Explicatus><Stk><Exitus>Love er ikke genstand for ophavsret.</Exitus></Stk></Paragraf></DokumentIndhold></Dokument>`)})
	f.route("www.retsinformation.dk/eli/lta/2023/9999/xml", fixture{body: []byte(`<Dokument><Meta><AccessionNumber>X</AccessionNumber></Meta></Dokument>`)})
	rt := f.runtime()

	env, err := run(t, rt, "eu-national", "list", "--country", "no")
	if err != nil || !strings.Contains(mustJSON(env.Data), "lovtidend-avd1-2026.tar.bz2") {
		t.Fatalf("norway %v", err)
	}
	env, err = run(t, rt, "eu-national", "get", "--country", "pl", "du/1997/483")
	if err != nil || dataMap(t, env)["address"] != "WDU19970780483" {
		t.Fatalf("poland %v %+v", err, env)
	}
	env, err = run(t, rt, "eu-national", "list", "--country", "ie", "--limit", "1")
	if err != nil || env.Kind != "bill_list" || !strings.Contains(mustJSON(env.Data), `"text_status":"bill"`) {
		t.Fatalf("ireland bills %v", err)
	}
	env, err = run(t, rt, "eu-national", "get", "--country", "ie", "2024/1", "--section", "1")
	if err != nil {
		t.Fatal(err)
	}
	if txt := dataMap(t, env)["text"].(string); !strings.Contains(txt, "An Garda Síochána “x”—y") || env.Kind != "act_as_enacted_section" {
		t.Fatalf("ireland text %q", txt)
	}
	env, err = run(t, rt, "eu-national", "get", "--country", "fi", "1999/731", "--section", "1")
	if err != nil {
		t.Fatal(err)
	}
	if d := dataMap(t, env); d["title"] != "Suomen perustuslaki" || !strings.Contains(d["text"].(string), "Suomi on täysivaltainen tasavalta.") || env.EffectiveDate != "1999-06-11" {
		t.Fatalf("finland %+v", d)
	}
	env, err = run(t, rt, "eu-national", "get", "--country", "dk", "2023/1093", "--section", "9")
	if err != nil || !strings.Contains(dataMap(t, env)["text"].(string), "ikke genstand for ophavsret") {
		t.Fatalf("denmark %v", err)
	}
	if _, err := run(t, rt, "eu-national", "get", "--country", "dk", "2023/9999"); err == nil || !strings.Contains(err.Error(), "metadata-only") {
		t.Fatalf("metadata-only DK response must be rejected: %v", err)
	}
}

func mustJSON(v any) string {
	b, _ := jsonMarshal(v)
	return string(b)
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }
