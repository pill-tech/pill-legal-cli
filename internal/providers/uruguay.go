package providers

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
	"github.com/pill-tech/pill-legal-cli/internal/safeparse"
)

const uyBase = "https://www.impo.com.uy/bases/leyes"

var uyPolicy = httpx.Policy{Hosts: []string{"www.impo.com.uy"}}

const uyRights = "Fuente: IMPO — Centro de Información Oficial (https://www.impo.com.uy/datos-abiertos/), Licencia de Datos Abiertos de Uruguay. Credit IMPO as source and preserve the version shown."

var (
	uyNumRE  = regexp.MustCompile(`^[0-9]{1,6}$`)
	uyYearRE = regexp.MustCompile(`^(18|19|20)[0-9]{2}$`)
	uyArtRE  = regexp.MustCompile(`^[0-9]{1,4}$`)
	tagRE    = regexp.MustCompile(`<[^>]{0,500}>`)
)

func uruguayCommands() []Command {
	return []Command{{Group: "uruguay", Name: "article", Usage: "uruguay article <law-number> <year> <article>", MinArgs: 3, MaxArgs: 3, Run: uyArticle}}
}

// decodeLatin1JSON converts an IMPO body to UTF-8. IMPO declares
// ISO-8859-1; a body that is already valid UTF-8 with no Latin-1 label is
// left unchanged.
func decodeLatin1JSON(body []byte, contentType string) []byte {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "iso-8859-1") || strings.Contains(ct, "latin1") || !utf8.Valid(body) {
		return safeparse.Latin1ToUTF8(body)
	}
	return body
}

func stripTags(s string) string {
	s = tagRE.ReplaceAllString(s, " ")
	r := strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'")
	return safeparse.Collapse(r.Replace(s))
}

func uyArticle(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	num, year, art := strings.TrimSpace(a.Pos[0]), strings.TrimSpace(a.Pos[1]), strings.TrimSpace(a.Pos[2])
	num = strings.ReplaceAll(num, ".", "")
	if err := match(uyNumRE, num, "law number"); err != nil {
		return nil, err
	}
	if err := match(uyYearRE, year, "year"); err != nil {
		return nil, err
	}
	if err := match(uyArtRE, art, "article"); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("json", "true")
	c := rt.Client("uruguay", uyPolicy)
	res, err := c.Get(ctx, buildURL(uyBase, []string{num + "-" + year, art}, q), map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	body := decodeLatin1JSON(res.Body, res.Header.Get("Content-Type"))
	var d map[string]any
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, parsef("uruguay: invalid JSON: %v", err)
	}
	if str(d, "nroNorma") != num {
		return nil, notFoundf("uruguay: IMPO returned norm %q for law %s/%s", str(d, "nroNorma"), num, year)
	}
	if y, _ := strconv.Atoi(str(d, "anioNorma")); strconv.Itoa(y) != year {
		return nil, notFoundf("uruguay: IMPO returned year %q for law %s/%s", str(d, "anioNorma"), num, year)
	}
	text := safeparse.Collapse(str(d, "textoArticulo"))
	if text == "" {
		return nil, notFoundf("uruguay: article %s of law %s/%s has no text", art, num, year)
	}
	official := "https://www.impo.com.uy/bases/leyes/" + num + "-" + year + "/" + art
	env := &envelope.Envelope{Country: "UY", Authority: "IMPO — Centro de Información Oficial", Kind: "statute_article",
		OfficialURL: official, Language: "es",
		Citation: "Ley N° " + num + " de " + year + ", " + strings.TrimSpace(str(d, "nombreArticulo")),
		Version:  strings.TrimSpace(str(d, "leyenda")), EffectiveDate: str(d, "fechaPublicacion"), RightsNotice: uyRights,
		Caveats: []string{"Single-article lookup; IMPO text may include later amendments (see leyenda/version)."},
		Data: map[string]any{"law_number": num, "year": year, "article": art, "norm_type": str(d, "tipoNorma"),
			"law_name": strings.TrimSpace(str(d, "nombreNorma")), "article_name": strings.TrimSpace(str(d, "nombreArticulo")),
			"article_heading": safeparse.Collapse(str(d, "tituloArticulo")), "text": text,
			"promulgation_date": str(d, "fechaPromulgacion"), "publication_date": str(d, "fechaPublicacion"),
			"references": stripTags(str(d, "referenciasNorma")), "source_encoding": "ISO-8859-1 decoded to UTF-8"},
	}
	return env, nil
}
