package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"unicode/utf8"

	"deepgo/internal/document"
	"deepgo/internal/llm"
)

const maxTextFile = 200 << 10

// Upload stores an attachment before its message is sent and returns the
// receipt the message will name.
func (a *App) Upload(sessionID, name string, isImage bool, data []byte) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.find(sessionID); err != nil {
		return nil, err
	}
	name = filepath.Base(filepath.Clean("/" + name))
	var ref M
	part := M{"type": "image"}
	key := "image"
	if isImage {
		var err error
		if ref, err = a.saveImage(data, name); err != nil {
			return nil, err
		}
	} else {
		if document.Is(name) {
			text, err := document.Text(name, data)
			if err != nil {
				return nil, err
			}
			// What the model gets is the extracted text.
			data = []byte(clip(text, maxTextFile/4))
		}
		if len(data) > maxTextFile || !utf8.Valid(data) {
			return nil, errors.New("only text, PDF and Office files can be attached, text up to 200 KB")
		}
		sum := sha256.Sum256(data)
		id := "sha256-" + hex.EncodeToString(sum[:])
		dir := filepath.Join(a.cfg.Dir, "attachments")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, id), data, 0o600); err != nil {
			return nil, err
		}
		ref = M{"attachmentId": id, "name": name, "bytes": len(data)}
		part["type"], key = "file", "file"
	}
	part["attachment"] = ref
	receipt := UUID()
	if a.receipts == nil {
		a.receipts = map[string]M{}
	}
	a.receipts[sessionID+"/"+receipt] = part
	return M{"receiptId": receipt, key: ref}, nil
}

// fileText is how an attached text file reaches the model.
func (a *App) fileText(at *llm.Attachment) llm.Block {
	text := "(an attached file is no longer available)"
	if attachmentID.MatchString(at.ID) {
		if data, err := os.ReadFile(filepath.Join(a.cfg.Dir, "attachments", at.ID)); err == nil {
			text = "Attached file " + at.Name + ":\n<file>\n" + string(data) + "\n</file>"
		}
	}
	return llm.Block{Type: "text", Text: text}
}
