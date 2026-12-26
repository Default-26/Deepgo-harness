package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"deepgo/web"
)

func TestCompressedAssets(t *testing.T) {
	const name = "plugins/@deepseek-ai/dsh-client-ui-primitives/client.js"
	plain, err := web.Plain(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, accept := range []string{"gzip, br", ""} {
		r := httptest.NewRequest(http.MethodGet, "/"+name, nil)
		r.Header.Set("Accept-Encoding", accept)
		w := httptest.NewRecorder()
		(&Server{}).file(w, r, name)
		body := io.Reader(w.Body)
		if accept != "" {
			if body, err = gzip.NewReader(w.Body); err != nil {
				t.Fatal(err)
			}
		}
		got, err := io.ReadAll(body)
		if err != nil || !bytes.Equal(got, plain) || w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Fatalf("accept %q: %d bytes, %v", accept, len(got), err)
		}
	}
}
