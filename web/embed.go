// Package web holds the web UI copied from DeepSeek Harness (MIT), see NOTICE.
package web

import "embed"

// Files is the UI snapshot written by tools/snapshot.
//
//go:embed index.html manifest.webmanifest *.svg *.png assets plugins
var Files embed.FS
