package safeparse

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	MaxXMLBytes = 128 << 20
	MaxXMLDepth = 256
	MaxXMLNodes = 1_000_000
)

// TextNode is the Name of character-data children, kept in document order.
const TextNode = "#text"

// Node is a minimal element tree. Name is the local name (namespace dropped).
type Node struct {
	Name     string
	Space    string
	Attr     map[string]string
	Children []*Node
	// Text is the element's own character data, in document order, with
	// child text excluded.
	Text   string
	Parent *Node
}

// NewDecoder returns an encoding/xml decoder that is strict and expands no
// entities beyond the five XML built-ins (Entity is nil). encoding/xml never
// fetches DTDs or external entities.
func NewDecoder(r io.Reader) *xml.Decoder {
	d := xml.NewDecoder(r)
	d.Strict = true
	d.Entity = nil
	d.CharsetReader = charsetReader
	return d
}

func charsetReader(label string, in io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "utf-8", "utf8", "us-ascii", "ascii":
		return in, nil
	case "iso-8859-1", "iso8859-1", "latin1", "latin-1", "l1":
		b, err := io.ReadAll(io.LimitReader(in, MaxXMLBytes+1))
		if err != nil {
			return nil, err
		}
		if len(b) > MaxXMLBytes {
			return nil, ErrLimit
		}
		return bytes.NewReader(Latin1ToUTF8(b)), nil
	}
	return nil, fmt.Errorf("safeparse: unsupported XML charset %q", label)
}

// ParseXML parses a document into a Node tree under depth/node/size caps.
func ParseXML(data []byte) (*Node, error) {
	if len(data) > MaxXMLBytes {
		return nil, ErrLimit
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	d := NewDecoder(bytes.NewReader(data))
	var root, cur *Node
	var text []*strings.Builder
	depth, nodes := 0, 0
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("safeparse: xml: %v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			nodes++
			if depth > MaxXMLDepth {
				return nil, fmt.Errorf("%w: xml depth", ErrLimit)
			}
			if nodes > MaxXMLNodes {
				return nil, fmt.Errorf("%w: xml nodes", ErrLimit)
			}
			n := &Node{Name: t.Name.Local, Space: t.Name.Space, Parent: cur}
			if len(t.Attr) > 0 {
				n.Attr = make(map[string]string, len(t.Attr))
				for _, a := range t.Attr {
					n.Attr[a.Name.Local] = a.Value
				}
			}
			if cur == nil {
				if root != nil {
					return nil, errors.New("safeparse: xml: multiple roots")
				}
				root = n
			} else {
				cur.Children = append(cur.Children, n)
			}
			cur = n
			text = append(text, &strings.Builder{})
		case xml.EndElement:
			if cur == nil {
				return nil, errors.New("safeparse: xml: unbalanced")
			}
			cur.Text = text[len(text)-1].String()
			text = text[:len(text)-1]
			cur = cur.Parent
			depth--
		case xml.CharData:
			if len(text) > 0 && len(t) > 0 {
				text[len(text)-1].Write(t)
				nodes++
				if nodes > MaxXMLNodes {
					return nil, fmt.Errorf("%w: xml nodes", ErrLimit)
				}
				cur.Children = append(cur.Children, &Node{Name: TextNode, Text: string(t), Parent: cur})
			}
		case xml.Directive:
			if bytes.Contains(bytes.ToUpper(t), []byte("ENTITY")) {
				return nil, errors.New("safeparse: xml: entity declarations refused")
			}
		}
	}
	if root == nil {
		return nil, errors.New("safeparse: xml: empty document")
	}
	if cur != nil {
		return nil, errors.New("safeparse: xml: truncated document")
	}
	return root, nil
}

// Find returns the first descendant (depth-first, including n) with name.
func (n *Node) Find(name string) *Node {
	if n == nil {
		return nil
	}
	if n.Name == name {
		return n
	}
	for _, c := range n.Children {
		if f := c.Find(name); f != nil {
			return f
		}
	}
	return nil
}

// FindAll returns every descendant (including n) with name, up to max (0 = all).
func (n *Node) FindAll(name string, max int) []*Node {
	var out []*Node
	var walk func(*Node) bool
	walk = func(x *Node) bool {
		if x.Name == name {
			out = append(out, x)
			if max > 0 && len(out) >= max {
				return false
			}
		}
		for _, c := range x.Children {
			if !walk(c) {
				return false
			}
		}
		return true
	}
	if n != nil {
		walk(n)
	}
	return out
}

