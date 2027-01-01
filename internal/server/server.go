// Package server exposes the app to the web UI over HTTP and one WebSocket.
package server

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"deepgo/internal/app"
	"deepgo/internal/term"
	"deepgo/web"
)

//go:embed fixtures
var fixtures embed.FS

const cookieName = "deepgo_session"

// Server handles all requests for one app.
type Server struct {
	App   *app.App
	Token string
	// Addr is the listen address; requests naming another host are refused,
	// which stops DNS rebinding.
	Addr string
	// Terminals backs the terminal panel; nil turns it off.
	Terminals *term.Manager
}

func (s *Server) cookieValue() string {
	sum := sha256.Sum256([]byte("cookie:" + s.Token))
	return hex.EncodeToString(sum[:])
}

func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (s *Server) hostAllowed(host string) bool {
	_, port, _ := net.SplitHostPort(s.Addr)
	return host == "127.0.0.1:"+port || host == "localhost:"+port
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.hostAllowed(r.Host) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if t := r.URL.Query().Get("token"); t != "" && r.URL.Path == "/" && equal(t, s.Token) {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.cookieValue(), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	c, err := r.Cookie(cookieName)
	authed := err == nil && equal(c.Value, s.cookieValue())
	// The manifest and icons are fetched without cookies.
	public := r.URL.Path == "/manifest.webmanifest" || strings.HasSuffix(r.URL.Path, ".png") || strings.HasSuffix(r.URL.Path, ".svg")
	if !authed && !public {
		http.Error(w, "open the URL with ?token=... printed by deepgo", http.StatusUnauthorized)
		return
	}
	if s.local(w, r) {
		return
	}
	switch {
	case r.URL.Path == "/api/remote.mux":
		s.stream(w, r)
	case r.URL.Path == "/api/present.host" && r.Method == http.MethodGet:
		writeJSON(w, s.App.DesktopHost())
	case r.URL.Path == "/api/present.open" && r.Method == http.MethodGet:
		// The "Open with" menu asks which applications can open the file; DeepGo
		// offers none, so the card keeps its open and reveal actions.
		w.Header().Set("content-type", "application/json")
		w.Write([]byte("[]"))
	case r.URL.Path == "/api/present.open" && r.Method == http.MethodPost:
		s.presentOpen(w, r)
	case r.URL.Path == "/api/session/uploadFileBinary":
		s.upload(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/"):
		s.rpc(w, r)
	case r.URL.Path == "/open-in-app/apps":
		writeJSON(w, map[string]any{"apps": []any{}})
	case strings.HasPrefix(r.URL.Path, "/plugins/"):
		s.plugins(w, r)
	default:
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		s.file(w, r, p)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func contentType(p string) string {
	switch path.Ext(p) {
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".webmanifest":
		return "application/manifest+json"
	}
	return mime.TypeByExtension(path.Ext(p))
}

func (s *Server) file(w http.ResponseWriter, r *http.Request, p string) {
	data, compressed, err := web.Read(p)
	if err == nil && compressed {
		w.Header().Set("Vary", "Accept-Encoding")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
		} else {
			data, err = web.Plain(p)
		}
	}
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType(p))
	w.Header().Set("Cache-Control", "no-cache")
	if p == "index.html" {
		data = bytes.Replace(data, []byte("</body>"), []byte(`<script src="/deepgo.js" defer></script></body>`), 1)
	}
	w.Write(data)
}

// plugins serves single files and the combined "plugins/??a,b&rev=" form.
func (s *Server) plugins(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/plugins/" {
		s.file(w, r, strings.TrimPrefix(path.Clean(r.URL.Path), "/"))
		return
	}
	list, ok := strings.CutPrefix(r.URL.RawQuery, "?")
	if !ok {
		http.NotFound(w, r)
		return
	}
	list, _, _ = strings.Cut(list, "&")
	var out bytes.Buffer
	for _, name := range strings.Split(list, ",") {
		name = strings.ReplaceAll(name, "%40", "@")
		data, err := web.Plain("plugins/" + name)
		if err != nil {
			http.Error(w, "not found: "+name, http.StatusNotFound)
			return
		}
		out.Write(data)
		out.WriteByte('\n')
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Write(out.Bytes())
}

type failure struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Details struct{} `json:"details"`
}

func failed(err error) failure {
	code := "gateway/internal"
	if errors.Is(err, app.ErrUnsupported) {
		code = "deepgo/unsupported"
	}
	return failure{Code: code, Message: err.Error()}
}

func (s *Server) rpc(w http.ResponseWriter, r *http.Request) {
	// A JSON content type cannot be sent cross-site without a preflight.
	if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "POST application/json required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RPCID   string `json:"rpcId"`
		Method  string `json:"method"`
		Payload struct {
			Args json.RawMessage `json:"args"`
		} `json:"payload"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxMessage)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	value, err := s.call(method, req.Payload.Args)
	result := map[string]any{"ok": err == nil}
	if err != nil {
		result["error"] = failed(err)
		log.Printf("%s: %v", method, err)
	} else if value != nil {
		result["value"] = value
	}
	writeJSON(w, map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": result})
}

func (s *Server) call(method string, raw json.RawMessage) (any, error) {
	switch method {
	case "$events/result":
		var in struct {
			EventID string `json:"eventId"`
			Outcome struct {
				Kind  string `json:"kind"`
				Value any    `json:"value"`
			} `json:"outcome"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if in.Outcome.Kind == "result" {
			s.App.Answer(in.EventID, in.Outcome.Value)
		} else {
			s.App.Answer(in.EventID, nil)
		}
		return nil, nil
	// Features with nothing to report.
	case "agentPresets/list":
		return json.RawMessage(`{"presets":[{"id":"standard","isDefault":true,"name":"Standard","description":"DeepGo's built-in tools for everyday coding tasks."}],"defaultPreset":"standard","defaultOptions":[]}`), nil
	case "deviceHub/reportBrowserDetails", "deviceHub/reportRecognition":
		return nil, nil
	case "dynamicCordisRunner/syncInspectManifest":
		return nil, nil
	case "remoteConnection/status":
		// DeepGo listens on loopback only, so there is no address to pair with.
		return map[string]any{"url": "http://127.0.0.1", "availability": "unreachable-host",
			"loginUrlAllowed": false, "ticket": "none", "pollIntervalMs": 60000}, nil
	case "remoteConnection/pairingRequests":
		return map[string]any{"requests": []any{}, "pollIntervalMs": 60000}, nil
	case "deviceHub/list":
		return map[string]any{"hostId": "deepgo", "currentDeviceId": nil, "devices": []any{}, "pollIntervalMs": 60000}, nil
	case "skills/list":
		return []any{}, nil
	}
	if strings.HasPrefix(method, "terminal/") && s.Terminals != nil {
		return s.terminalCall(method, raw)
	}
	if data, err := fixtures.ReadFile("fixtures/" + strings.ReplaceAll(method, "/", ".") + ".json"); err == nil {
		return json.RawMessage(data), nil
	}
	return s.App.Call(method, raw)
}

