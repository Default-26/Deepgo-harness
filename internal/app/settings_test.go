package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSettings(t *testing.T) {
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	call := func(method, args string) (map[string]any, error) {
		v, err := a.Call(method, json.RawMessage(args))
		if err != nil {
			return nil, err
		}
		var out map[string]any
		return out, convert(v, &out)
	}
	view, err := call("settings/mutate", `{"ns":"permission","ops":[{"op":"set","path":["defaultPreset"],"value":"read-only"}],"expectedRevision":0}`)
	if err != nil {
		t.Fatal(err)
	}
	if view["revision"] != 1.0 || a.defaultMode() != "read-only" {
		t.Fatalf("got %v, mode %s", view["revision"], a.defaultMode())
	}
	if _, err := call("settings/update", `{"ns":"permission","patch":{},"expectedRevision":0}`); err == nil {
		t.Fatal("a stale write was accepted")
	}
	view, err = call("settings/update", `{"ns":"ui-theme","patch":{"preference":"dark"}}`)
	if err != nil {
		t.Fatal(err)
	}
	value := view["value"].(map[string]any)
	if value["preference"] != "dark" || value["fontSize"] != 14.0 {
		t.Fatalf("defaults and changes were not combined: %v", value)
	}
	if _, err := call("settings/update", `{"ns":"nope","patch":{}}`); err == nil {
		t.Fatal("an unknown namespace was accepted")
	}
	b, err := New(Config{Dir: a.cfg.Dir, UserHome: a.cfg.UserHome})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.prefString("ui-theme", "preference") != "dark" {
		t.Fatal("settings were not saved")
	}
}

// The UI's own "Add model provider" form must end in a provider DeepGo calls.
func TestUIProvider(t *testing.T) {
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer sk-x" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"one"},{"id":"two"}]}`)
	}))
	defer server.Close()
	found, err := a.Call("llm/discoverModels", json.RawMessage(`{"request":{"baseURL":"`+server.URL+`/v1","api":"openai-completions","apiKey":"sk-x"}}`))
	if err != nil || len(found.([]M)) != 2 {
		t.Fatal(found, err)
	}
	add := `{"ns":"llm-pi-ai","ops":[{"op":"set","path":["providers","acme"],"value":{"displayName":"Acme","apiKeyEnv":"ACME_API_KEY","api":"openai-completions","baseURL":"` + server.URL + `/v1","models":[{"id":"one"}]}}]}`
	if _, err := a.Call("settings/mutate", json.RawMessage(add)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Call("credentials/set", json.RawMessage(`{"ref":"ACME_API_KEY","value":"sk-x"}`)); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	p := a.lookupProvider("acme")
	sel := a.defaultSelection()
	a.mu.Unlock()
	if p == nil || p.APIKey != "sk-x" || sel.Provider != "acme" || sel.Model != "one" {
		t.Fatalf("provider %+v, default %+v", p, sel)
	}
	// A stored key is not sent to an address typed later.
	if _, err := a.Call("llm/discoverModels", json.RawMessage(`{"request":{"provider":"acme","baseURL":"`+server.URL+`/v1/"}}`)); err == nil {
		t.Fatal("the stored key followed a different address")
	}
	bad := `{"ns":"llm-pi-ai","ops":[{"op":"set","path":["providers","amazon-bedrock"],"value":{}}]}`
	if _, err := a.Call("settings/mutate", json.RawMessage(bad)); err == nil {
		t.Fatal("a provider with no address was accepted")
	}
}
