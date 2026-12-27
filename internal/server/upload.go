package server

import (
	"io"
	"net/http"
)

const maxUpload = 10 << 20

// upload takes the raw bytes of an attachment. The content type cannot be sent
// cross-site without a preflight.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/octet-stream" {
		http.Error(w, "POST application/octet-stream required", http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxUpload))
	var value any
	if err == nil {
		value, err = s.App.Upload(q.Get("sessionId"), q.Get("name"), q.Get("mediaType") != "", data)
	}
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": map[string]any{
			"code": "session/attachment-invalid", "message": err.Error(), "details": map[string]any{}}})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "value": value})
}
