package providers

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
	"github.com/pill-tech/pill-legal-cli/internal/safeparse"
)

const (
	caRepoAPI = "https://api.github.com/repos/justicecanada/laws-lois-xml"
	caRaw     = "https://raw.githubusercontent.com/justicecanada/laws-lois-xml"
)

var caPolicy = httpx.Policy{Hosts: []string{"api.github.com", "raw.githubusercontent.com"}}

const caRights = "Contains information licensed under the Open Government Licence – Canada (https://raw.githubusercontent.com/justicecanada/laws-lois-xml/main/LICENSE.md). Source: Justice Canada consolidated federal laws. Not the official version; consult laws-lois.justice.gc.ca."

var (
	caActRE     = regexp.MustCompile(`^[A-Z]{1,2}-[0-9]{1,3}(?:\.[0-9]{1,2})?$`)
	caShaRE     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	caSectionRE = regexp.MustCompile(`^[0-9]{1,4}(?:\.[0-9]{1,3}){0,2}$`)
)

func canadaCommands() []Command {
	return []Command{{Group: "canada", Name: "get", Usage: "canada get <act-id> [--lang eng|fra] [--section <label>] [--revision <commit-sha>]",
		MinArgs: 1, MaxArgs: 1, Flags: []string{"lang", "section", "revision"}, Run: canadaGet}}
}

// caTextOpts keeps nested enumerator labels ((1), (a), (i)) inline before
// their text; sectionText drops only the section's own number label.
var caTextOpts = safeparse.TextOptions{
	Skip:  map[string]bool{"HistoricalNote": true, "MarginalNote": true},
	Block: map[string]bool{"Subsection": true, "Paragraph": true, "Subparagraph": true, "Clause": true, "Subclause": true, "Definition": true, "ContinuedSectionSubsection": true, "ContinuedParagraph": true},
	After: map[string]string{"Label": " "},
}

// sectionText renders a <Section> without its direct <Label> (the section
// number, already reported separately) but with every nested label.
func sectionText(s *safeparse.Node) string {
	cp := *s
	cp.Children = nil
	for _, c := range s.Children {
		if c.Name == "Label" || c.Name == "MarginalNote" {
			continue
		}
		cp.Children = append(cp.Children, c)
	}
	return cp.TextWith(caTextOpts)
}

func canadaGet(ctx context.Context, rt *Runtime, a Args) (*envelope.Envelope, error) {
	id := strings.ToUpper(strings.TrimSpace(a.Pos[0]))
	if err := match(caActRE, id, "act id (e.g. C-46)"); err != nil {
		return nil, err
	}
	lang := strings.ToLower(a.Flag("lang", "eng"))
	dir := map[string]string{"eng": "eng/acts", "fra": "fra/lois"}[lang]
	if dir == "" {
		return nil, usagef("--lang must be eng or fra")
	}
	path := dir + "/" + id + ".xml"
	c := rt.Client("canada", caPolicy)
	sha := strings.ToLower(a.Flag("revision", ""))
	commitDate := ""
	if sha != "" {
		if !caShaRE.MatchString(sha) {
			return nil, usagef("--revision must be a full 40-character commit SHA")
		}
	} else {
		v := url.Values{}
		v.Set("path", path)
		v.Set("per_page", "1")
		res, err := c.Get(ctx, buildURL(caRepoAPI, []string{"commits"}, v), map[string]string{"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"})
		if err != nil {
			var he *httpx.Error
			if errors.As(err, &he) && he.Code == "rate_limited" {
				e := *he
				e.Message += "; pass --revision <40-char commit sha> to skip the GitHub API commit lookup"
				return nil, &e
			}
			return nil, err
		}
		var commits []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Committer struct {
					Date string `json:"date"`
				} `json:"committer"`
			} `json:"commit"`
		}
		if err := decodeJSON(res.Body, &commits, "canada commits"); err != nil {
			return nil, err
		}
		if len(commits) == 0 || !caShaRE.MatchString(commits[0].SHA) {
			return nil, notFoundf("canada: no commit history for %s", path)
		}
		sha, commitDate = commits[0].SHA, commits[0].Commit.Committer.Date
	}
	res, err := c.Get(ctx, caRaw+"/"+sha+"/"+path, nil)
	if err != nil {
		return nil, err
	}
	root, err := safeparse.ParseXML(res.Body)
	if err != nil {
		return nil, parsef("canada: %v", err)
	}
	if root.Name != "Statute" {
		return nil, parsef("canada: unexpected root <%s>", root.Name)
	}
	ident := root.Child("Identification")
	pit := root.Attr["pit-date"]
	data := map[string]any{
		"act_id": id, "long_title": ident.FindText("LongTitle"), "short_title": ident.FindText("ShortTitle"),
		"consolidated_number": ident.FindText("ConsolidatedNumber"), "pit_date": pit,
		"last_amended_date": root.Attr["lastAmendedDate"], "current_date": root.Attr["current-date"],
		"in_force": root.Attr["in-force"], "source_commit": sha, "source_commit_date": commitDate, "source_path": path,
	}
	env := &envelope.Envelope{
		Country: "CA", Authority: "Department of Justice Canada", Kind: "statute",
		OfficialURL: "https://laws-lois.justice.gc.ca/" + map[string]string{"eng": "eng/acts/", "fra": "fra/lois/"}[lang] + id + "/",
		Language:    map[string]string{"eng": "en", "fra": "fr"}[lang],
		Citation:    ident.FindText("ShortTitle") + ", " + map[string]string{"eng": "RSC/SC ", "fra": "LRC/LC "}[lang] + id,
		Version:     "pit-date:" + pit + " commit:" + sha, EffectiveDate: pit, RightsNotice: caRights,
		Caveats: []string{"Federal law only; no provincial or territorial coverage.",
			"Consolidated text pinned to the cited repository commit; English and French versions are equally authoritative."},
	}
	body := root.Child("Body")
	sections := body.FindAll("Section", 0)
	if sec := a.Flag("section", ""); sec != "" {
		if !caSectionRE.MatchString(sec) {
			return nil, usagef("invalid --section %q", sec)
		}
		for _, s := range sections {
			if strings.TrimSpace(s.Child("Label").AllText()) == sec {
				data["section"] = sec
				data["marginal_note"] = s.Child("MarginalNote").AllText()
				data["text"] = clip(sectionText(s), &env.Caveats, "text")
				env.Kind = "statute_section"
				env.Citation += ", s " + sec
				if d := s.Attr["inforce-start-date"]; d != "" {
					env.EffectiveDate = d
				}
				env.Data = data
				return env, nil
			}
		}
		return nil, notFoundf("canada: section %s not found in %s", sec, id)
	}
	toc := []map[string]string{}
	for _, s := range sections {
		toc = append(toc, map[string]string{"label": s.Child("Label").AllText(), "marginal_note": s.Child("MarginalNote").AllText()})
	}
	data["section_count"] = len(toc)
	data["sections"] = toc
	env.Data = data
	return env, nil
}
