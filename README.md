# pill-legal

Read-only command-line access to official legal data services in 16 national
jurisdictions, EU law, World Bank *Women, Business and the Law* indicators for
190 economies, and global LEI identity records. It is a single static
binary built only from the Go standard library (no third-party modules), and
is MIT licensed.

Every command prints one JSON envelope on stdout:

```json
{
  "country": "JP",
  "authority": "Digital Agency — e-Gov Laws",
  "kind": "statute",
  "official_url": "https://laws.e-gov.go.jp/law/321CONSTITUTION",
  "language": "ja",
  "citation": "日本国憲法（昭和二十一年憲法）",
  "version": "321CONSTITUTION_19470503_000000000000000",
  "effective_date": "1947-05-03",
  "retrieved_at": "2026-12-19T08:00:00Z",
  "rights_notice": "…",
  "caveats": ["…"],
  "data": {}
}
```

Failures print `{"error":{"code","message","command","http_status","retry_after_seconds"}}`
on stderr and exit non-zero: `1` internal error (for example an unwritable
cache directory), `2` usage, `3` network or policy, `4` upstream refusal (403,
429, challenge, empty 202, exhausted API quota), `5` parse or size limit,
`6` not found.

## Install

Download the archive for your platform from the
[releases page](https://github.com/pill-tech/pill-legal-cli/releases), verify it
against `SHA256SUMS.txt`, and put `pill-legal/pill-legal` on your `PATH`.

```sh
sha256sum -c SHA256SUMS.txt --ignore-missing
tar -xzf pill-legal-v0.1.0-linux-x86_64.tar.gz
./pill-legal/pill-legal --version
```

Build from source with Go 1.24 or newer: `CGO_ENABLED=0 go build ./cmd/pill-legal`.

## Commands

| Group | Commands | Source |
|---|---|---|
| `gleif` | `lookup <lei>` · `search <query> [--country ISO2] [--limit N]` | GLEIF LEI API (CC0) |
| `wbl` | `economies` · `score <economy-or-ISO3> [--topic safety…pension]` | World Bank WBL 2026 workbook (CC BY 4.0) |
| `eur-lex` | `celex <celex> [--lang ENG]` · `search <title words> [--limit N]` | EU Publications Office CELLAR SPARQL |
| `eu-national` | `search\|get\|list --country at\|de\|es\|se\|no\|dk\|fi\|pl\|ie …` | National official services, one country per call |
| `uk-leg` | `get <type>/<year>/<number> [--section S]` · `contents <type>/<year>/<number>` | legislation.gov.uk (OGL v3) |
| `canada` | `get <act-id> [--lang eng\|fra] [--section S] [--revision SHA]` | Justice Canada laws-lois-xml (OGL–Canada) |
| `australia` | `get <title-id>` · `search <title words> [--limit N]` | Federal Register of Legislation (CC BY 4.0) |
| `japan` | `get <law-id> [--elm Article_N]` · `search <title> [--limit N]` | e-Gov Laws API v2 |
| `korea` | `search <law name>` · `article <mst> [--jo N] [--branch N] [--ef-yd YYYYMMDD]` | MOLEG OPEN LAW MCP |
| `taiwan` | `search <name> [--limit N]` · `get <law-name-or-pcode>` | MOJ law database (Open Government Data License v1) |
| `uruguay` | `article <law-number> <year> <article>` | IMPO (Uruguay open-data licence) |

`eu-national` capabilities by country:

| Country | `search` | `get <id>` | `list` |
|---|---|---|---|
| `at` Austria (RIS) | title | `NOR40198929` | — |
| `de` Germany | statute titles | `gg [--section "Art 1"]` | federal court decision index |
| `es` Spain (BOE) | title words | `BOE-A-1978-31229 [--section a1]` | — |
| `se` Sweden (SFS) | free text | `2018:218` | — |
| `no` Norway (Lovdata) | — | — | public gazette archive inventory |
| `dk` Denmark (Retsinformation) | — | `2023/1093 [--section 9]` | — |
| `fi` Finland (Finlex) | — | `1999/731 [--section 1] [--lang fin\|swe]` | — |
| `pl` Poland (Sejm ELI) | title | `DU/1997/483` | — |
| `ie` Ireland | — | `2024/1 [--section 1]` (as enacted) | Oireachtas bills |

Examples:

```sh
pill-legal gleif lookup 529900T8BM49AURSDO55
pill-legal eur-lex celex 32016R0679
pill-legal eu-national get --country de gg --section "Art 1"
pill-legal uk-leg get ukpga/2010/15 --section 1
pill-legal korea search 대한민국헌법
pill-legal uruguay article 18331 2008 1
```

## Data, rights and limits

- The MIT licence covers this code only. Each response's `rights_notice`
  states the provider's terms; the tool fetches on demand and never bundles
  or republishes a corpus.
- Requests are rate-limited per origin (default one in flight, 5 s apart),
  honor `Retry-After`, and stop on 403/429/challenges without retrying.
- Bulk files are cached in `$XDG_CACHE_HOME/pill-legal` (or your OS cache dir).
  Per-origin rate-limit state lives in
  `$XDG_CACHE_HOME/pill-legal/ratelimit/<origin>.json` (last reserved start and
  any provider cool-down, capped at one hour) with a short-lived
  `<origin>.lock`; deleting the directory resets it.
- See [SECURITY.md](SECURITY.md) for every outbound domain and the enforced
  safety boundaries.

Not legal advice. Consolidated and translated texts are informational; consult
each jurisdiction's official gazette for the authoritative version.
