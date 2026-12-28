package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"deepgo/internal/llm"
	"deepgo/internal/tools"
)

const (
	maxImageBytes   = 5 << 20
	maxImages       = 10
	maxImagePixels  = 40_000_000
	maxImageSide    = 8000
	maxRecentImages = 20 // older pictures are not sent again
)

var mediaTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

var attachmentID = regexp.MustCompile(`^sha256-[0-9a-f]{64}$`)

func imageLimits() M {
	return M{"maxImageBytes": maxImageBytes, "maxImagesPerMessage": maxImages, "maxMessageImageBytes": 4 * maxImageBytes,
		"maxImagePixels": maxImagePixels, "maxImageDimension": maxImageSide, "mediaTypes": mediaTypes}
}

// saveImage checks and stores a picture, returning its durable reference.
func (a *App) saveImage(data []byte, name string) (M, error) {
	if len(data) > maxImageBytes {
		return nil, errors.New("the image is larger than 5 MB")
	}
	kind := http.DetectContentType(data)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !slices.Contains(mediaTypes, kind) {
		return nil, errors.New("only PNG, JPEG, GIF and WebP images are supported")
	}
	if cfg.Width > maxImageSide || cfg.Height > maxImageSide || cfg.Width*cfg.Height > maxImagePixels {
		return nil, errors.New("the image has too many pixels")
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
	ref := M{"attachmentId": id, "mediaType": kind, "bytes": len(data), "width": cfg.Width, "height": cfg.Height}
	if name != "" {
		ref["name"] = filepath.Base(name)
	}
	return ref, nil
}

func (a *App) imageData(id string) (string, error) {
	if !attachmentID.MatchString(id) {
		return "", errors.New("unknown attachment")
	}
	data, err := os.ReadFile(filepath.Join(a.cfg.Dir, "attachments", id))
	return base64.StdEncoding.EncodeToString(data), err
}

// loadImages fills in the bytes of the newest pictures in a conversation.
func (a *App) loadImages(msgs []llm.Message) []llm.Message {
	left := maxRecentImages
	for i := len(msgs) - 1; i >= 0; i-- {
		for j := range msgs[i].Blocks {
			b := &msgs[i].Blocks[j]
			if b.Type == "file" && b.Attachment != nil {
				*b = a.fileText(b.Attachment)
				continue
			}
			if b.Type != "image" || b.Attachment == nil {
				continue
			}
			data, err := a.imageData(b.Attachment.ID)
			if err != nil || left == 0 {
				*b = llm.Block{Type: "text", Text: "(an earlier image was left out)"}
				continue
			}
			left--
			b.Data, b.MediaType = data, b.Attachment.MediaType
		}
	}
	return msgs
}

func imagePath(raw string) string {
	var in struct {
		Path string `json:"file_path"`
	}
	json.Unmarshal([]byte(raw), &in)
	return in.Path
}

func isImage(raw string) bool {
	return slices.Contains([]string{".png", ".jpg", ".jpeg", ".gif", ".webp"}, strings.ToLower(filepath.Ext(imagePath(raw))))
}

// readImage lets the model look at a picture file.
func (a *App) readImage(env tools.Env, raw string) (string, M, error) {
	data, err := env.ReadBytes(imagePath(raw), maxImageBytes)
	if err != nil {
		return "", nil, err
	}
	ref, err := a.saveImage(data, imagePath(raw))
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("Image %s, %vx%v pixels.", imagePath(raw), ref["width"], ref["height"]), ref, nil
}
