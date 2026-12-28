package document

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func office(files map[string]string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, content := range files {
		w, _ := z.Create(name)
		w.Write([]byte(content))
	}
	z.Close()
	return b.Bytes()
}

func TestText(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"a.docx", map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:p><w:r><w:t>سلام</w:t></w:r></w:p></w:document>`}, "سلام"},
		{"a.pptx", map[string]string{"ppt/slides/slide1.xml": `<p xmlns:a="a"><a:p><a:t>Title</a:t></a:p></p>`}, "Title"},
		{"a.xlsx", map[string]string{"xl/sharedStrings.xml": `<sst><si><t>name</t></si></sst>`,
			"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c><c r="B1"><f>1+1</f><v>2</v></c></row></sheetData></worksheet>`}, "A1: name\tB1: 2 (=1+1)"},
	} {
		got, err := Text(c.name, office(c.files))
		if err != nil || !strings.Contains(got, c.want) {
			t.Error(c.name, got, err)
		}
	}
	for _, bad := range []string{"x.pdf", "x.docx"} {
		if _, err := Text(bad, []byte("%PDF-1.4 broken")); err == nil {
			t.Error(bad, "accepted")
		}
	}
	// A minimal real PDF.
	objects := []string{"<</Type/Catalog/Pages 2 0 R>>", "<</Type/Pages/Kids[3 0 R]/Count 1>>",
		"<</Type/Page/Parent 2 0 R/MediaBox[0 0 200 200]/Contents 4 0 R/Resources<</Font<</F 5 0 R>>>>>>",
		"<</Length 37>>stream\nBT /F 12 Tf 10 100 Td (Hello) Tj ET\nendstream", "<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>"}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var at []int
	for i, o := range objects {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj%s\nendobj\n", i+1, o)
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 6\n0000000000 65535 f \n")
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer<</Size 6/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF", start)
	if got, err := Text("h.pdf", b.Bytes()); err != nil || !strings.Contains(got, "Hello") {
		t.Fatal(got, err)
	}
}
