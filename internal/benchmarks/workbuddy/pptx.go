package workbuddy

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// pptxText renders a deck the way the Python original's _pptx_text did: one
// block per slide, with each shape's text, recursing into groups and tables.
func pptxText(path, displayName string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[strings.ToLower(f.Name)] = f
	}
	slides, err := pptxSlides(files)
	if err != nil {
		return "", err
	}
	out := []string{"# Deck: " + displayName, fmt.Sprintf("Slides: %d", len(slides))}
	for n, target := range slides {
		out = append(out, "")
		out = append(out, fmt.Sprintf("## slide %d", n+1))
		lines, err := pptxSlideLines(files, target)
		if err != nil {
			return "", err
		}
		if len(lines) == 0 {
			out = append(out, "(no text frames on this slide)")
			continue
		}
		out = append(out, lines...)
	}
	return strings.Join(out, "\n"), nil
}

var slideNumRe = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)

// pptxSlides returns the slide part names in presentation order, the way
// python-pptx's Presentation.slides iterates sldIdLst. Decks without a
// presentation part fall back to numeric slideN.xml order.
func pptxSlides(files map[string]*zip.File) ([]string, error) {
	pres, ok := files["ppt/presentation.xml"]
	if !ok {
		return pptxSlidesFallback(files), nil
	}
	data, err := readZipFile(pres)
	if err != nil {
		return nil, err
	}
	ids, err := pptxSlideRIDs(data)
	if err != nil {
		return nil, err
	}
	rels := xlsxRels(files, "ppt/_rels/presentation.xml.rels")
	var out []string
	for _, rid := range ids {
		rel, ok := rels[rid]
		if !ok || rel.Target == "" {
			continue
		}
		t := strings.ReplaceAll(rel.Target, "\\", "/")
		if strings.HasPrefix(t, "/") {
			t = strings.TrimPrefix(t, "/")
		} else {
			t = path.Join("ppt", t)
		}
		out = append(out, strings.ToLower(path.Clean(t)))
	}
	if len(out) == 0 && len(ids) > 0 {
		return pptxSlidesFallback(files), nil
	}
	return out, nil
}

func pptxSlideRIDs(data []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var ids []string
	inList := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "sldIdLst" {
				inList = true
			}
			if inList && t.Name.Local == "sldId" {
				for _, a := range t.Attr {
					if a.Name.Local == "id" && a.Name.Space != "" {
						ids = append(ids, a.Value)
						break
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "sldIdLst" {
				inList = false
			}
		}
	}
	return ids, nil
}

func pptxSlidesFallback(files map[string]*zip.File) []string {
	type item struct {
		n      int
		target string
	}
	var items []item
	for name := range files {
		if m := slideNumRe.FindStringSubmatch(name); m != nil {
			n, _ := strconv.Atoi(m[1])
			items = append(items, item{n, name})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].n != items[j].n {
			return items[i].n < items[j].n
		}
		return items[i].target < items[j].target
	})
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.target)
	}
	return out
}

type pptxNode struct {
	kind     string
	tx       *pptxTxBodyXML
	table    *pptxTableXML
	children []pptxNode
}

type pptxShapeXML struct {
	TxBody *pptxTxBodyXML `xml:"txBody"`
}

type pptxGraphicFrameXML struct {
	Table *pptxTableXML `xml:"graphic>graphicData>tbl"`
}

type pptxTxBodyXML struct {
	Paras []pptxParaXML `xml:"p"`
}

type pptxTableXML struct {
	Rows []pptxTableRowXML `xml:"tr"`
}

type pptxTableRowXML struct {
	Cells []pptxTableCellXML `xml:"tc"`
}

type pptxTableCellXML struct {
	TxBody *pptxTxBodyXML `xml:"txBody"`
}

// pptxParaXML is one a:p paragraph: python-pptx joins a:r text runs and turns
// each a:br into a vertical tab.
type pptxParaXML struct {
	Text string
}

func (p *pptxParaXML) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var b strings.Builder
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "r":
				var run struct {
					T string `xml:"t"`
				}
				if err := d.DecodeElement(&run, &t); err != nil {
					return err
				}
				b.WriteString(run.T)
			case "br":
				if err := d.Skip(); err != nil {
					return err
				}
				b.WriteString("\v")
			default:
				if err := d.Skip(); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if t.Name == start.Name {
				p.Text = b.String()
				return nil
			}
		}
	}
}

// pptxSlideLines walks a slide's shape tree: groups recurse, tables render one
// row per line, text frames render their text when non-blank.
func pptxSlideLines(files map[string]*zip.File, target string) ([]string, error) {
	f, ok := files[strings.ToLower(target)]
	if !ok {
		return nil, nil
	}
	data, err := readZipFile(f)
	if err != nil {
		return nil, err
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "spTree" {
			nodes, err := parsePptxChildren(dec)
			if err != nil {
				return nil, err
			}
			return pptxNodesLines(nodes), nil
		}
	}
}

func parsePptxChildren(dec *xml.Decoder) ([]pptxNode, error) {
	var nodes []pptxNode
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			node, ok, err := parsePptxNode(dec, t)
			if err != nil {
				return nil, err
			}
			if ok {
				nodes = append(nodes, node)
			}
		case xml.EndElement:
			return nodes, nil
		}
	}
}

func parsePptxNode(dec *xml.Decoder, start xml.StartElement) (pptxNode, bool, error) {
	switch start.Name.Local {
	case "sp":
		var x pptxShapeXML
		if err := dec.DecodeElement(&x, &start); err != nil {
			return pptxNode{}, false, err
		}
		return pptxNode{kind: "sp", tx: x.TxBody}, true, nil
	case "graphicFrame":
		var x pptxGraphicFrameXML
		if err := dec.DecodeElement(&x, &start); err != nil {
			return pptxNode{}, false, err
		}
		return pptxNode{kind: "graphicFrame", table: x.Table}, true, nil
	case "grpSp":
		children, err := parsePptxChildren(dec)
		if err != nil {
			return pptxNode{}, false, err
		}
		return pptxNode{kind: "grpSp", children: children}, true, nil
	default:
		if err := dec.Skip(); err != nil {
			return pptxNode{}, false, err
		}
		return pptxNode{}, false, nil
	}
}

func pptxTxBodyText(tb *pptxTxBodyXML) string {
	if tb == nil {
		return ""
	}
	parts := make([]string, len(tb.Paras))
	for i := range tb.Paras {
		parts[i] = tb.Paras[i].Text
	}
	return strings.Join(parts, "\n")
}

func pptxNodesLines(nodes []pptxNode) []string {
	var lines []string
	for _, n := range nodes {
		switch n.kind {
		case "sp":
			body := pptxTxBodyText(n.tx)
			if pyStrip(body) != "" {
				lines = append(lines, body)
			}
		case "graphicFrame":
			if n.table != nil {
				for _, row := range n.table.Rows {
					cells := make([]string, len(row.Cells))
					for i, c := range row.Cells {
						cells[i] = pptxTxBodyText(c.TxBody)
					}
					lines = append(lines, strings.Join(cells, " | "))
				}
			}
		case "grpSp":
			lines = append(lines, pptxNodesLines(n.children)...)
		}
	}
	return lines
}
