package workbuddy

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// xlsxText renders a workbook the way the Python original's _xlsx_text did:
// both facets of every cell, because a formula is written as text and a
// workbook no spreadsheet application has opened shows those cells as EMPTY to
// a plain data_only reader.
func xlsxText(path, displayName string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[strings.ToLower(f.Name)] = f
	}
	sheets, err := xlsxSheets(files)
	if err != nil {
		return "", err
	}
	shared := xlsxSharedStrings(files)
	var out []string
	out = append(out, "# Workbook: "+displayName)
	for idx, sh := range sheets {
		rows, maxRow, maxCol, err := xlsxSheetRows(files, sh.target, shared)
		if err != nil {
			return "", err
		}
		out = append(out, "")
		out = append(out, fmt.Sprintf("## Sheet %d: %s", idx+1, sh.name))
		out = append(out, fmt.Sprintf("Dimensions: %d rows x %d columns", maxRow, maxCol))
		for r := 1; r <= maxRow; r++ {
			row := rows[r]
			cells := make([]string, 0, maxCol)
			blank := true
			for c := 1; c <= maxCol; c++ {
				cell := ""
				if row != nil {
					cell = row[c]
				}
				if strings.TrimSpace(cell) != "" {
					blank = false
				}
				cells = append(cells, cell)
			}
			if blank {
				continue
			}
			out = append(out, fmt.Sprintf("R%d: %s", r, strings.Join(cells, " | ")))
		}
	}
	return strings.Join(out, "\n"), nil
}

type xlsxSheet struct {
	name   string
	target string
}

func xlsxSheets(files map[string]*zip.File) ([]xlsxSheet, error) {
	wb, ok := files["xl/workbook.xml"]
	if !ok {
		return nil, fmt.Errorf("xlsx has no xl/workbook.xml")
	}
	data, err := readZipFile(wb)
	if err != nil {
		return nil, err
	}
	type sheetEl struct {
		Name string `xml:"name,attr"`
		RID  string `xml:"id,attr"`
	}
	var doc struct {
		Sheets []sheetEl `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	rels := xlsxRels(files, "xl/_rels/workbook.xml.rels")
	var out []xlsxSheet
	for _, s := range doc.Sheets {
		r, ok := rels[s.RID]
		if !ok || r.Target == "" {
			continue
		}
		lowType := strings.ToLower(r.Type)
		lowTarget := strings.ToLower(r.Target)
		if !strings.Contains(lowType, "worksheet") && !strings.Contains(lowTarget, "worksheets/") {
			continue
		}
		out = append(out, xlsxSheet{name: s.Name, target: xlsxSheetTarget(r.Target)})
	}
	return out, nil
}

func xlsxSheetTarget(target string) string {
	t := strings.ReplaceAll(target, "\\", "/")
	if strings.HasPrefix(t, "/") {
		t = strings.TrimPrefix(t, "/")
	} else if !strings.HasPrefix(strings.ToLower(t), "xl/") {
		t = path.Join("xl", t)
	}
	return strings.ToLower(path.Clean(t))
}

type xlsxRel struct {
	Target string
	Type   string
}

func xlsxRels(files map[string]*zip.File, name string) map[string]xlsxRel {
	out := map[string]xlsxRel{}
	f, ok := files[strings.ToLower(name)]
	if !ok {
		return out
	}
	data, err := readZipFile(f)
	if err != nil {
		return out
	}
	type rel struct {
		ID     string `xml:"Id,attr"`
		Target string `xml:"Target,attr"`
		Type   string `xml:"Type,attr"`
	}
	var doc struct {
		Rels []rel `xml:"Relationship"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return out
	}
	for _, r := range doc.Rels {
		out[r.ID] = xlsxRel{Target: r.Target, Type: r.Type}
	}
	return out
}

type xlsxRichText struct {
	Text string
}

func (x *xlsxRichText) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var b strings.Builder
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				var v string
				if err := d.DecodeElement(&v, &t); err != nil {
					return err
				}
				b.WriteString(v)
			case "r":
				var run struct {
					T string `xml:"t"`
				}
				if err := d.DecodeElement(&run, &t); err != nil {
					return err
				}
				b.WriteString(run.T)
			default:
				if err := d.Skip(); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if t.Name == start.Name {
				x.Text = b.String()
				return nil
			}
		}
	}
}

