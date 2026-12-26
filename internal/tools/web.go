package tools

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// allowAddr reports whether web_fetch may connect to an address. Tests replace it.
var allowAddr = public

func public(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

// checkURL refuses anything that is not a web page on a public host.
func checkURL(ctx context.Context, u *url.URL) error {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errors.New("only http and https URLs without credentials are allowed")
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return err
	}
	for _, a := range addrs {
		if !allowAddr(a) {
			return errors.New("refused: the host is on a private or local network")
		}
	}
	return nil
}

func webClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	direct := *dialer
	// Without a proxy, check the address actually dialled: DNS may change
	// between checkURL and the connection.
	direct.Control = func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !allowAddr(ap.Addr()) {
			return errors.New("refused: the host is on a private or local network")
		}
		return nil
	}
	if req, _ := http.NewRequest("GET", "https://example.com", nil); req != nil {
		if proxy, _ := http.ProxyFromEnvironment(req); proxy == nil {
			t.Proxy, t.DialContext = nil, direct.DialContext
		} else {
			t.DialContext = dialer.DialContext
		}
	}
	return &http.Client{Transport: t, Timeout: 30 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		// A redirect to another host was not what the user approved.
		if r.URL.Hostname() != via[0].URL.Hostname() {
			return fmt.Errorf("redirects to %s; fetch that URL if wanted", r.URL.Redacted())
		}
		return checkURL(r.Context(), r.URL)
	}}
}

func fetch(ctx context.Context, env Env, mode, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if err := checkURL(ctx, u); err != nil {
		return "", err
	}
	if mode != FullAccess {
		// A URL can carry data out, so the user sees it first.
		if err := ask(ctx, env, "fetch a web page from "+u.Hostname(), u.String()); err != nil {
			return "", err
		}
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "DeepGo/0.2")
	req.Header.Set("Accept", "text/html,text/plain,application/json;q=0.9,*/*;q=0.1")
	c := webClient()
	defer c.CloseIdleConnections()
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	text := string(body)
	if binary(body[:min(len(body), 8192)]) || !utf8.ValidString(strings.ToValidUTF8(text, "")) {
		return "", errors.New("the page is not text")
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "html") {
		text = htmlText(text)
	}
	text = strings.ToValidUTF8(text, "")
	if len(text) > maxOutput {
		text = strings.ToValidUTF8(text[:maxOutput], "") + "\n... (truncated)"
	}
	if resp.StatusCode >= 400 {
		return text, fmt.Errorf("HTTP %s", resp.Status)
	}
	return text, nil
}

var (
	hidden = regexp.MustCompile(`(?is)<script\b.*?</script\s*>|<style\b.*?</style\s*>|<noscript\b.*?</noscript\s*>|<svg\b.*?</svg\s*>|<!--.*?-->`)
	link   = regexp.MustCompile(`(?is)<a\b[^>]*?\bhref="(https?://[^"]+)"[^>]*>(.*?)</a\s*>`)
	block  = regexp.MustCompile(`(?i)</?(p|div|br|li|ul|ol|tr|table|h[1-6]|section|article|header|footer|pre|blockquote)\b[^>]*>`)
	tag    = regexp.MustCompile(`(?s)<[^>]*>`)
	spaces = regexp.MustCompile(`[ \t\r\f]+`)
	blank  = regexp.MustCompile(`\n\s*\n\s*`)
)

// htmlText reduces a page to its readable text and links.
func htmlText(s string) string {
	s = hidden.ReplaceAllString(s, " ")
	s = link.ReplaceAllString(s, "$2 ($1)")
	s = block.ReplaceAllString(s, "\n")
	s = html.UnescapeString(tag.ReplaceAllString(s, ""))
	s = spaces.ReplaceAllString(s, " ")
	return strings.TrimSpace(blank.ReplaceAllString(s, "\n\n"))
}
