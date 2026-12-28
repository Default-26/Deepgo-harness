// Package document turns PDF and Office files into plain text.
package document

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/ledongthuc/pdf"
)

// MaxBytes is the largest document that is opened.
const MaxBytes = 20 << 20

const (
	maxText = 2 << 20
	maxPart = 30 << 20 // one unpacked part of an Office file
)

// Is reports whether name has an extension Text understands.
func Is(name string) bool {
	return slices.Contains([]string{".pdf", ".docx", ".xlsx", ".pptx"}, strings.ToLower(path.Ext(name)))
}

// Text extracts the readable content. Layout, pictures and scanned pages are
// lost.
func Text(name string, data []byte) (out string, err error) {
	defer func() {
		// The files are untrusted and the PDF reader panics on some of them.
		if r := recover(); r != nil {
			out, err = "", errors.New("this document could not be read")
		}
	}()
	switch ext := strings.ToLower(path.Ext(name)); ext {
	case ".pdf":
		out, err = fromPDF(data)
	case ".docx", ".xlsx", ".pptx":
		out, err = fromOffice(ext, data)
	default:
		return "", errors.New("not a document")
	}
	if err == nil && strings.TrimSpace(out) == "" {
		return "", errors.New("the document holds no readable text (it may be scanned pictures)")
	}
	if len(out) > maxText {
		out = strings.ToValidUTF8(out[:maxText], "") + "\n[cut off]"
	}
	return out, err
}

func fromPDF(data []byte) (string, error) {
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for i := 1; i <= r.NumPage() && b.Len() < maxText; i++ {
		page := r.Page(i)
		if page.V.IsNull() {
			continue
		}
		text, err := page.GetPlainText(nil)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "--- page %d ---\n%s\n", i, text)
	}
	return b.String(), nil
}

func fromOffice(ext string, data []byte) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("not a valid Office file")
	}
	parts := map[string]*zip.File{}
	for _, f := range z.File {
		parts[f.Name] = f
	}
	open := func(name string) ([]byte, error) {
		f := parts[name]
		if f == nil {
			return nil, nil
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(io.LimitReader(r, maxPart))
	}
	// numbered lists prefix1.xml, prefix2.xml, ... in order.
	numbered := func(prefix string) []string {
		var out []string
		for i := 1; parts[prefix+strconv.Itoa(i)+".xml"] != nil; i++ {
			out = append(out, prefix+strconv.Itoa(i)+".xml")
		}
		return out
	}
	var b strings.Builder
	switch ext {
	case ".docx":
		part, err := open("word/document.xml")
		if err != nil {
			return "", err
		}
		return words(part), nil
	case ".pptx":
		for i, name := range numbered("ppt/slides/slide") {
			part, err := open(name)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "--- slide %d ---\n%s", i+1, words(part))
			if b.Len() > maxText {
				break
			}
		}
	case ".xlsx":
		part, err := open("xl/sharedStrings.xml")
		if err != nil {
			return "", err
		}
		shared := sharedStrings(part)
		for i, name := range numbered("xl/worksheets/sheet") {
			part, err := open(name)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "--- sheet %d ---\n", i+1)
			sheet(&b, part, shared)
			if b.Len() > maxText {
				break
			}
		}
	}
	return b.String(), nil
}

// words collects the text runs of Word and PowerPoint XML, a line per paragraph.
func words(part []byte) string {
	var b strings.Builder
	d := xml.NewDecoder(bytes.NewReader(part))
	inText := false
	for b.Len() < maxText {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				b.WriteByte('\t')
			case "br":
				b.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				b.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				b.Write(t)
			}
		}
	}
	return b.String()
}

func sharedStrings(part []byte) []string {
	var doc struct {
		Items []struct {
			Text string `xml:"t"`
			Runs []struct {
				Text string `xml:"t"`
			} `xml:"r"`
		} `xml:"si"`
	}
	xml.Unmarshal(part, &doc)
	out := make([]string, len(doc.Items))
	for i, item := range doc.Items {
		out[i] = item.Text
		for _, run := range item.Runs {
			out[i] += run.Text
		}
	}
	return out
}

// sheet writes the filled cells as "A1: value" rows.
func sheet(b *strings.Builder, part []byte, shared []string) {
	var doc struct {
		Rows []struct {
			Cells []struct {
				Ref     string `xml:"r,attr"`
				Type    string `xml:"t,attr"`
				Value   string `xml:"v"`
				Formula string `xml:"f"`
				Inline  string `xml:"is>t"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	xml.Unmarshal(part, &doc)
	for _, row := range doc.Rows {
		var cells []string
		for _, c := range row.Cells {
			value := c.Value
			switch c.Type {
			case "s":
				if i, err := strconv.Atoi(c.Value); err == nil && i >= 0 && i < len(shared) {
					value = shared[i]
				}
			case "inlineStr":
				value = c.Inline
			}
			if c.Formula != "" {
				value += " (=" + c.Formula + ")"
			}
			if value != "" {
				cells = append(cells, c.Ref+": "+value)
			}
		}
		if len(cells) > 0 {
			b.WriteString(strings.Join(cells, "\t") + "\n")
		}
		if b.Len() > maxText {
			return
		}
	}
}
