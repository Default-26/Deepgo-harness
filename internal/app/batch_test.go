package app

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "go lang" {
			t.Error(r.URL)
		}
		io.WriteString(w, `{"results":[{"title":"Go","url":"https://go.dev","content":"A language"}]}`)
	}))
	defer srv.Close()
	out, err := webSearch(context.Background(), Search{Service: "searxng", URL: srv.URL}, `{"query":"go lang"}`)
	if err != nil || !strings.Contains(out, "https://go.dev") {
		t.Fatal(out, err)
	}
}

func TestImages(t *testing.T) {
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	ref, err := a.saveImage(png, "../../x.png")
	if err != nil || ref["name"] != "x.png" || ref["width"] != 1 {
		t.Fatal(ref, err)
	}
	if _, err := a.saveImage([]byte("not an image"), "a.png"); err == nil {
		t.Fatal("accepted text")
	}
	for _, id := range []string{"../providers.json", "sha256-00"} {
		if _, err := a.imageData(id); err == nil {
			t.Fatal("read " + id)
		}
	}
}
