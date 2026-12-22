package workbuddy

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildXLSX writes a minimal workbook: one sheet, a shared string, a number, a
// formula with a cached value, and a formula with no cached value.
func buildXLSX(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "book.xlsx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	add("xl/workbook.xml", `<?xml version="1.0"?><workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Data" sheetId="1" r:id="rId1"/></sheets></workbook>`)
	add("xl/_rels/workbook.xml.rels", `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="worksheet" Target="worksheets/sheet1.xml"/></Relationships>`)
	add("xl/sharedStrings.xml", `<?xml version="1.0"?><sst><si><t>hello</t></si></sst>`)
	add("xl/worksheets/sheet1.xml", `<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1"><v>42</v></c></row><row r="2"><c r="A2"><f>SUM(B1:B1)</f><v>42</v></c><c r="B2"><f>1+1</f></c></row></sheetData></worksheet>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestXLSXText(t *testing.T) {
	dir := t.TempDir()
	path := buildXLSX(t, dir)
	got, err := xlsxText(path, "book.xlsx")
	if err != nil {
		t.Fatalf("xlsxText: %v", err)
	}
	for _, want := range []string{
		"# Workbook: book.xlsx",
		"## Sheet 1: Data",
		"Dimensions: 2 rows x 2 columns",
		"R1: hello | 42",
		"formula:=SUM(B1:B1) = 42",
		"formula:=1+1 -> (no cached value; a data_only reader sees this cell as EMPTY)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("xlsxText output missing %q\ngot:\n%s", want, got)
		}
	}
}

func TestXLSXCell(t *testing.T) {
	cases := []struct{ raw, cached, want string }{
		{"", "", ""},
		{"hello", "", "hello"},
		{"42", "42", "42"},
		{"=SUM(A1:A2)", "3", "formula:=SUM(A1:A2) = 3"},
		{"=A1", "", "formula:=A1 -> (no cached value; a data_only reader sees this cell as EMPTY)"},
	}
	for _, c := range cases {
		if got := xlsxCell(c.raw, c.cached); got != c.want {
			t.Errorf("xlsxCell(%q,%q) = %q, want %q", c.raw, c.cached, got, c.want)
		}
	}
}

func TestColIndex(t *testing.T) {
	cases := map[string]int{"A1": 1, "B2": 2, "Z9": 26, "AA1": 27, "AB3": 28}
	for ref, want := range cases {
		if got := colIndex(ref); got != want {
			t.Errorf("colIndex(%q) = %d, want %d", ref, got, want)
		}
	}
}

// buildPPTX writes a minimal deck: one slide with a text frame and a table.
func buildPPTX(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "deck.pptx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("ppt/slides/slide1.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(`<?xml version="1.0"?><p:sld xmlns:p="p" xmlns:a="a"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>Hello deck</a:t></a:r></a:p></p:txBody></p:sp><p:graphicFrame><a:graphic><a:graphicData><a:tbl><a:tr><a:tc><a:txBody><a:p><a:r><a:t>c1</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>c2</a:t></a:r></a:p></a:txBody></a:tc></a:tr></a:tbl></a:graphicData></a:graphic></p:graphicFrame></p:spTree></p:cSld></p:sld>`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPPTXText(t *testing.T) {
	dir := t.TempDir()
	path := buildPPTX(t, dir)
	got, err := pptxText(path, "deck.pptx")
	if err != nil {
		t.Fatalf("pptxText: %v", err)
	}
	for _, want := range []string{"# Deck: deck.pptx", "Slides: 1", "## slide 1", "Hello deck", "c1 | c2"} {
		if !strings.Contains(got, want) {
			t.Errorf("pptxText output missing %q\ngot:\n%s", want, got)
		}
	}
}
