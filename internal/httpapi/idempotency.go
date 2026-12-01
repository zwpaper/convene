package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/zwpaper/convene/internal/service"
)

func buildIdempotencyInput(r *http.Request, body []byte) *service.IdempotencyInput {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		return nil
	}
	return &service.IdempotencyInput{
		Key:         key,
		Method:      r.Method,
		Path:        r.URL.Path,
		RequestHash: computeRequestHash(r.Method, r.URL.Path, body),
	}
}

func computeRequestHash(method, path string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(method))
	h.Write([]byte("\n"))
	h.Write([]byte(path))
	h.Write([]byte("\n"))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func writeIdempotencyReplay(w http.ResponseWriter, replay *service.IdempotencyReplay) {
	var meta struct {
		Version int64 `json:"version"`
	}
	if err := json.Unmarshal(replay.Body, &meta); err == nil && meta.Version > 0 {
		w.Header().Set("ETag", formatETag(meta.Version))
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Idempotency-Replayed", "true")
	w.WriteHeader(replay.Status)
	_, _ = w.Write(replay.Body)
}
