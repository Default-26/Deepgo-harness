package mcp

// Sign-in for HTTP servers that use OAuth: metadata discovery, dynamic client
// registration and the authorization code flow with PKCE.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrAuth means the server wants a (new) sign-in.
var ErrAuth = errors.New("the MCP server requires signing in")

// Token is a granted sign-in, with what is needed to renew it.
type Token struct {
	Resource      string    `json:"resource"` // the server URL it was granted for
	Access        string    `json:"access_token"`
	Refresh       string    `json:"refresh_token,omitempty"`
	Expiry        time.Time `json:"expiry,omitzero"`
	TokenEndpoint string    `json:"token_endpoint"`
	ClientID      string    `json:"client_id"`
	ClientSecret  string    `json:"client_secret,omitempty"`
}

// Addresses come from the remote server, so only encrypted or local ones are used.
func safe(raw string) error {
	u, err := url.Parse(raw)
	if err == nil && u.Host != "" {
		if u.Scheme == "https" {
			return nil
		}
		if ip := net.ParseIP(u.Hostname()); u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return fmt.Errorf("refusing the sign-in address %q: it must use https", raw)
}

var plain = &http.Client{Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func getJSON(ctx context.Context, req *http.Request, out any) error {
	if err := safe(req.URL.String()); err != nil {
		return err
	}
	resp, err := plain.Do(req.WithContext(ctx))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s returned %s", req.URL.Path, resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// wellKnown inserts the well-known segment between the host and the path.
func wellKnown(raw, name string) []string {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	base := u.Scheme + "://" + u.Host + "/.well-known/" + name
	if p := strings.TrimSuffix(u.Path, "/"); p != "" {
		return []string{base + p, base}
	}
	return []string{base}
}

type metadata struct {
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
	Registration  string `json:"registration_endpoint"`
}

func discover(ctx context.Context, server string) (metadata, error) {
	var meta metadata
	if err := safe(server); err != nil {
		return meta, err
	}
	u, _ := url.Parse(server)
	issuer := u.Scheme + "://" + u.Host
	for _, at := range wellKnown(server, "oauth-protected-resource") {
		var res struct {
			Servers []string `json:"authorization_servers"`
		}
		req, err := http.NewRequest("GET", at, nil)
		if err == nil && getJSON(ctx, req, &res) == nil && len(res.Servers) > 0 {
			issuer = res.Servers[0]
			break
		}
	}
	for _, name := range []string{"oauth-authorization-server", "openid-configuration"} {
		for _, at := range wellKnown(issuer, name) {
			req, err := http.NewRequest("GET", at, nil)
			if err == nil && getJSON(ctx, req, &meta) == nil && meta.Authorization != "" && meta.Token != "" {
				if err := safe(meta.Authorization); err != nil {
					return meta, err
				}
				return meta, safe(meta.Token)
			}
		}
	}
	return meta, errors.New("the server does not describe how to sign in; set an Authorization header instead")
}

func random() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func tokenRequest(ctx context.Context, t *Token, form url.Values) error {
	form.Set("client_id", t.ClientID)
	if t.ClientSecret != "" {
		form.Set("client_secret", t.ClientSecret)
	}
	form.Set("resource", t.Resource)
	req, err := http.NewRequest("POST", t.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var out struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Seconds int    `json:"expires_in"`
	}
	if err := getJSON(ctx, req, &out); err != nil {
		return fmt.Errorf("signing in failed: %w", err)
	}
	if out.Access == "" {
		return errors.New("signing in gave no token")
	}
	t.Access = out.Access
	if out.Refresh != "" {
		t.Refresh = out.Refresh
	}
	t.Expiry = time.Time{}
	if out.Seconds > 0 {
		t.Expiry = time.Now().Add(time.Duration(out.Seconds) * time.Second)
	}
	return nil
}

// Renew gets a new access token with the refresh token.
func (t *Token) Renew(ctx context.Context) error {
	if t.Refresh == "" {
		return ErrAuth
	}
	return tokenRequest(ctx, t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}})
}

// Login starts a sign-in. The user opens the returned address; wait then
// finishes when the browser comes back, or when ctx ends.
func Login(ctx context.Context, server string) (string, func(context.Context) (*Token, error), error) {
	meta, err := discover(ctx, server)
	if err != nil {
		return "", nil, err
	}
	if meta.Registration == "" {
		return "", nil, errors.New("the server does not register apps by itself; set an Authorization header instead")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	redirect := "http://" + l.Addr().String() + "/callback"
	body, _ := json.Marshal(map[string]any{"client_name": "DeepGo", "redirect_uris": []string{redirect},
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
		"token_endpoint_auth_method": "none"})
	req, err := http.NewRequest("POST", meta.Registration, strings.NewReader(string(body)))
	if err != nil {
		l.Close()
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	var app struct {
		ID     string `json:"client_id"`
		Secret string `json:"client_secret"`
	}
	if err := getJSON(ctx, req, &app); err != nil || app.ID == "" {
		l.Close()
		return "", nil, fmt.Errorf("registering with the sign-in server failed: %v", err)
	}
	t := &Token{Resource: server, TokenEndpoint: meta.Token, ClientID: app.ID, ClientSecret: app.Secret}
	verifier, state := random(), random()
	sum := sha256.Sum256([]byte(verifier))
	auth, err := url.Parse(meta.Authorization)
	if err != nil {
		l.Close()
		return "", nil, err
	}
	q := auth.Query()
	for k, v := range map[string]string{"response_type": "code", "client_id": app.ID, "redirect_uri": redirect, "state": state,
		"code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]), "code_challenge_method": "S256", "resource": server} {
		q.Set(k, v)
	}
	auth.RawQuery = q.Encode()

	wait := func(ctx context.Context) (*Token, error) {
		type answer struct{ code, fail string }
		got := make(chan answer, 1)
		srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if r.URL.Path != "/callback" || q.Get("state") != state {
				http.NotFound(w, r)
				return
			}
			text := "Signed in. You can close this window."
			if q.Get("code") == "" {
				text = "Sign-in failed: " + q.Get("error")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, "<p>%s</p>", html.EscapeString(text))
			select {
			case got <- answer{q.Get("code"), q.Get("error")}:
			default:
			}
		})}
		go srv.Serve(l)
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			srv.Shutdown(ctx)
		}()
		select {
		case <-ctx.Done():
			return nil, errors.New("signing in timed out")
		case a := <-got:
			if a.code == "" {
				return nil, errors.New("signing in was refused: " + a.fail)
			}
			err := tokenRequest(ctx, t, url.Values{"grant_type": {"authorization_code"}, "code": {a.code},
				"redirect_uri": {redirect}, "code_verifier": {verifier}})
			return t, err
		}
	}
	return auth.String(), wait, nil
}
