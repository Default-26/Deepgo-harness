// Command snapshot copies the web UI served by a running DeepSeek Harness
// instance into web/, so the Go server can serve it unchanged.
//
//	go run ./tools/snapshot -url 'http://127.0.0.1:3080/?token=...' -packages ./node_modules -graph graph.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var sourceMap = regexp.MustCompile(`(?m)^//# sourceMappingURL=.*$\n?`)

func main() {
	start := flag.String("url", "", "tokenized start URL of the running instance")
	pkgs := flag.String("packages", "node_modules", "node_modules directory of the instance")
	out := flag.String("out", "web", "output directory")
	flag.Parse()

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	u, err := url.Parse(*start)
	if err != nil {
		log.Fatal(err)
	}
	base := u.Scheme + "://" + u.Host + "/"
	get := func(p string) []byte {
		res, err := client.Get(base + p)
		if err != nil {
			log.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 {
			log.Fatalf("GET %s: %d %v", p, res.StatusCode, err)
		}
		return b
	}
	save := func(p string, b []byte) {
		if strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".css") {
			b = sourceMap.ReplaceAll(b, nil)
		}
		dst := filepath.Join(*out, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			log.Fatal(err)
		}
	}

	if res, err := client.Get(*start); err != nil {
		log.Fatal(err)
	} else {
		res.Body.Close()
	}
	index := get("")
	save("index.html", index)

	// Static shell: everything in the web frontend's dist directory.
	dist := filepath.Join(*pkgs, "@deepseek-ai", "dsh-web-frontend", "dist")
	walk(dist, func(rel, abs string) {
		if rel == "index.html" || strings.HasSuffix(rel, ".map") {
			return
		}
		b, err := os.ReadFile(abs)
		if err != nil {
			log.Fatal(err)
		}
		save(rel, b)
	})

	m := regexp.MustCompile(`__DSH_BOOT__"\] = (\{.*?\})\s*[;<\n]`).FindSubmatch(index)
	if m == nil {
		log.Fatal("boot graph not found in index.html")
	}
	var graph struct {
		Entries []struct{ ID, URL string }
	}
	if err := json.NewDecoder(strings.NewReader(string(m[1]))).Decode(&graph); err != nil {
		log.Fatal(err)
	}
	ids := map[string]string{}
	for _, e := range graph.Entries {
		ids[e.ID] = e.URL
	}
	// The bootstrap loader is referenced by index.html, not listed in the graph.
	for _, s := range regexp.MustCompile(`(?:src|href)="plugins/\?\?([^"]*)"`).FindAllSubmatch(index, -1) {
		names, rev, _ := strings.Cut(html.UnescapeString(string(s[1])), "&")
		if !strings.Contains(names, ",") {
			ids[strings.TrimSuffix(names, "/client.js")] = "plugins/??" + names + "&" + rev
		}
	}
	for id, src := range ids {
		save("plugins/"+id+"/client.js", get(src))
		lib := filepath.Join(*pkgs, filepath.FromSlash(id), "lib")
		walk(lib, func(rel, _ string) {
			name := path.Base(rel)
			chunk := !strings.Contains(rel, "/") && strings.HasPrefix(name, "client.") && strings.HasSuffix(name, ".js") &&
				name != "client.js" && name != "client.node.js" && name != "client.browser.js"
			if !chunk && !strings.HasPrefix(rel, "assets/") {
				return
			}
			p := "plugins/" + id + "/" + rel
			_, rev, _ := strings.Cut(src, "&")
			save(p, get((&url.URL{Path: p}).EscapedPath()+"?"+rev))
		})
	}
	fmt.Printf("saved %d plugins\n", len(ids))
}

func walk(root string, fn func(rel, abs string)) {
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		fn(filepath.ToSlash(rel), p)
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		log.Fatal(err)
	}
}
