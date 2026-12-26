// Command compress gzips the large scripts and styles under web/. Run it after
// tools/snapshot and tools/brand, from the repository root.
package main

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"log"
	"os"
	"path/filepath"
)

func main() {
	err := filepath.WalkDir("web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || (filepath.Ext(p) != ".js" && filepath.Ext(p) != ".css") {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil || len(data) <= 2048 {
			return err
		}
		var out bytes.Buffer
		w, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
		w.Write(data)
		w.Close()
		if err := os.WriteFile(p+".gz", out.Bytes(), 0o644); err != nil {
			return err
		}
		return os.Remove(p)
	})
	if err != nil {
		log.Fatal(err)
	}
}