// queue decouples publishers from a slow socket.
type queue struct {
	mu    sync.Mutex
	items [][]byte
	size  int
	full  bool
	wake  chan struct{}
}

// A window this far behind is dropped; it reconnects and redraws.
const maxQueued = 64 << 20

func (q *queue) push(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		log.Printf("encoding frame: %v", err)
		return
	}
	q.mu.Lock()
	q.size += len(data)
	if q.size > maxQueued {
		q.full, q.items = true, nil
	} else if !q.full {
		q.items = append(q.items, data)
	}
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

var topics = map[string]string{
	"$events": "$events", "session/follow": "session", "session/control": "control",
	"workspace/follow": "workspace", "sessionStatus/follow": "status",
}

// static holds the first item of streams that never change afterwards.
var static = map[string]string{
	"remoteAccess/follow":     `{"type":"baseline","owner":true}`,
	"account/watch":           `{"type":"snapshot","state":{"status":"signed-out","attempt":null,"links":{"usageUrl":"https://platform.deepseek.com/usage","topUpUrl":"https://platform.deepseek.com/top_up"}}}`,
	"connectorAccounts/watch": `{"accounts":[]}`,
	"terminal/watch":          `[]`,
	"job/list":                `{"type":"rows","jobs":[]}`,
	"deviceHub/presence":      `{"hostId":"deepgo","recognition":"browser-profile"}`,
}

