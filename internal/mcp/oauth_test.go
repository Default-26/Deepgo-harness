package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestLogin(t *testing.T) {
	var base, challenge string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(v any) { json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			reply(map[string]any{"authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "registration_endpoint": base + "/register"})
		case "/register":
			reply(map[string]any{"client_id": "app1"})
		case "/token":
			r.ParseForm()
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			ok := r.Form.Get("grant_type") == "refresh_token" && r.Form.Get("refresh_token") == "r1" ||
				r.Form.Get("code") == "c1" && base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
			if !ok {
				w.WriteHeader(400)
				return
			}
			reply(map[string]any{"access_token": "a-" + r.Form.Get("grant_type"), "refresh_token": "r1", "expires_in": 60})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base = srv.URL
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	address, wait, err := Login(ctx, base+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.Parse(address)
	challenge = q.Query().Get("code_challenge")
	back := q.Query().Get("redirect_uri")
	go func() {
		// A forged callback with the wrong state is ignored.
		for _, state := range []string{"wrong", q.Query().Get("state")} {
			if resp, err := http.Get(back + "?code=c1&state=" + state); err == nil {
				resp.Body.Close()
			}
		}
	}()
	token, err := wait(ctx)
	if err != nil || token.Access != "a-authorization_code" {
		t.Fatal(token, err)
	}
	if err := token.Renew(ctx); err != nil || token.Access != "a-refresh_token" {
		t.Fatal(token, err)
	}
	if _, _, err := Login(ctx, "http://example.com/mcp"); err == nil {
		t.Fatal("accepted an unencrypted remote server")
	}
}
