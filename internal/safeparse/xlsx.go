package safeparse

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// MaxXLSXCells bounds the cells (including blank padding) a sheet may expand
// into, and MaxXLSXRow the highest row index honored.
const (
	MaxXLSXCells = 2_000_000
	MaxXLSXRow   = 1_048_576
)

// Sheet is a read-only grid of cell strings. Formulas are never evaluated:
// only the cached value <v> (or inline/shared string) written by the producer
// is read, and <f> elements are ignored.
type Sheet struct {
	Name string
	Rows [][]string
}

// XLSX is a parsed workbook index.
type XLSX struct {
	z       *Zip
	shared  []string
	sheets  []string          // sheet names in workbook order
	targets map[string]string // sheet name -> zip path
}

// OpenXLSX reads the workbook, its relationships and the shared strings.
// Macro parts (vbaProject.bin) are never opened.
func OpenXLSX(data []byte) (*XLSX, error) {
	z, err := OpenZip(data)
	if err != nil {
		return nil, err
	}
	wbData, err := z.Read("xl/workbook.xml")
	if err != nil {
		return nil, err
	}
	wb, err := ParseXML(wbData)
	if err != nil {
		return nil, err
	}
	relData, err := z.Read("xl/_rels/workbook.xml.rels")
	if err != nil {
		return nil, err
	}
	rels, err := ParseXML(relData)
	if err != nil {
		return nil, err
	}
	relTarget := map[string]string{}
	for _, r := range rels.FindAll("Relationship", 0) {
		t := r.Attr["Target"]
		if strings.HasPrefix(t, "/") {
			t = strings.TrimPrefix(t, "/")
		} else {
			t = path.Clean(path.Join("xl", t))
		}
		relTarget[r.Attr["Id"]] = t
	}
	x := &XLSX{z: z, targets: map[string]string{}}
	for _, s := range wb.FindAll("sheet", 0) {
		name := s.Attr["name"]
		id := s.Attr["id"] // r:id, namespace prefix dropped by ParseXML
		t, ok := relTarget[id]
		if !ok || !strings.HasPrefix(t, "xl/worksheets/") {
			continue
		}
		x.sheets = append(x.sheets, name)
		x.targets[name] = t
	}
	if ss, err := z.Read("xl/sharedStrings.xml"); err == nil {
		root, err := ParseXML(ss)
		if err != nil {
			return nil, err
		}
		for _, si := range root.Elements() {
			if si.Name != "si" {
				continue
			}
			x.shared = append(x.shared, siText(si))
		}
	}
	return x, nil
}

// siText concatenates <t> runs, skipping phonetic <rPh> guides.
func siText(si *Node) string {
	var b strings.Builder
	var walk func(*Node)
	walk = func(n *Node) {
		if n.Name == "rPh" || n.Name == "phoneticPr" {
			return
		}
		if n.Name == "t" {
			b.WriteString(n.Text)
			return
		}
		for _, c := range n.Elements() {
			walk(c)
		}
	}
	walk(si)
	return b.String()
}

// SheetNames lists worksheet names in workbook order.
func (x *XLSX) SheetNames() []string { return append([]string(nil), x.sheets...) }

// Sheet reads one worksheet by name.
func (x *XLSX) Sheet(name string) (*Sheet, error) {
	t, ok := x.targets[name]
	if !ok {
		return nil, fmt.Errorf("safeparse: worksheet %q not found", name)
	}
	data, err := x.z.Read(t)
	if err != nil {
		return nil, err
	}
	root, err := ParseXML(data)
	if err != nil {
		return nil, err
	}
	sd := root.Find("sheetData")
	sh := &Sheet{Name: name}
	if sd == nil {
		return sh, nil
	}
	cellsAllocated := 0
	for _, row := range sd.Elements() {
		if row.Name != "row" {
			continue
		}
		ri := len(sh.Rows) + 1
		if r, err := strconv.Atoi(row.Attr["r"]); err == nil && r > 0 {
			ri = r
		}
		if ri > MaxXLSXRow || ri < len(sh.Rows) {
			return nil, fmt.Errorf("%w: xlsx row index %d", ErrLimit, ri)
		}
		cellsAllocated += ri - len(sh.Rows) // nil row headers count toward the cap
		for len(sh.Rows) < ri {
			sh.Rows = append(sh.Rows, nil)
		}
		var cells []string
		next := 0
		for _, c := range row.Elements() {
			if c.Name != "c" {
				continue
			}
			col := next
			if ref := c.Attr["r"]; ref != "" {
				if ci, ok := colIndex(ref); ok {
					col = ci
				}
			}
			if col > 16384 || col < next {
				return nil, fmt.Errorf("%w: xlsx column order", ErrLimit)
			}
			cellsAllocated += col + 1 - len(cells)
			if cellsAllocated > MaxXLSXCells {
				return nil, fmt.Errorf("%w: xlsx sheet exceeds %d cells", ErrLimit, MaxXLSXCells)
			}
			for len(cells) <= col {
				cells = append(cells, "")
			}
			cells[col] = x.cellValue(c)
			next = col + 1
		}
		sh.Rows[ri-1] = cells
	}
	return sh, nil
}

func (x *XLSX) cellValue(c *Node) string {
	switch c.Attr["t"] {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(c.Child("v").AllText()))
		if err != nil || i < 0 || i >= len(x.shared) {
			return ""
		}
		return x.shared[i]
	case "inlineStr":
		if is := c.Child("is"); is != nil {
			return siText(is)
		}
		return ""
	default: // n, b, e, str (cached formula result), d
		if v := c.Child("v"); v != nil {
			return v.Text
		}
		return ""
	}
}

// colIndex converts "AB12" to the zero-based column index of "AB".
func colIndex(ref string) (int, bool) {
	n := 0
	i := 0
	for ; i < len(ref); i++ {
		ch := ref[i]
		if ch >= 'A' && ch <= 'Z' {
			n = n*26 + int(ch-'A'+1)
			if n > 16384 {
				return 0, false
			}
			continue
		}
		break
	}
	if i == 0 {
		return 0, false
	}
	return n - 1, true
}

// Latin1ToUTF8 decodes ISO-8859-1 bytes (each byte is one code point).
func Latin1ToUTF8(b []byte) []byte {
	ascii := true
	for _, c := range b {
		if c >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return b
	}
	var sb strings.Builder
	sb.Grow(len(b) + len(b)/4)
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	return []byte(sb.String())
}
