package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"deepgo/internal/app"
)

func TestAccessControl(t *testing.T) {
	a, err := app.New(app.Config{Dir: t.TempDir(), UserHome: t.TempDir(), DefaultModel: "m", MaxSteps: 2})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{App: a, Token: "secret-token", Addr: "127.0.0.1:3080"}
	do := func(target, host, origin, cookie string) int {
		r := httptest.NewRequest("GET", target, nil)
		r.Host = host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	for _, c := range []struct {
		name, target, host, origin, cookie string
		want                               int
	}{
		{"no cookie", "/", "127.0.0.1:3080", "", "", 401},
		{"wrong token", "/?token=nope", "127.0.0.1:3080", "", "", 401},
		{"token", "/?token=secret-token", "127.0.0.1:3080", "", "", 303},
		{"cookie", "/", "127.0.0.1:3080", "", s.cookieValue(), 200},
		{"rebinding", "/", "evil.example:3080", "", s.cookieValue(), 403},
		{"cross origin", "/", "127.0.0.1:3080", "http://evil.example", s.cookieValue(), 403},
		{"combo", "/plugins/??@deepseek-ai/dsh-api-gateway/client.js&rev=1", "127.0.0.1:3080", "", s.cookieValue(), 200},
		{"traversal", "/plugins/??../embed.go", "127.0.0.1:3080", "", s.cookieValue(), 404},
	} {
		if got := do(c.target, c.host, c.origin, c.cookie); got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
}

func TestRPC(t *testing.T) {
	a, err := app.New(app.Config{Dir: t.TempDir(), UserHome: t.TempDir(), DefaultModel: "m", MaxSteps: 2})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{App: a, Token: "t", Addr: "127.0.0.1:3080"}
	for method, ok := range map[string]bool{"session/list": true, "models/catalog": true, "nope/nothing": false} {
		r := httptest.NewRequest("POST", "/api/"+method, strings.NewReader(`{"rpcId":"1","payload":{"args":{}}}`))
		r.Host = "127.0.0.1:3080"
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: cookieName, Value: s.cookieValue()})
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var res struct{ Result struct{ OK bool } }
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || res.Result.OK != ok {
			t.Errorf("%s: %s", method, w.Body)
		}
	}
}
