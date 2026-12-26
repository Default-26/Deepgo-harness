// Package web holds the web UI copied from DeepSeek Harness (MIT), see NOTICE.
package web

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
)

// Files is the UI snapshot written by tools/snapshot.
//
//go:embed index.html manifest.webmanifest *.svg *.png assets plugins
var Files embed.FS

// Read returns a UI file. Large scripts and styles are stored as name.gz to
// keep the binary small; compressed reports that data is still gzipped.
func Read(name string) (data []byte, compressed bool, err error) {
	if data, err = Files.ReadFile(name); err == nil {
		return data, false, nil
	}
	if gz, gzErr := Files.ReadFile(name + ".gz"); gzErr == nil {
		return gz, true, nil
	}
	return nil, false, err
}

// Plain returns a UI file uncompressed.
func Plain(name string) ([]byte, error) {
	data, compressed, err := Read(name)
	if err != nil || !compressed {
		return data, err
	}
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}
