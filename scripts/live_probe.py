#!/usr/bin/env python3
"""Live probe: run the compiled pill-legal binary against every official
endpoint in the verified matrix and assert the parsed identifiers.

Usage: python3 -I scripts/live_probe.py <path-to-pill-legal> [report.json]
Exit status is non-zero if any matrix row fails.
"""
import json
import os
import subprocess
import sys
import tempfile
import time

BIN = sys.argv[1]
REPORT = sys.argv[2] if len(sys.argv) > 2 else None

def dig(obj, path):
    for p in path:
        if isinstance(obj, list):
            obj = obj[int(p)] if int(p) < len(obj) else None
        elif isinstance(obj, dict):
            obj = obj.get(p)
        else:
            return None
    return obj

# (row, matrix, args, [(path, predicate-description, predicate)])
EQ = lambda v: (repr(v), lambda x: x == v)
PREFIX = lambda v: ("startswith " + repr(v), lambda x: isinstance(x, str) and x.startswith(v))
CONTAINS = lambda v: ("contains " + repr(v), lambda x: isinstance(x, str) and v in x)
NONEMPTY = ("non-empty", lambda x: bool(x))
GE = lambda n: (">= %d" % n, lambda x: isinstance(x, (int, float)) and x >= n)

ROWS = [
    ("gleif", True, ["gleif", "lookup", "529900T8BM49AURSDO55"],
     [("data.legal_name", *EQ("Ubisecure Oy")), ("data.lei", *EQ("529900T8BM49AURSDO55")), ("version", *PREFIX("golden-copy:"))]),
    ("women-business-law", True, ["wbl", "economies"],
     [("data.count", "190..200", lambda n: isinstance(n, int) and 190 <= n <= 200), ("version", *EQ("WBL 2026 edition"))]),
    ("eur-lex", True, ["eur-lex", "celex", "32016R0679"],
     [("data.cellar_uri", *CONTAINS("3e485e15")), ("data.title", *CONTAINS("General Data Protection Regulation"))]),
    ("uk-legislation", True, ["uk-leg", "contents", "ukpga/2010/15"],
     [("data.title", *EQ("Equality Act 2010")), ("data.count", *GE(100)), ("data.territorial_extent", *NONEMPTY)]),
    ("european-law/at", True, ["eu-national", "search", "--country", "at", "ABGB", "--limit", "3"],
     [("data.results.0.id", *EQ("NOR40198929")), ("data.results.0.abbreviation", *EQ("ABGB"))]),
    ("european-law/de", True, ["eu-national", "search", "--country", "de", "Grundgesetz für die Bundesrepublik"],
     [("data.results.0.abbreviation", *EQ("gg"))]),
    ("european-law/es", True, ["eu-national", "get", "--country", "es", "BOE-A-1978-31229"],
     [("data.metadata.id", *EQ("BOE-A-1978-31229")), ("data.metadata.title", *CONTAINS("Constitución"))]),
    ("european-law/se", True, ["eu-national", "get", "--country", "se", "2026:2163"],
     [("citation", *EQ("SFS 2026:2163")), ("data.text", *NONEMPTY)]),
    ("european-law/no", True, ["eu-national", "list", "--country", "no"],
     [("data.files", "has lovtidend-avd1-*", lambda fs: isinstance(fs, list) and any(str(f.get("filename", "")).startswith("lovtidend-avd1-") for f in fs))]),
    ("european-law/dk", True, ["eu-national", "get", "--country", "dk", "2023/1093"],
     [("data.accession_number", *EQ("A20230109329")), ("data.paragraph_count", *GE(50))]),
    ("european-law/fi", True, ["eu-national", "get", "--country", "fi", "1999/731"],
     [("data.title", *EQ("Suomen perustuslaki")), ("data.text", *CONTAINS("Suomi on täysivaltainen tasavalta."))]),
    ("european-law/pl", True, ["eu-national", "get", "--country", "pl", "DU/1997/483"],
     [("data.address", *EQ("WDU19970780483"))]),
    ("european-law/ie", True, ["eu-national", "get", "--country", "ie", "2024/1"],
     [("data.title", *CONTAINS("POLICING, SECURITY AND COMMUNITY SAFETY ACT 2024")), ("data.number", *EQ("1"))]),
    ("canada-laws", True, ["canada", "get", "C-46"],
     [("data.consolidated_number", *EQ("C-46")), ("data.short_title", *EQ("Criminal Code")), ("data.source_commit", *NONEMPTY), ("data.pit_date", *NONEMPTY)]),
    ("australia-legislation", True, ["australia", "get", "C2004A03712"],
     [("data.name", *EQ("Privacy Act 1988")), ("version", *EQ("InForce"))]),
    ("japan-laws", True, ["japan", "get", "321CONSTITUTION"],
     [("data.law_id", *EQ("321CONSTITUTION")), ("data.title", *EQ("日本国憲法")), ("data.promulgation_date", *EQ("1946-11-03"))]),
    ("korea-law", True, ["korea", "search", "대한민국헌법"],
     [("data.results.0.mst", *EQ("61603")), ("data.results.0.name", *EQ("대한민국헌법"))]),
    ("taiwan-laws", True, ["taiwan", "get", "中華民國憲法"],
     [("data.name", *EQ("中華民國憲法")), ("data.pcode", *EQ("A0000001")), ("version", *PREFIX("UpdateDate:"))]),
    ("uruguay-impo", True, ["uruguay", "article", "18331", "2008", "1"],
     [("data.law_number", *EQ("18331")), ("data.text", *CONTAINS("protección de datos personales"))]),
    # Additional command paths (not matrix rows; reported, also must pass).
    ("gleif search", False, ["gleif", "search", "Ubisecure", "--country", "FI", "--limit", "3"],
     [("data.results.0.lei", *EQ("529900T8BM49AURSDO55"))]),
    ("wbl score", False, ["wbl", "score", "KEN", "--topic", "work"], [("data.economy", *EQ("Kenya"))]),
    ("eur-lex search", False, ["eur-lex", "search", "general data protection regulation", "--limit", "3"], [("data.results.0.celex", *NONEMPTY)]),
    ("uk-leg section", False, ["uk-leg", "get", "ukpga/2010/15", "--section", "1"], [("data.text", *CONTAINS("socio-economic"))]),
    ("at get", False, ["eu-national", "get", "--country", "at", "NOR12017691"], [("data.text", *NONEMPTY)]),
    ("de get", False, ["eu-national", "get", "--country", "de", "gg", "--section", "Art 1"], [("data.text", *CONTAINS("Würde des Menschen"))]),
    ("de courts", False, ["eu-national", "list", "--country", "de", "--limit", "3"], [("data.results.0.court", *NONEMPTY)]),
    ("es section", False, ["eu-national", "get", "--country", "es", "BOE-A-1978-31229", "--section", "a1"], [("data.text", *CONTAINS("España"))]),
    ("se search", False, ["eu-national", "search", "--country", "se", "dataskydd", "--limit", "2"], [("data.results.0.sfs", *NONEMPTY)]),
    ("pl search", False, ["eu-national", "search", "--country", "pl", "konstytucja", "--limit", "2"], [("data.results.0.eli", *NONEMPTY)]),
    ("ie bills", False, ["eu-national", "list", "--country", "ie", "--limit", "2"], [("data.results.0.text_status", *EQ("bill"))]),
    ("au search", False, ["australia", "search", "Privacy", "--limit", "3"], [("data.results.0.title_id", *NONEMPTY)]),
    ("japan elm", False, ["japan", "get", "345AC0000000048", "--elm", "Article_13"], [("data.text", *CONTAINS("第十三条"))]),
    ("japan search", False, ["japan", "search", "著作権", "--limit", "2"], [("data.results.0.law_id", *NONEMPTY)]),
    ("korea article", False, ["korea", "article", "61603", "--jo", "1", "--ef-yd", "19880225"], [("data.result", *NONEMPTY)]),
    ("canada section enumerators", False, ["canada", "get", "C-46", "--section", "2"], [("data.text", *CONTAINS("(a)"))]),
    ("eur-lex lang EST", False, ["eur-lex", "celex", "32016R0679", "--lang", "EST"],
     [("official_url", *CONTAINS("/ET/")), ("language", *EQ("et"))]),
    ("taiwan search", False, ["taiwan", "search", "憲法", "--limit", "3"], [("data.results.0.name", *NONEMPTY)]),
]

