package cli

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/pill-tech/pill-legal-cli/internal/providers"
)

func runCLI(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := Main("0.1.0", args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestVersionAndHelp(t *testing.T) {
	if code, out, _ := runCLI("--version"); code != 0 || out != "0.1.0\n" {
		t.Fatalf("version: %d %q", code, out)
	}
	code, out, _ := runCLI("--help")
	if code != 0 {
		t.Fatal(code)
	}
	for _, g := range []string{"gleif", "wbl", "eur-lex", "eu-national", "uk-leg", "canada", "australia", "japan", "korea", "taiwan", "uruguay"} {
		if !strings.Contains(out, "pill-legal "+g+" ") {
			t.Errorf("help lacks %s", g)
		}
	}
}

func TestElevenGroups(t *testing.T) {
	groups := map[string]bool{}
	for _, c := range providers.Registry() {
		groups[c.Group] = true
	}
	var g []string
	for k := range groups {
		g = append(g, k)
	}
	sort.Strings(g)
	want := "australia canada eu-national eur-lex gleif japan korea taiwan uk-leg uruguay wbl"
	if strings.Join(g, " ") != want {
		t.Fatalf("groups %v", g)
	}
}

func TestUsageErrorsAreStructured(t *testing.T) {
	cases := [][]string{
		{"nope"},
		{"gleif"},
		{"gleif", "lookup"},
		{"gleif", "lookup", "a", "b"},
		{"gleif", "lookup", "X", "--url", "https://evil"},
		{"gleif", "search", "x", "--limit", "0"},
		{"gleif", "search", "x", "--limit"},
		{"gleif", "search", "x", "--limit", "1", "--limit", "2"},
		{"eu-national", "get", "2023/1093"},
		{"eu-national", "get", "--country", "at,de", "x"},
		{"uk-leg", "get", "-x"},
	}
	for _, c := range cases {
		code, out, errOut := runCLI(c...)
		if code != ExitUsage || out != "" {
			t.Errorf("%v: code %d out %q", c, code, out)
			continue
		}
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(errOut), &e); err != nil || e.Error.Code != "usage" || e.Error.Message == "" {
			t.Errorf("%v: stderr not structured: %q", c, errOut)
		}
	}
}

func TestParseArgsInterspersed(t *testing.T) {
	var cmd providers.Command
	for _, c := range providers.Registry() {
		if c.Group == "eu-national" && c.Name == "get" {
			cmd = c
		}
	}
	a, err := parseArgs(cmd, []string{"--country=de", "gg", "--section", "Art 1"})
	if err != nil || a.Flags["country"] != "de" || a.Flags["section"] != "Art 1" || len(a.Pos) != 1 || a.Pos[0] != "gg" {
		t.Fatalf("%+v %v", a, err)
	}
	a, err = parseArgs(cmd, []string{"--country", "de", "--", "--weird"})
	if err != nil || a.Pos[0] != "--weird" {
		t.Fatalf("%+v %v", a, err)
	}
}

// TestNoForbiddenImports enforces the zero-shell, single-network-client rule
// at the source level.
func TestNoForbiddenImports(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		inHTTPX := strings.Contains(filepath.ToSlash(p), "internal/httpx/")
		isTest := strings.HasSuffix(p, "_test.go")
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			switch {
			case path == "os/exec" || path == "plugin" || path == "unsafe" || path == "net/rpc" || path == "net/smtp":
				t.Errorf("%s imports forbidden %s", p, path)
			case path == "net/http" && !inHTTPX && !isTest:
				t.Errorf("%s imports net/http outside internal/httpx", p)
			case !strings.Contains(path, ".") || strings.HasPrefix(path, "github.com/pill-tech/pill-legal-cli/"):
			default:
				t.Errorf("%s imports third-party module %s", p, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mod), "require") {
		t.Fatal("go.mod must not require any module")
	}
}
