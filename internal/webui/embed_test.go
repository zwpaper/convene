package webui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func testDistFS() fstest.MapFS {
	return fstest.MapFS{
		".gitkeep": {
			Data: []byte(""),
		},
		"index.html": {
			Data: []byte("<!doctype html><html><body>Convene SPA</body></html>"),
		},
		"assets/app-abc123.js": {
			Data: []byte("console.log('convene');"),
		},
		"assets/app-abc123.css": {
			Data: []byte("body { margin: 0; }"),
		},
		"favicon.svg": {
			Data: []byte("<svg></svg>"),
		},
	}
}

func TestHandlerMissingIndexReturnsFalse(t *testing.T) {
	if h, ok := newHandler(fstest.MapFS{".gitkeep": {Data: []byte("")}}); ok || h != nil {
		t.Fatalf("expected (nil, false) when index.html is missing, got (%v, %v)", h, ok)
	}
	if h, ok := newHandler(nil); ok || h != nil {
		t.Fatalf("expected (nil, false) for nil FS, got (%v, %v)", h, ok)
	}
}

func TestHandlerEmbeddedConsistency(t *testing.T) {
	h, ok := Handler()
	if (h != nil) != ok {
		t.Fatalf("Handler() returned inconsistent pair: h=%v ok=%v", h, ok)
	}
}

func TestHandlerStaticAndSPARoutes(t *testing.T) {
	h, ok := newHandler(testDistFS())
	if !ok || h == nil {
		t.Fatal("expected valid handler")
	}

	t.Run("root serves index.html with no-cache", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("Cache-Control = %q, want no-cache", got)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want text/html; charset=utf-8", got)
		}
		if !strings.Contains(rec.Body.String(), "Convene SPA") {
			t.Fatalf("unexpected body: %q", rec.Body.String())
		}
	})

	t.Run("static asset under /assets/ gets immutable cache header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/app-abc123.js", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		wantCC := "public, max-age=31536000, immutable"
		if got := rec.Header().Get("Cache-Control"); got != wantCC {
			t.Fatalf("Cache-Control = %q, want %q", got, wantCC)
		}
		if !strings.Contains(rec.Body.String(), "console.log('convene')") {
			t.Fatalf("unexpected asset body: %q", rec.Body.String())
		}
	})

	t.Run("non-assets static file served directly", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/favicon.svg", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "" {
			t.Fatalf("Cache-Control = %q, want empty", got)
		}
		if !strings.Contains(rec.Body.String(), "<svg></svg>") {
			t.Fatalf("unexpected body: %q", rec.Body.String())
		}
	})

	t.Run("SPA routes fall back to index.html", func(t *testing.T) {
		for _, p := range []string{"/ready", "/blocked", "/deferred", "/trash", "/projects/CORE", "/projects/CORE/tasks/TASK-1"} {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", p, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
				t.Fatalf("GET %s Cache-Control = %q, want no-cache", p, got)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Fatalf("GET %s Content-Type = %q, want text/html; charset=utf-8", p, got)
			}
			if !strings.Contains(rec.Body.String(), "Convene SPA") {
				t.Fatalf("GET %s unexpected body: %q", p, rec.Body.String())
			}
		}
	})

	t.Run("missing /assets/ returns 404", func(t *testing.T) {
		for _, p := range []string{"/assets/missing.js", "/assets", "/assets/"} {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404", p, rec.Code)
			}
		}
	})

	t.Run("hidden dotfile .gitkeep is not served directly", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/.gitkeep", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 SPA fallback", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Convene SPA") {
			t.Fatalf("expected SPA fallback, got %q", rec.Body.String())
		}
	})

	t.Run("HEAD is allowed and non-GET/HEAD returns 405", func(t *testing.T) {
		headReq := httptest.NewRequest(http.MethodHead, "/", nil)
		headRec := httptest.NewRecorder()
		h.ServeHTTP(headRec, headReq)
		if headRec.Code != http.StatusOK {
			t.Fatalf("HEAD / status = %d, want 200", headRec.Code)
		}
		if body, _ := io.ReadAll(headRec.Body); len(body) != 0 {
			t.Fatalf("expected empty HEAD body, got %q", string(body))
		}

		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			req := httptest.NewRequest(method, "/", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s / status = %d, want 405", method, rec.Code)
			}
		}
	})
}