ENVELOPE = ["country", "authority", "kind", "official_url", "language", "citation", "version",
            "effective_date", "retrieved_at", "rights_notice", "caveats", "data"]

def main():
    cache = tempfile.mkdtemp(prefix="pill-legal-cache-")
    env = dict(os.environ, XDG_CACHE_HOME=cache)
    results, failed_matrix, failed_extra = [], 0, 0
    for name, matrix, args, checks in ROWS:
        t0 = time.time()
        p = subprocess.run([BIN] + args, capture_output=True, env=env, timeout=600)
        dt = round(time.time() - t0, 1)
        row = {"row": name, "matrix": matrix, "args": args, "exit": p.returncode, "seconds": dt, "checks": []}
        ok = p.returncode == 0
        if ok:
            try:
                out = json.loads(p.stdout)
            except Exception as e:  # noqa: BLE001
                ok, out = False, None
                row["error"] = "stdout is not JSON: %s" % e
            if out is not None:
                missing = [k for k in ENVELOPE if k not in out]
                if missing or len(out) != len(ENVELOPE):
                    ok = False
                    row["error"] = "envelope keys wrong: missing %s" % missing
                if not str(out.get("official_url", "")).startswith("https://"):
                    ok = False
                    row["error"] = "official_url not https"
                for path, desc, pred in checks:
                    val = dig(out, path.split("."))
                    good = pred(val)
                    shown = val if not isinstance(val, str) else val[:120]
                    row["checks"].append({"path": path, "expect": desc, "got": shown, "ok": good})
                    ok = ok and good
                row["retrieved_at"] = out.get("retrieved_at")
                row["version"] = out.get("version")
        else:
            row["stderr"] = p.stderr.decode("utf-8", "replace")[:600]
        row["ok"] = ok
        if not ok:
            if matrix:
                failed_matrix += 1
            else:
                failed_extra += 1
        results.append(row)
        status = "PASS" if ok else "FAIL"
        got = "; ".join("%s=%r" % (c["path"], c["got"]) for c in row["checks"][:2]) or row.get("stderr", row.get("error", ""))[:200]
        print("%s %-22s %5.1fs %s" % (status, name, dt, got), flush=True)
    matrix_rows = sum(1 for r in ROWS if r[1])
    summary = {"matrix_rows": matrix_rows, "matrix_failed": failed_matrix, "extra_rows": len(ROWS) - matrix_rows,
               "extra_failed": failed_extra, "results": results}
    print("SUMMARY matrix %d/%d pass, extra %d/%d pass" % (matrix_rows - failed_matrix, matrix_rows,
          len(ROWS) - matrix_rows - failed_extra, len(ROWS) - matrix_rows))
    if REPORT:
        with open(REPORT, "w", encoding="utf-8") as f:
            json.dump(summary, f, ensure_ascii=False, indent=1)
    sys.exit(1 if (failed_matrix or failed_extra) else 0)

if __name__ == "__main__":
    main()