func pluginBaseline() json.RawMessage {
	index, err := fs.ReadFile(web.Files, "index.html")
	if err != nil {
		return nil
	}
	_, rest, ok := bytes.Cut(index, []byte(`__DSH_BOOT__"] = `))
	if !ok {
		return nil
	}
	var graph json.RawMessage
	if json.NewDecoder(bytes.NewReader(rest)).Decode(&graph) != nil {
		return nil
	}
	out, _ := json.Marshal(map[string]any{"type": "baseline", "graph": graph})
	return out
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	ws, err := upgrade(w, r)
	if err != nil {
		return
	}
	q := &queue{wake: make(chan struct{}, 1)}
	done := make(chan struct{})
	closers := map[string]func(){}
	terminals := map[string]*term.Attachment{}
	defer func() {
		close(done)
		ws.conn.Close()
		for _, c := range closers {
			c()
		}
	}()
	go func() {
		ping := time.NewTicker(20 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-done:
				return
			case <-ping.C:
				ws.write(0x9, nil)
			case <-q.wake:
				q.mu.Lock()
				items, full := q.items, q.full
				q.items, q.size = nil, 0
				q.mu.Unlock()
				if full {
					ws.conn.Close()
					return
				}
				for _, data := range items {
					if ws.write(0x1, data) != nil {
						ws.conn.Close()
						return
					}
				}
			}
		}
	}()
	for {
		data, err := ws.read()
		if err != nil {
			return
		}
		var m struct {
			Type     string `json:"type"`
			StreamID string `json:"streamId"`
			Endpoint string `json:"endpoint"`
			Payload  struct {
				Args struct {
					SessionID string `json:"sessionId"`
					AgentID   string `json:"agentId"`
					ID        string `json:"id"`
					Request   struct {
						Address struct {
							SessionID string `json:"sessionId"`
							ChildID   string `json:"childSessionId"`
						} `json:"address"`
					} `json:"request"`
				} `json:"args"`
			} `json:"payload"`
			Value term.Command `json:"value"`
		}
		if json.Unmarshal(data, &m) != nil {
			return
		}
		id := m.StreamID
		switch m.Type {
		case "item":
			if t := terminals[id]; t != nil && !t.Input(m.Value) {
				return
			}
		case "cancel":
			if c := closers[id]; c != nil {
				c()
				delete(closers, id)
				delete(terminals, id)
			}
		case "open":
			if closers[id] != nil {
				continue
			}
			item := func(v any) { q.push(map[string]any{"type": "item", "streamId": id, "value": v}) }
			if strings.HasPrefix(m.Endpoint, "terminal/") && s.Terminals != nil {
				args := m.Payload.Args
				session := args.AgentID
				if session == "" {
					session = args.SessionID
				}
				var err error
				switch m.Endpoint {
				case "terminal/watch":
					closers[id] = s.Terminals.Watch(session, func(list []term.Info) { item(list) })
				case "terminal/retain":
					// Terminals live as long as DeepGo, so there is nothing to hold.
					if err = s.Terminals.Exists(session, args.ID); err == nil {
						item(map[string]any{"type": "retained"})
						closers[id] = func() {}
					}
				case "terminal/attach":
					var t *term.Attachment
					if t, err = s.Terminals.Attach(session, args.ID, item); err == nil {
						terminals[id], closers[id] = t, t.Detach
					}
				default:
					err = app.ErrUnsupported
				}
				if err != nil {
					q.push(map[string]any{"type": "error", "streamId": id, "error": failed(err)})
				}
			} else if topic, ok := topics[m.Endpoint]; ok {
				stop, err := s.App.Subscribe(&app.Sub{Topic: topic, SessionID: cmp.Or(m.Payload.Args.Request.Address.ChildID, m.Payload.Args.Request.Address.SessionID), Send: item})
				if err != nil {
					q.push(map[string]any{"type": "error", "streamId": id, "error": failed(err)})
					continue
				}
				closers[id] = stop
			} else if v, ok := static[m.Endpoint]; ok {
				item(json.RawMessage(v))
			} else if m.Endpoint == "pluginEvents/follow" {
				item(pluginBaseline())
			} else {
				q.push(map[string]any{"type": "error", "streamId": id, "error": failed(app.ErrUnsupported)})
			}
		}
	}
}

func (s *Server) presentOpen(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	seq, err1 := strconv.Atoi(q.Get("seq"))
	index, err2 := strconv.Atoi(q.Get("index"))
	if err1 != nil || err2 != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := s.App.OpenPresented(q.Get("sessionId"), seq, index, q.Get("action") == "reveal"); err != nil {
		http.Error(w, "file unavailable", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
