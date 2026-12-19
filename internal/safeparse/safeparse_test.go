package safeparse

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func mkzip(t *testing.T, files map[string][]byte, method uint16) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, data := range files {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		f.Write(data)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestZipEntryCap(t *testing.T) {
	files := map[string][]byte{}
	for i := 0; i <= MaxZipEntries; i++ {
		files[fmt.Sprintf("f%d.txt", i)] = []byte("x")
	}
	if _, err := OpenZip(mkzip(t, files, zip.Store)); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected entry cap, got %v", err)
	}
}

func TestZipBombRatio(t *testing.T) {
	data := mkzip(t, map[string][]byte{"bomb.json": bytes.Repeat([]byte("A"), 20<<20)}, zip.Deflate)
	z, err := OpenZip(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := z.Read("bomb.json"); !errors.Is(err, ErrLimit) {
		t.Fatalf("expected ratio guard, got %v", err)
	}
}

func TestZipUnsafeNames(t *testing.T) {
	for _, n := range []string{"../evil", "/abs", "a\\b"} {
		if _, err := OpenZip(mkzip(t, map[string][]byte{n: []byte("x")}, zip.Store)); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
}

func TestZipRead(t *testing.T) {
	z, err := OpenZip(mkzip(t, map[string][]byte{"ChLaw.json": []byte(`{"a":1}`)}, zip.Deflate))
	if err != nil {
		t.Fatal(err)
	}
	b, err := z.Read("ChLaw.json")
	if err != nil || string(b) != `{"a":1}` {
		t.Fatalf("%v %q", err, b)
	}
	if _, err := z.Read("missing"); err == nil {
		t.Fatal("missing entry read")
	}
}

func TestXMLRejectsEntities(t *testing.T) {
	docs := []string{
		`<?xml version="1.0"?><!DOCTYPE r [<!ENTITY x SYSTEM "file:///etc/passwd">]><r>&x;</r>`,
		`<?xml version="1.0"?><!DOCTYPE r [<!ENTITY a "aaaa"><!ENTITY b "&a;&a;">]><r>&b;</r>`,
		`<r>&nbsp;</r>`,
		`<r><a></r>`,
		`<r></r><r2/>`,
		`<r>`,
	}
	for _, d := range docs {
		if _, err := ParseXML([]byte(d)); err == nil {
			t.Errorf("accepted: %s", d)
		}
	}
}

func TestXMLDepthCap(t *testing.T) {
	d := strings.Repeat("<a>", MaxXMLDepth+1) + strings.Repeat("</a>", MaxXMLDepth+1)
	if _, err := ParseXML([]byte(d)); !errors.Is(err, ErrLimit) {
		t.Fatalf("depth cap: %v", err)
	}
}

func TestXMLTreeAndText(t *testing.T) {
	root, err := ParseXML([]byte("\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\"?><Act xmlns=\"urn:x\" id=\"1\"><Title>Equality <b>Act</b> 2010</Title><Sec n=\"1\">One &amp; two</Sec><Sec n=\"2\">Three</Sec></Act>"))
	if err != nil {
		t.Fatal(err)
	}
	if root.Name != "Act" || root.Attr["id"] != "1" {
		t.Fatalf("root %+v", root)
	}
	if got := root.FindText("Title"); got != "Equality Act 2010" {
		t.Fatalf("title %q", got)
	}
	if n := len(root.FindAll("Sec", 0)); n != 2 {
		t.Fatalf("secs %d", n)
	}
	if root.FindAll("Sec", 0)[0].AllText() != "One & two" {
		t.Fatal("entity decode")
	}
}

func TestXMLLatin1Charset(t *testing.T) {
	doc := append([]byte(`<?xml version="1.0" encoding="ISO-8859-1"?><r>Ley de Protecci`), 0xf3, 'n', '<', '/', 'r', '>')
	root, err := ParseXML(doc)
	if err != nil {
		t.Fatal(err)
	}
	if root.AllText() != "Ley de Protección" {
		t.Fatalf("%q", root.AllText())
	}
	if _, err := ParseXML([]byte(`<?xml version="1.0" encoding="EBCDIC"?><r/>`)); err == nil {
		t.Fatal("unknown charset accepted")
	}
}

func TestLatin1ToUTF8(t *testing.T) {
	in := []byte{'n', 0xfa, 'm', 'e', 'r', 'o', ' ', 0xd1, 0xe1}
	if got := string(Latin1ToUTF8(in)); got != "número Ñá" {
		t.Fatalf("%q", got)
	}
	if got := string(Latin1ToUTF8([]byte("ascii"))); got != "ascii" {
		t.Fatal(got)
	}
}

func TestXLSX(t *testing.T) {
	files := map[string][]byte{
		"xl/workbook.xml":            []byte(`<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Intro" sheetId="1" r:id="rId1"/><sheet name="WBL Economy Scores" sheetId="2" r:id="rId2"/></sheets></workbook>`),
		"xl/_rels/workbook.xml.rels": []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="ws" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="ws" Target="/xl/worksheets/sheet2.xml"/><Relationship Id="rId3" Type="ss" Target="sharedStrings.xml"/></Relationships>`),
		"xl/sharedStrings.xml":       []byte(`<?xml version="1.0"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Economy</t></si><si><r><t>Sco</t></r><r><t>re</t></r></si><si><t>Kenya</t><rPh><t>ケニア</t></rPh></si></sst>`),
		"xl/worksheets/sheet1.xml":   []byte(`<worksheet><sheetData/></worksheet>`),
		"xl/worksheets/sheet2.xml": []byte(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
			`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row>` +
			`<row r="3"><c r="A3" t="s"><v>2</v></c><c r="B3" t="inlineStr"><is><t>KEN</t></is></c><c r="C3"><f>HYPERLINK("http://evil")+1</f><v>81.25</v></c></row>` +
			`</sheetData></worksheet>`),
		"xl/vbaProject.bin": []byte("macro"),
	}
	x, err := OpenXLSX(mkzip(t, files, zip.Deflate))
	if err != nil {
		t.Fatal(err)
	}
	if n := x.SheetNames(); len(n) != 2 || n[1] != "WBL Economy Scores" {
		t.Fatalf("sheets %v", n)
	}
	sh, err := x.Sheet("WBL Economy Scores")
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Rows) != 3 || sh.Rows[0][0] != "Economy" || sh.Rows[0][2] != "Score" || sh.Rows[1] != nil {
		t.Fatalf("rows %q", sh.Rows)
	}
	if r := sh.Rows[2]; r[0] != "Kenya" || r[1] != "KEN" || r[2] != "81.25" {
		t.Fatalf("row3 %q (formula must not be evaluated; cached value only)", r)
	}
	if _, err := x.Sheet("Nope"); err == nil {
		t.Fatal("missing sheet")
	}
}

func TestColIndex(t *testing.T) {
	for ref, want := range map[string]int{"A1": 0, "Z9": 25, "AA1": 26, "AB12": 27} {
		if got, ok := colIndex(ref); !ok || got != want {
			t.Errorf("%s -> %d", ref, got)
		}
	}
	if _, ok := colIndex("12"); ok {
		t.Error("digits only accepted")
	}
}

func TestXLSXCellCap(t *testing.T) {
	var rows strings.Builder
	for r := 1; r <= 130; r++ {
		fmt.Fprintf(&rows, `<row r="%d"><c r="XFD%d"><v>1</v></c></row>`, r, r)
	}
	files := map[string][]byte{
		"xl/workbook.xml":            []byte(`<workbook xmlns:r="r"><sheets><sheet name="S" sheetId="1" r:id="rId1"/></sheets></workbook>`),
		"xl/_rels/workbook.xml.rels": []byte(`<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`),
		"xl/worksheets/sheet1.xml":   []byte(`<worksheet><sheetData>` + rows.String() + `</sheetData></worksheet>`),
	}
	x, err := OpenXLSX(mkzip(t, files, zip.Deflate))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.Sheet("S"); !errors.Is(err, ErrLimit) {
		t.Fatalf("sparse far-column sheet not capped: %v", err)
	}
	big := map[string][]byte{}
	for k, v := range files {
		big[k] = v
	}
	big["xl/worksheets/sheet1.xml"] = []byte(`<worksheet><sheetData><row r="2000000"><c r="A2000000"><v>1</v></c></row></sheetData></worksheet>`)
	x, _ = OpenXLSX(mkzip(t, big, zip.Deflate))
	if _, err := x.Sheet("S"); !errors.Is(err, ErrLimit) {
		t.Fatalf("huge row index not capped: %v", err)
	}
}

func TestStreamElements(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><items>`)
	for i := 0; i < 1200; i++ {
		fmt.Fprintf(&b, `<item><gericht>BGH</gericht><aktenzeichen>X %d</aktenzeichen><n><deep>%d</deep></n></item>`, i, i)
	}
	b.WriteString(`</items>`)
	var got []string
	err := StreamElements([]byte(b.String()), "item", func(n *Node) bool {
		got = append(got, n.FindText("aktenzeichen"))
		return true
	})
	if err != nil || len(got) != 1200 || got[1199] != "X 1199" {
		t.Fatalf("%v %d", err, len(got))
	}
	n := 0
	StreamElements([]byte(b.String()), "item", func(*Node) bool { n++; return n < 3 })
	if n != 3 {
		t.Fatal("early stop ignored")
	}
	for _, bad := range []string{`<!DOCTYPE r [<!ENTITY x "y">]><items><item>&x;</item></items>`, `<items><item>`, `<items><item>&nbsp;</item></items>`} {
		if err := StreamElements([]byte(bad), "item", func(*Node) bool { return true }); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