// Elements returns the direct element children (text nodes skipped).
func (n *Node) Elements() []*Node {
	if n == nil {
		return nil
	}
	var out []*Node
	for _, c := range n.Children {
		if c.Name != TextNode {
			out = append(out, c)
		}
	}
	return out
}

// Child returns the first direct child with name.
func (n *Node) Child(name string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// FindText returns the collapsed full text of the first descendant named name.
func (n *Node) FindText(name string) string {
	return n.Find(name).AllText()
}

// AllText returns all descendant character data, whitespace-collapsed.
func (n *Node) AllText() string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*Node)
	walk = func(x *Node) {
		if x.Name == TextNode {
			b.WriteString(x.Text)
			return
		}
		b.WriteByte(' ')
		for _, c := range x.Children {
			walk(c)
		}
		b.WriteByte(' ')
	}
	walk(n)
	return Collapse(b.String())
}

// Collapse folds runs of whitespace to single spaces.
func Collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Truncate cuts s to at most max runes, reporting whether it cut.
func Truncate(s string, max int) (string, bool) {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s, false
	}
	r := []rune(s)
	return string(r[:max]), true
}

// TextOptions tune Node.TextWith.
type TextOptions struct {
	// Chars maps empty "character" elements (e.g. eISB <afada/>) to text.
	Chars map[string]string
	// Skip drops whole subtrees (e.g. editorial commentary).
	Skip map[string]bool
	// Block elements get a newline before them.
	Block map[string]bool
	// After maps elements to text written after their content (e.g. a
	// space after an enumerator label).
	After map[string]string
}

// TextWith extracts text in document order honoring opts. Whitespace runs
// are collapsed per line.
func (n *Node) TextWith(o TextOptions) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*Node)
	walk = func(x *Node) {
		if x.Name == TextNode {
			b.WriteString(x.Text)
			return
		}
		if o.Skip[x.Name] {
			return
		}
		if c, ok := o.Chars[x.Name]; ok {
			b.WriteString(c)
			return
		}
		if o.Block[x.Name] {
			b.WriteByte('\n')
		}
		for _, c := range x.Children {
			walk(c)
		}
		b.WriteString(o.After[x.Name])
	}
	walk(n)
	var lines []string
	for _, l := range strings.Split(b.String(), "\n") {
		if l = Collapse(l); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// StreamElements walks a large document without building its full tree: it
// materialises only elements named name (each subtree capped by depth and
// MaxXMLNodes) and passes them to fn. Strict mode and the no-entity rules of
// NewDecoder apply. fn returning false stops the walk.
func StreamElements(data []byte, name string, fn func(*Node) bool) error {
	if len(data) > MaxXMLBytes {
		return ErrLimit
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	d := NewDecoder(bytes.NewReader(data))
	depth := 0
	var cur *Node
	var root *Node
	nodes := 0
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			if depth != 0 {
				return errors.New("safeparse: xml: truncated document")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("safeparse: xml: %v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > MaxXMLDepth {
				return fmt.Errorf("%w: xml depth", ErrLimit)
			}
			if cur == nil && t.Name.Local != name {
				continue
			}
			nodes++
			if nodes > MaxXMLNodes {
				return fmt.Errorf("%w: xml nodes in one element", ErrLimit)
			}
			n := &Node{Name: t.Name.Local, Space: t.Name.Space, Parent: cur}
			if len(t.Attr) > 0 {
				n.Attr = make(map[string]string, len(t.Attr))
				for _, a := range t.Attr {
					n.Attr[a.Name.Local] = a.Value
				}
			}
			if cur == nil {
				root = n
			} else {
				cur.Children = append(cur.Children, n)
			}
			cur = n
		case xml.EndElement:
			depth--
			if cur == nil {
				continue
			}
			var b strings.Builder
			for _, c := range cur.Children {
				if c.Name == TextNode {
					b.WriteString(c.Text)
				}
			}
			cur.Text = b.String()
			if cur == root {
				done := root
				cur, root, nodes = nil, nil, 0
				if !fn(done) {
					return nil
				}
				continue
			}
			cur = cur.Parent
		case xml.CharData:
			if cur != nil && len(t) > 0 {
				nodes++
				if nodes > MaxXMLNodes {
					return fmt.Errorf("%w: xml nodes in one element", ErrLimit)
				}
				cur.Children = append(cur.Children, &Node{Name: TextNode, Text: string(t), Parent: cur})
			}
		case xml.Directive:
			if bytes.Contains(bytes.ToUpper(t), []byte("ENTITY")) {
				return errors.New("safeparse: xml: entity declarations refused")
			}
		}
	}
}
