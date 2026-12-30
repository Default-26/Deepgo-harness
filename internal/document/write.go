package document

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// Build makes a new Word, Excel or PowerPoint file from plain text. The kind
// comes from name's extension:
//
//   - .docx: Markdown headings, "- " lists, "|" tables and paragraphs.
//   - .xlsx: CSV rows; a line "## Name" starts a sheet; "=..." is a formula.
//   - .pptx: "# Title" starts a slide; every other line is a bullet.
func Build(name, content string) ([]byte, error) {
	if len(content) > maxText {
		return nil, errors.New("the content is too long")
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var parts []part
	var err error
	switch strings.ToLower(path.Ext(name)) {
	case ".docx":
		parts = docxParts(lines)
	case ".xlsx":
		parts, err = xlsxParts(lines)
	case ".pptx":
		parts, err = pptxParts(lines)
	default:
		return nil, errors.New("only .docx, .xlsx and .pptx files can be written")
	}
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := z.Create(p.name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(xmlHead + p.body)); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type part struct{ name, body string }

const (
	xmlHead    = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	nsRel      = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	nsWord     = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	nsSheet    = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	nsSlide    = "http://schemas.openxmlformats.org/presentationml/2006/main"
	nsDraw     = "http://schemas.openxmlformats.org/drawingml/2006/main"
	officeType = "application/vnd.openxmlformats-officedocument."
)

// escape makes s safe inside XML, dropping characters XML cannot carry.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '"':
			b.WriteString("&quot;")
		case r == '\t' || r >= 0x20 && r != 0xFFFE && r != 0xFFFF:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// rels writes a relationships part; each entry is a type suffix and a target.
// Ids are rId1, rId2 and so on, in order.
func rels(entries ...[2]string) string {
	var b strings.Builder
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i, e := range entries {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="%s/%s" Target="%s"/>`, i+1, nsRel, e[0], e[1])
	}
	b.WriteString(`</Relationships>`)
	return b.String()
}

// contentTypes lists each part's path and type suffix.
func contentTypes(entries ...[2]string) string {
	var b strings.Builder
	b.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>`)
	for _, e := range entries {
		fmt.Fprintf(&b, `<Override PartName="/%s" ContentType="%s%s+xml"/>`, e[0], officeType, e[1])
	}
	b.WriteString(`</Types>`)
	return b.String()
}

// rightToLeft reports whether the first letter of s is Hebrew or Arabic script,
// which covers Persian.
func rightToLeft(s string) bool {
	for _, r := range s {
		switch {
		case r >= 0x0590 && r <= 0x08FF, r >= 0xFB1D && r <= 0xFEFC:
			return true
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
			return false
		}
	}
	return false
}

func cells(line string) []string {
	line = strings.Trim(strings.TrimSpace(line), "|")
	out := strings.Split(line, "|")
	for i := range out {
		out[i] = strings.TrimSpace(strings.ReplaceAll(out[i], "**", ""))
	}
	return out
}

// paragraph is one Word paragraph; **text** is bold.
func paragraph(style, text string) string {
	var b strings.Builder
	b.WriteString("<w:p><w:pPr>")
	if style != "" {
		fmt.Fprintf(&b, `<w:pStyle w:val="%s"/>`, style)
	}
	rtl := rightToLeft(text)
	if rtl {
		b.WriteString("<w:bidi/>")
	}
	b.WriteString("</w:pPr>")
	pieces := strings.Split(text, "**")
	if len(pieces)%2 == 0 { // an unmatched marker stays as written
		pieces = []string{text}
	}
	for i, piece := range pieces {
		if piece == "" {
			continue
		}
		props := ""
		if i%2 == 1 {
			props = "<w:b/><w:bCs/>"
		}
		if rtl {
			props += "<w:rtl/>"
		}
		fmt.Fprintf(&b, `<w:r><w:rPr>%s</w:rPr><w:t xml:space="preserve">%s</w:t></w:r>`, props, escape(piece))
	}
	b.WriteString("</w:p>")
	return b.String()
}

func docxParts(lines []string) []part {
	var body strings.Builder
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		switch {
		case line == "":
		case strings.HasPrefix(line, "|"):
			body.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="Grid"/><w:tblW w:w="0" w:type="auto"/></w:tblPr>`)
			var rows [][]string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				if strings.Trim(lines[i], "|-: \t") != "" { // not the separator row
					rows = append(rows, cells(lines[i]))
				}
			}
			i--
			columns := 0
			for _, row := range rows {
				columns = max(columns, len(row))
			}
			body.WriteString("<w:tblGrid>" + strings.Repeat(`<w:gridCol w:w="2400"/>`, columns) + "</w:tblGrid>")
			for _, row := range rows {
				body.WriteString("<w:tr>")
				for c := range columns {
					text := ""
					if c < len(row) {
						text = row[c]
					}
					body.WriteString("<w:tc>" + paragraph("", text) + "</w:tc>")
				}
				body.WriteString("</w:tr>")
			}
			body.WriteString("</w:tbl>")
		case strings.HasPrefix(line, "#"):
			text := strings.TrimLeft(line, "#")
			level := min(len(line)-len(text), 3)
			body.WriteString(paragraph("Heading"+strconv.Itoa(level), strings.TrimSpace(text)))
		case strings.HasPrefix(line, "- "), strings.HasPrefix(line, "* "):
			body.WriteString(paragraph("ListBullet", line[2:]))
		default:
			body.WriteString(paragraph("", line))
		}
	}
	style := func(id, name, pPr, rPr string) string {
		return fmt.Sprintf(`<w:style w:type="paragraph" w:styleId="%s"><w:name w:val="%s"/><w:pPr>%s</w:pPr><w:rPr>%s</w:rPr></w:style>`, id, name, pPr, rPr)
	}
	heading := func(level, size int) string {
		return style("Heading"+strconv.Itoa(level), "heading "+strconv.Itoa(level),
			fmt.Sprintf(`<w:keepNext/><w:spacing w:before="240" w:after="120"/><w:outlineLvl w:val="%d"/>`, level-1),
			fmt.Sprintf(`<w:b/><w:bCs/><w:sz w:val="%d"/><w:szCs w:val="%d"/>`, size, size))
	}
	border := `<w:%s w:val="single" w:sz="4" w:color="808080"/>`
	var borders strings.Builder
	for _, side := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
		fmt.Fprintf(&borders, border, side)
	}
	styles := `<w:styles xmlns:w="` + nsWord + `"><w:docDefaults><w:rPrDefault><w:rPr><w:sz w:val="22"/><w:szCs w:val="22"/></w:rPr></w:rPrDefault>` +
		`<w:pPrDefault><w:pPr><w:spacing w:after="120"/></w:pPr></w:pPrDefault></w:docDefaults>` +
		`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>` +
		heading(1, 32) + heading(2, 28) + heading(3, 24) +
		style("ListBullet", "List Bullet", `<w:numPr><w:numId w:val="1"/></w:numPr>`, "") +
		`<w:style w:type="table" w:styleId="Grid"><w:name w:val="Table Grid"/><w:tblPr><w:tblBorders>` + borders.String() +
		`</w:tblBorders></w:tblPr></w:style></w:styles>`
	numbering := `<w:numbering xmlns:w="` + nsWord + `"><w:abstractNum w:abstractNumId="0"><w:lvl w:ilvl="0"><w:start w:val="1"/>` +
		`<w:numFmt w:val="bullet"/><w:lvlText w:val="•"/><w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr></w:lvl></w:abstractNum>` +
		`<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num></w:numbering>`
	return []part{
		{"[Content_Types].xml", contentTypes([2]string{"word/document.xml", "wordprocessingml.document.main"},
			[2]string{"word/styles.xml", "wordprocessingml.styles"}, [2]string{"word/numbering.xml", "wordprocessingml.numbering"})},
		{"_rels/.rels", rels([2]string{"officeDocument", "word/document.xml"})},
		{"word/_rels/document.xml.rels", rels([2]string{"styles", "styles.xml"}, [2]string{"numbering", "numbering.xml"})},
		{"word/document.xml", `<w:document xmlns:w="` + nsWord + `"><w:body>` + body.String() +
			`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr></w:body></w:document>`},
		{"word/styles.xml", styles},
		{"word/numbering.xml", numbering},
	}
}

func column(n int) string {
	s := ""
	for n++; n > 0; n = (n - 1) / 26 {
		s = string(rune('A'+(n-1)%26)) + s
	}
	return s
}

// number reports whether s reads back the same as a number, so that codes such
// as 007 stay text.
func number(s string) bool {
	f, err := strconv.ParseFloat(s, 64)
	return err == nil && len(s) <= 15 && strconv.FormatFloat(f, 'f', -1, 64) == s
}

func xlsxParts(lines []string) ([]part, error) {
	type sheet struct {
		name string
		text []string
	}
	var sheets []sheet
	taken := map[string]bool{}
	for _, line := range lines {
		if name, ok := strings.CutPrefix(line, "## "); ok {
			name = strings.Map(func(r rune) rune {
				if strings.ContainsRune(`[]:*?/\`, r) {
					return -1
				}
				return r
			}, strings.TrimSpace(name))
			if r := []rune(name); len(r) > 31 {
				name = string(r[:31])
			}
			if name == "" || taken[strings.ToLower(name)] {
				return nil, fmt.Errorf("sheet %d needs a name of its own", len(sheets)+1)
			}
			taken[strings.ToLower(name)] = true
			sheets = append(sheets, sheet{name: name})
			continue
		}
		if len(sheets) == 0 {
			if line == "" {
				continue
			}
			sheets = append(sheets, sheet{name: "Sheet1"})
			taken["sheet1"] = true
		}
		sheets[len(sheets)-1].text = append(sheets[len(sheets)-1].text, line)
	}
	if len(sheets) == 0 {
		return nil, errors.New("there are no rows to write")
	}
	types := [][2]string{{"xl/workbook.xml", "spreadsheetml.sheet.main"}}
	var list strings.Builder
	var links [][2]string
	var parts []part
	for i, s := range sheets {
		r := csv.NewReader(strings.NewReader(strings.Join(s.text, "\n")))
		r.FieldsPerRecord, r.LazyQuotes, r.TrimLeadingSpace = -1, true, true
		rows, err := r.ReadAll()
		if err != nil {
			return nil, fmt.Errorf("sheet %s: %w", s.name, err)
		}
		var data strings.Builder
		for y, row := range rows {
			fmt.Fprintf(&data, `<row r="%d">`, y+1)
			for x, v := range row {
				ref := column(x) + strconv.Itoa(y+1)
				switch {
				case v == "":
				case len(v) > 1 && v[0] == '=':
					fmt.Fprintf(&data, `<c r="%s"><f>%s</f></c>`, ref, escape(v[1:]))
				case number(v):
					fmt.Fprintf(&data, `<c r="%s"><v>%s</v></c>`, ref, v)
				default:
					fmt.Fprintf(&data, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, escape(v))
				}
			}
			data.WriteString("</row>")
		}
		view := ""
		if len(rows) > 0 && len(rows[0]) > 0 && rightToLeft(rows[0][0]) {
			view = `<sheetViews><sheetView workbookViewId="0" rightToLeft="1"/></sheetViews>`
		}
		file := fmt.Sprintf("worksheets/sheet%d.xml", i+1)
		parts = append(parts, part{"xl/" + file, `<worksheet xmlns="` + nsSheet + `">` + view +
			`<sheetFormatPr defaultRowHeight="15" defaultColWidth="16"/><sheetData>` + data.String() + `</sheetData></worksheet>`})
		types = append(types, [2]string{"xl/" + file, "spreadsheetml.worksheet"})
		links = append(links, [2]string{"worksheet", file})
		fmt.Fprintf(&list, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, escape(s.name), i+1, i+1)
	}
	return append(parts,
		part{"[Content_Types].xml", contentTypes(types...)},
		part{"_rels/.rels", rels([2]string{"officeDocument", "xl/workbook.xml"})},
		part{"xl/_rels/workbook.xml.rels", rels(links...)},
		part{"xl/workbook.xml", `<workbook xmlns="` + nsSheet + `" xmlns:r="` + nsRel + `"><sheets>` + list.String() + `</sheets></workbook>`},
	), nil
}
