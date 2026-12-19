# Security policy

`pill-legal` is a read-only client for official legal data services. This
document lists every network destination, what is sent, and the safety
boundaries the binary enforces.

## Reporting a vulnerability

Report privately through GitHub Security Advisories on
`pill-tech/pill-legal-cli` ("Report a vulnerability"). Please do not open a
public issue for security problems.

## Outbound domains

Each command group may contact only its listed hosts, over HTTPS on port 443.
The list is compiled into the binary; no flag, environment variable or config
file can add a host.

| Command group | Hosts | Methods |
|---|---|---|
| `gleif` | `api.gleif.org` | GET |
| `wbl` | `wbl.worldbank.org` | GET |
| `eur-lex` | `publications.europa.eu` | GET |
| `eu-national --country at` | `data.bka.gv.at`, `ogd.ris.bka.gv.at` | GET |
| `eu-national --country de` | `www.gesetze-im-internet.de`, `www.rechtsprechung-im-internet.de` | GET |
| `eu-national --country es` | `www.boe.es` | GET |
| `eu-national --country se` | `data.riksdagen.se` | GET |
| `eu-national --country no` | `api.lovdata.no` | GET |
| `eu-national --country dk` | `www.retsinformation.dk` | GET |
| `eu-national --country fi` | `opendata.finlex.fi` | GET |
| `eu-national --country pl` | `api.sejm.gov.pl` | GET |
| `eu-national --country ie` | `www.irishstatutebook.ie`, `api.oireachtas.ie` | GET |
| `uk-leg` | `www.legislation.gov.uk` | GET |
| `canada` | `api.github.com` (commit pin lookup), `raw.githubusercontent.com` | GET |
| `australia` | `api.prod.legislation.gov.au` | GET |
| `japan` | `laws.e-gov.go.jp` | GET |
| `korea` | `www.law.go.kr` | POST to `https://www.law.go.kr/lawmcp` only |
| `taiwan` | `law.moj.gov.tw` | GET |
| `uruguay` | `www.impo.com.uy` | GET |

## What is sent

- Only the identifiers and search terms you pass on the command line
  (LEIs, CELEX numbers, statute numbers, title words), plus a fixed
  `User-Agent: pill-legal/<version> (+https://github.com/pill-tech/pill-legal-cli)`.
- No cookies, credentials, API keys, telemetry, analytics or crash reports.
- No request body is sent except the Korea MCP JSON-RPC messages, which contain
  only the `initialize` handshake and an allowlisted tool call.

## Enforced boundaries

- **Read-only.** HTTP GET everywhere. The single exception is JSON-RPC POST
  to the exact URL `https://www.law.go.kr/lawmcp`, which always performs the
  MCP `initialize` handshake first and can call only `search_law_name` and
  `get_article`. Every other tool name is refused before a request is made.
- **Host allowlist** checked when a URL is built and again on every redirect
  (`CheckRedirect`). Cross-host redirects, non-HTTPS URLs, non-443 ports,
  URL credentials and IP-literal hosts are refused. At most 3 same-host
  redirects are followed. Environment proxies (`HTTPS_PROXY`) are ignored.
- **Public addresses only.** The dialer checks the resolved socket address and
  refuses loopback, private, link-local, CGNAT, multicast, documentation and
  cloud metadata ranges (including `169.254.169.254` and `fd00:ec2::254`).
  Addresses in the NAT64 prefix `64:ff9b::/96` are judged by their embedded
  IPv4 address. A POST never follows a redirect.
- **No arbitrary inputs reach providers.** There is no URL flag, no raw SPARQL,
  OData or Lucene input, no shell execution, and no plugin loading. All
  identifiers are validated against strict patterns; free-text terms are
  length-limited, control characters are refused, and they are placed only
  into URL-encoded parameters or escaped literals.
- **Rate limits.** One in-flight request per origin and at least 5 seconds
  between request starts by default (GLEIF: 1 second, the published 60/min;
  legislation.gov.uk: 5 seconds per robots.txt; Korea MCP: 2 seconds between
  handshake messages). State is shared across concurrent processes through
  `$XDG_CACHE_HOME/pill-legal/ratelimit/<origin>.json`: each call briefly
  takes `<origin>.lock` (a `pid:nonce` token, removed only by its owner and
  treated as stale after 10 seconds), reserves its start slot, and releases
  the lock before waiting or sending. `Retry-After` (and GitHub's
  `X-RateLimit-Reset` on an exhausted quota) is honored and capped at one
  hour; HTTP 403, 429, bot challenges and empty 202 responses fail closed with
  no retry or bypass. The only retry is a single, rate-limited repeat of a GET
  whose connection was reset or closed before a response arrived, dialed over
  IPv4 (never a
  POST, never an HTTP status). Interrupt, SIGTERM and SIGHUP cancel cleanly.
- **Parser caps.** Responses ≤ 64 MiB on the wire and ≤ 128 MiB after gzip,
  with a 200× expansion-ratio guard. ZIP archives: ≤ 2,000 entries,
  ≤ 128 MiB expanded in total, ratio guard per entry, path-traversal names
  refused. XML: Go `encoding/xml` in strict mode (≤ 1,000,000 nodes; the large
  German court index is streamed element by element under the same rules) with no entity map (no DTD
  fetching, no external or custom entities, `<!ENTITY>` declarations refused),
  depth ≤ 256. XLSX: only workbook, relationships, shared strings and
  worksheet XML are read; formulas are never evaluated and macros are never
  opened.
- **Cache.** Bulk downloads (WBL workbook, Taiwan law archive, German indexes)
  live under `$XDG_CACHE_HOME/pill-legal` (or the OS user cache dir) with
  0700 directories, 0600 files, SHA-256 integrity checks and atomic renames.

## Rights boundaries

The MIT licence covers only this program's code. Every provider's data keeps
its own terms, and each response carries a `rights_notice` with them. The
tool fetches on demand; it does not bundle, mirror, republish or train on
any corpus, and it implies no government endorsement. Where only statutory
text is exempt from copyright (DE, DK, FI, PL, JP, KR), only that text and
source pointers are returned; editorial commentary is excluded where the
source marks it. World Bank WBL scores are comparative indicators and are
labelled as such, never as statutory citations.