func xlsxSharedStrings(files map[string]*zip.File) []string {
	f, ok := files["xl/sharedstrings.xml"]
	if !ok {
		return nil
	}
	data, err := readZipFile(f)
	if err != nil {
		return nil
	}
	var doc struct {
		SI []xlsxRichText `xml:"si"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil
	}
	out := make([]string, 0, len(doc.SI))
	for _, s := range doc.SI {
		out = append(out, s.Text)
	}
	return out
}

var cellRefRe = regexp.MustCompile(`^([A-Za-z]+)(\d+)$`)

func colIndex(ref string) int {
	m := cellRefRe.FindStringSubmatch(ref)
	if m == nil {
		return 0
	}
	n := 0
	for _, c := range strings.ToUpper(m[1]) {
		n = n*26 + int(c-'A'+1)
	}
	return n
}

func rowIndex(ref string) int {
	m := cellRefRe.FindStringSubmatch(ref)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[2])
	return n
}

// xlsxSheetRows returns row -> col -> rendered cell text, plus the used range.
func xlsxSheetRows(files map[string]*zip.File, target string, shared []string) (map[int]map[int]string, int, int, error) {
	f, ok := files[strings.ToLower(target)]
	if !ok {
		return map[int]map[int]string{}, 0, 0, nil
	}
	data, err := readZipFile(f)
	if err != nil {
		return nil, 0, 0, err
	}
	type cellEl struct {
		Ref  string       `xml:"r,attr"`
		Type string       `xml:"t,attr"`
		F    string       `xml:"f"`
		V    string       `xml:"v"`
		IS   xlsxRichText `xml:"is"`
	}
	type rowEl struct {
		R     int      `xml:"r,attr"`
		Cells []cellEl `xml:"c"`
	}
	var doc struct {
		Rows []rowEl `xml:"sheetData>row"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, 0, 0, err
	}
	rows := map[int]map[int]string{}
	maxRow, maxCol := 0, 0
	for _, r := range doc.Rows {
		rr := r.R
		for _, c := range r.Cells {
			row := rowIndex(c.Ref)
			if row == 0 {
				row = rr
			}
			col := colIndex(c.Ref)
			if row == 0 || col == 0 {
				continue
			}
			inline := c.IS.Text
			raw := xlsxRawValue(c.Type, c.F, c.V, inline, shared)
			cached := xlsxCachedValue(c.Type, c.V, inline, shared)
			text := xlsxCell(raw, cached)
			if rows[row] == nil {
				rows[row] = map[int]string{}
			}
			rows[row][col] = text
			if row > maxRow {
				maxRow = row
			}
			if col > maxCol {
				maxCol = col
			}
		}
	}
	if maxRow == 0 {
		maxRow = 1
	}
	if maxCol == 0 {
		maxCol = 1
	}
	return rows, maxRow, maxCol, nil
}

// xlsxRawValue is openpyxl's data_only=False view: a formula reads as its text.
func xlsxRawValue(ctype, formula, value, inline string, shared []string) string {
	if formula != "" {
		return "=" + formula
	}
	switch ctype {
	case "s":
		if i, err := strconv.Atoi(value); err == nil && i >= 0 && i < len(shared) {
			return shared[i]
		}
		return ""
	case "inlineStr":
		return inline
	case "b":
		if value == "1" {
			return "True"
		}
		if value == "0" {
			return "False"
		}
		return value
	case "str", "e":
		return value
	}
	return formatNumber(value)
}

// xlsxCachedValue is openpyxl's data_only=True view: only the cached value.
func xlsxCachedValue(ctype, value, inline string, shared []string) string {
	switch ctype {
	case "s":
		if i, err := strconv.Atoi(value); err == nil && i >= 0 && i < len(shared) {
			return shared[i]
		}
		return ""
	case "b":
		if value == "1" {
			return "True"
		}
		if value == "0" {
			return "False"
		}
		return value
	case "str", "e":
		return value
	case "inlineStr":
		return inline
	}
	return formatNumber(value)
}

// formatNumber renders a numeric cell the way openpyxl's _cast_number plus
// Python's str() does: an integer literal stays an int, anything with a
// decimal point or exponent becomes a float.
func formatNumber(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.ContainsAny(value, ".eE") {
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return value
		}
		return pyFloatString(f)
	}
	sign := ""
	digits := value
	if strings.HasPrefix(digits, "+") || strings.HasPrefix(digits, "-") {
		sign = digits[:1]
		digits = digits[1:]
	}
	if digits == "" {
		return value
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return value
		}
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return "0"
	}
	if sign == "-" {
		return "-" + digits
	}
	return digits
}

// pyFloatString formats a float exactly as Python's str()/repr() does.
func pyFloatString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	neg := math.Signbit(f)
	if f == 0 {
		if neg {
			return "-0.0"
		}
		return "0.0"
	}
	sci := strconv.FormatFloat(math.Abs(f), 'e', -1, 64)
	ePos := strings.IndexByte(sci, 'e')
	mant := sci[:ePos]
	exp, _ := strconv.Atoi(sci[ePos+1:])
	digits := strings.Replace(mant, ".", "", 1)
	var out string
	if exp < -4 || exp >= 16 {
		if len(digits) > 1 {
			out = digits[:1] + "." + digits[1:]
		} else {
			out = digits
		}
		sign := "+"
		e := exp
		if e < 0 {
			sign = "-"
			e = -e
		}
		es := strconv.Itoa(e)
		if len(es) < 2 {
			es = "0" + es
		}
		out += "e" + sign + es
	} else {
		var intPart, fracPart string
		if exp >= 0 {
			if len(digits) > exp+1 {
				intPart = digits[:exp+1]
				fracPart = digits[exp+1:]
			} else {
				intPart = digits + strings.Repeat("0", exp+1-len(digits))
				fracPart = "0"
			}
		} else {
			intPart = "0"
			fracPart = strings.Repeat("0", -exp-1) + digits
		}
		out = intPart + "." + fracPart
	}
	if neg {
		return "-" + out
	}
	return out
}

// xlsxCell is _xlsx_cell: both facets of one cell, with the no-cached-value
// marker a data_only reader would see.
func xlsxCell(raw, cached string) string {
	if raw == "" {
		return ""
	}
	if !strings.HasPrefix(raw, "=") {
		return raw
	}
	if cached == "" {
		return fmt.Sprintf("formula:%s -> (no cached value; a data_only reader sees this cell as EMPTY)", raw)
	}
	return fmt.Sprintf("formula:%s = %s", raw, cached)
}

func readZipFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// sortedZipNames is a small helper for stable iteration in tests.
func sortedZipNames(files map[string]*zip.File) []string {
	out := make([]string, 0, len(files))
	for n := range files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

var _ = filepath.Base
