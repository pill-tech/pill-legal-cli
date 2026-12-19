package providers

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
	"github.com/pill-tech/pill-legal-cli/internal/safeparse"
)

const ukBase = "https://www.legislation.gov.uk"

// robots.txt crawl delay is 5s; fair use is 1,500 requests / 5 min.
var ukPolicy = httpx.Policy{Hosts: []string{"www.legislation.gov.uk"}, MinInterval: 5 * time.Second}

const ukRights = "Contains public sector information licensed under the Open Government Licence v3.0 (https://www.legislation.gov.uk/developer/limitations); excludes material listed there. Revised text may not be fully up to date: check the effects listed by legislation.gov.uk."

var (
	ukTypes = map[string]bool{"ukpga": true, "ukla": true, "uksi": true, "asp": true, "ssi": true, "asc": true, "anaw": true,
		"mwa": true, "wsi": true, "nia": true, "nisr": true, "nisi": true, "apni": true, "ukcm": true, "aosp": true, "aep": true,
		"apgb": true, "gbla": true, "ukmo": true, "nisro": true, "ukci": true}
	ukRefRE     = regexp.MustCompile(`^([a-z]{2,6})/([0-9]{4})/([0-9]{1,5})$`)
	ukSectionRE = regexp.MustCompile(`^[0-9]{1,4}[A-Z]{0,3}$`)
)

func ukCommands() []Command {
	return []Command{
		{Group: "uk-leg", Name: "get", Usage: "uk-leg get <type>/<year>/<number> [--section <sec>]", MinArgs: 1, MaxArgs: 1, Flags: []string{"section"}, Run: ukGet},
		{Group: "uk-leg", Name: "contents", Usage: "uk-leg contents <type>/<year>/<number>", MinArgs: 1, MaxArgs: 1, Run: ukContents},
	}
}

func ukRef(s string) ([]string, error) {
	m := ukRefRE.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil || !ukTypes[m[1]] {
		return nil, usagef("expected <type>/<year>/<number>, e.g. ukpga/2010/15")
	}
	return m[1:], nil
}

func ukFetch(ctx context.Context, rt *Runtime, segs []string) (*safeparse.Node, string, error) {
	c := rt.Client("uk-leg", ukPolicy)
	u := buildURL(ukBase, segs, nil)
	res, err := c.Get(ctx, u, map[string]string{"Accept": "application/xml"})
	if err != nil {
		return nil, "", err
	}
	root, err := safeparse.ParseXML(res.Body)
	if err != nil {
		return nil, "", parsef("uk-leg: %v", err)
	}
	if root.Name != "Legislation" {
		return nil, "", parsef("uk-leg: unexpected root <%s>", root.Name)
	}
	return root, u, nil
}

func ukEnv(root *safeparse.Node, kind, ref, official string, data map[string]any) *envelope.Envelope {
	meta := root.Child("Metadata")
	title := meta.FindText("title")
	valid := meta.FindText("valid")
	data["title"] = title
	data["territorial_extent"] = root.Attr["RestrictExtent"]
	data["restrict_start_date"] = root.Attr["RestrictStartDate"]
	data["document_uri"] = root.Attr["DocumentURI"]
	data["modified"] = meta.FindText("modified")
	caveats := []string{"Preserve territorial extent: provisions may apply only to some of England, Wales, Scotland and Northern Ireland."}
	if meta.Find("UnappliedEffects") != nil && len(meta.FindAll("UnappliedEffect", 0)) > 0 {
		caveats = append(caveats, "legislation.gov.uk lists outstanding effects not yet applied to this text.")
	}
	return &envelope.Envelope{
		Country: "GB", Authority: "The National Archives — legislation.gov.uk", Kind: kind,
		OfficialURL: official, Language: "en", Citation: title + " (" + ref + ")",
		Version: "revised:" + valid, EffectiveDate: valid, RightsNotice: ukRights, Caveats: caveats, Data: data,
	}
}

var ukTextOpts = safeparse.TextOptions{
	Skip:  map[string]bool{"Metadata": true, "Commentaries": true, "CommentaryRef": true, "Contents": true, "Resources": true},
	Block: map[string]bool{"P1group": true, "P1": true, "P2": true, "P3": true, "P4": true, "Title": true, "Part": true, "Chapter": true, "Pblock": true, "Text": true},
}

func ukGet(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	r, err := ukRef(a.Pos[0])
	if err != nil {
		return nil, err
	}
	segs := append([]string{}, r...)
	ref := strings.Join(r, "/")
	kind := "statute"
	if s := a.Flag("section", ""); s != "" {
		s = strings.ToUpper(s)
		if !ukSectionRE.MatchString(s) {
			return nil, usagef("invalid --section %q", s)
		}
		segs = append(segs, "section", strings.ToLower(s))
		ref += " s." + s
		kind = "statute_section"
	}
	official := buildURL(ukBase, segs, nil)
	root, _, err := ukFetch(ctx, rt, append(segs, "data.xml"))
	if err != nil {
		return nil, err
	}
	body := root.Find("Primary")
	if body == nil {
		body = root.Find("Secondary")
	}
	if body == nil {
		return nil, parsef("uk-leg: no Primary/Secondary body in response")
	}
	env := ukEnv(root, kind, ref, official, map[string]any{})
	text := body.TextWith(ukTextOpts)
	if text == "" {
		return nil, parsef("uk-leg: empty provision text")
	}
	extents := []string{}
	seen := map[string]bool{}
	for _, g := range body.FindAll("P1group", 0) {
		if e := g.Attr["RestrictExtent"]; e != "" && !seen[e] {
			seen[e] = true
			extents = append(extents, e)
		}
	}
	env.Data.(map[string]any)["provision_extents"] = extents
	env.Data.(map[string]any)["text"] = clip(text, &env.Caveats, "text")
	return env, nil
}

func ukContents(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	r, err := ukRef(a.Pos[0])
	if err != nil {
		return nil, err
	}
	ref := strings.Join(r, "/")
	root, _, err := ukFetch(ctx, rt, append(append([]string{}, r...), "contents", "data.xml"))
	if err != nil {
		return nil, err
	}
	contents := root.Find("Contents")
	if contents == nil {
		return nil, parsef("uk-leg: no Contents element")
	}
	items := []map[string]string{}
	for _, it := range contents.FindAll("ContentsItem", 0) {
		items = append(items, map[string]string{
			"number": it.Child("ContentsNumber").AllText(), "title": it.Child("ContentsTitle").AllText(),
			"ref": it.Attr["ContentRef"], "extent": it.Attr["RestrictExtent"], "uri": it.Attr["DocumentURI"],
		})
	}
	if len(items) == 0 {
		return nil, parsef("uk-leg: contents list is empty")
	}
	official := buildURL(ukBase, append(append([]string{}, r...), "contents"), nil)
	return ukEnv(root, "statute_contents", ref, official, map[string]any{"items": items, "count": len(items)}), nil
}
