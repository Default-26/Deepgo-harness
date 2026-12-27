package app

import (
	"strings"
	"testing"

	"deepgo/internal/llm"
)

func TestProviderKeys(t *testing.T) {
	a, err := New(Config{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	p := Provider{Format: llm.OpenAI, BaseURL: "https://api.example.com/v1", APIKey: "secret", Models: []string{" m ", "m", ""}}
	if err = a.SaveProvider(p); err != nil {
		t.Fatal(err)
	}
	listed := a.Providers()
	if len(listed) != 1 || listed[0].APIKey != "" || !listed[0].HasKey || len(listed[0].Models) != 1 {
		t.Fatalf("%+v", listed)
	}
	p = listed[0]
	if got, _ := a.complete(p); got.APIKey != "secret" {
		t.Fatal("the stored key was not reused")
	}
	p.BaseURL = "https://elsewhere.example.com"
	if got, _ := a.complete(p); got.APIKey != "" {
		t.Fatal("the key followed a changed address")
	}
	for _, bad := range []string{"", "ftp://x", "https://user@host"} {
		p.BaseURL = bad
		if a.SaveProvider(p) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	names := ""
	for _, g := range a.catalog()["groups"].([]any) {
		if m, ok := g.(M); ok {
			names += m["id"].(string)
		}
	}
	if !strings.Contains(names, listed[0].ID) {
		t.Fatal("provider missing from the model list")
	}
	a.DeleteProvider(listed[0].ID)
	if len(a.Providers()) != 0 {
		t.Fatal("not deleted")
	}
}
