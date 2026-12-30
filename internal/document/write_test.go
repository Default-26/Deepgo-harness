package document

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuild(t *testing.T) {
	cases := map[string]struct {
		content string
		want    []string
	}{
		"a.docx": {"# گزارش\nA **bold** <word> & more\n- item\n| h1 | h2 |\n|---|---|\n| 1 | 2 |", []string{"گزارش", "A bold <word> & more", "item", "h1"}},
		"a.xlsx": {"## Data\nname,qty\n\"a, b\",007\nsum,=SUM(B2:B2)\n## Other\n1.5", []string{"name", "a, b", "007"}},
		"a.pptx": {"# First\n- one\n- two\n# دوم\nمتن", []string{"First", "one", "دوم", "متن"}},
	}
	for name, c := range cases {
		data, err := Build(name, c.content)
		if err != nil {
			t.Fatal(name, err)
		}
		if dir := os.Getenv("DOC_OUT"); dir != "" {
			os.WriteFile(filepath.Join(dir, name), data, 0o644)
		}
		text, err := Text(name, data)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, want := range c.want {
			if !strings.Contains(text, want) {
				t.Errorf("%s lost %q: %s", name, want, text)
			}
		}
	}
	for _, bad := range [][2]string{{"a.pdf", "x"}, {"a.pptx", "no title"}, {"a.xlsx", "## a\n## A"}} {
		if _, err := Build(bad[0], bad[1]); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}
