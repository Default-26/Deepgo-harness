// Command brand puts the DeepGo name and logo on the UI snapshot in web/.
// Run it from the repository root after tools/snapshot.
package main

import (
	"encoding/base64"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const primitives = "web/plugins/@deepseek-ai/dsh-client-ui-primitives/client.js"

// The logo is wider than tall, so it gets a slightly wider box than the old mark.
const mark = "function FishLogo({size=24,className}){return(0,react_jsx_runtime.jsx)(`img`,{src:`deepgo.png`,alt:``,className," +
	"width:size*1.7,height:size*1.2,style:{objectFit:`contain`,flex:`none`},\"aria-hidden\":`true`})}"

// The home screen draws its own animated copy of the old mark.
const heroMark = "function HeroFish(){return(0,react_jsx_runtime.jsx)(`img`,{src:`deepgo.png`,alt:``," +
	"width:76,height:54,style:{objectFit:`contain`},\"aria-hidden\":`true`})}"

const conversation = "web/plugins/@deepseek-ai/dsh-client-ui-conversation/client.js"

const wordmark = "function BrandWordmark({size=24,className,includeMark=true}){return(0,react_jsx_runtime.jsxs)(`span`,{className," +
	"style:{display:`inline-flex`,alignItems:`center`,gap:6,height:size,fontSize:size*.8,fontWeight:700,whiteSpace:`nowrap`}," +
	"children:[includeMark&&(0,react_jsx_runtime.jsx)(FishLogo,{size}),`DeepGo`]})}"

func main() {
	patch(primitives, func(s string) string {
		return replaceFunc(replaceFunc(s, "function FishLogo(", mark), "function BrandWordmark(", wordmark)
	})

	patch(conversation, func(s string) string { return replaceFunc(s, "function HeroFish(", heroMark) })

	err := filepath.WalkDir("web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch filepath.Ext(p) {
		case ".js", ".html", ".webmanifest":
			patch(p, func(s string) string {
				s = strings.ReplaceAll(s, "DeepSeek Harness", "DeepGo")
				return strings.ReplaceAll(s, `"short_name": "DSH"`, `"short_name": "DeepGo"`)
			})
		}
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}

	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("brand", name))
		if err != nil {
			log.Fatal(err)
		}
		return b
	}
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join("web", name), b, 0o644); err != nil {
			log.Fatal(err)
		}
	}
	write("deepgo.png", read("logo.png"))
	for _, n := range []string{"icon-192.png", "icon-512.png", "icon-maskable-512.png", "apple-touch-icon.png"} {
		write(n, read(n))
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="128" height="128"><image width="128" height="128" href="data:image/png;base64,` +
		base64.StdEncoding.EncodeToString(read("favicon.png")) + `"/></svg>`
	write("favicon.svg", []byte(svg))
	write("favicon-dark.svg", []byte(svg))
}

func patch(path string, fn func(string) string) {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	if out := fn(string(b)); out != string(b) {
		if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
			log.Fatal(err)
		}
	}
}

// replaceFunc swaps the whole function starting at head for repl. The bodies
// involved contain only balanced braces inside strings, so counting them is
// enough.
func replaceFunc(src, head, repl string) string {
	start := strings.Index(src, head)
	if start < 0 {
		log.Fatalf("%q not found: the UI has changed", head)
	}
	body := strings.Index(src[start:], "){")
	if body < 0 {
		log.Fatalf("%q has no body", head)
	}
	depth := 0
	for i := start + body + 1; i < len(src); i++ {
		switch src[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[:start] + repl + src[i+1:]
			}
		}
	}
	log.Fatalf("%q is not closed", head)
	return ""
}
