package web

import (
	"compress/gzip"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serve(h http.Handler, path string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host, r.RemoteAddr = "127.0.0.1:8790", "127.0.0.1:5000"
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestStaticFilesCompressToTheSameContent(t *testing.T) {
	s, err := New(nil, 8790, "", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/static/app.css", "/static/app.js", "/tokens.css"} {
		plain := serve(s, path, nil)
		packed := serve(s, path, map[string]string{"Accept-Encoding": "br, gzip"})
		if plain.Header().Get("Content-Encoding") != "" || packed.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s: encodings %q and %q", path, plain.Header().Get("Content-Encoding"), packed.Header().Get("Content-Encoding"))
		}
		if packed.Header().Get("Content-Length") != "" || packed.Header().Get("Vary") != "Accept-Encoding" {
			t.Errorf("%s: headers %v", path, packed.Header())
		}
		if packed.Body.Len()*2 > plain.Body.Len() {
			t.Errorf("%s: %d bytes compressed to only %d", path, plain.Body.Len(), packed.Body.Len())
		}
		zr, err := gzip.NewReader(packed.Body)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(zr)
		if err != nil || string(got) != plain.Body.String() {
			t.Errorf("%s: decompressed body differs (%v)", path, err)
		}
	}
}

func TestCompressionIsSkippedWhenItCannotHelp(t *testing.T) {
	large := strings.Repeat("a", 4*minCompressBytes)
	cases := map[string]struct {
		accept, contentType, body string
		status                    int
	}{
		"not accepted":      {"", "text/html", large, 200},
		"refused":           {"gzip;q=0, *", "text/html", large, 200},
		"small":             {"gzip", "application/json", "{}", 200},
		"binary":            {"gzip", "application/octet-stream", large, 200},
		"partial content":   {"gzip", "text/css", large, 206},
		"not modified":      {"gzip", "text/css", "", 304},
		"error status kept": {"gzip", "application/json", large, 503},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := compressed(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", c.contentType)
				w.WriteHeader(c.status)
				if c.body != "" {
					_, _ = io.WriteString(w, c.body)
				}
			}))
			rec := serve(h, "/", map[string]string{"Accept-Encoding": c.accept})
			if rec.Code != c.status || rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != c.body {
				t.Errorf("status %d, encoding %q, %d bytes", rec.Code, rec.Header().Get("Content-Encoding"), rec.Body.Len())
			}
		})
	}
}

func TestAcceptsGzip(t *testing.T) {
	for header, want := range map[string]bool{
		"gzip": true, "br, GZIP;q=0.5": true, "*": true, "gzip;q=0": false, "gzip; q=0.0, *": false, "br": false, "": false, "*;q=0": false,
	} {
		if got := acceptsGzip([]string{header}); got != want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", header, got, want)
		}
	}
}

func TestHeadIsNotCompressed(t *testing.T) {
	s, err := New(nil, 8790, "", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodHead, "/static/app.css", nil)
	r.Host, r.RemoteAddr = "127.0.0.1:8790", "127.0.0.1:5000"
	r.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "" || rec.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("status %d, headers %v", rec.Code, rec.Header())
	}
}

func TestPanicLeavesTheGzipStreamUnfinished(t *testing.T) {
	h := compressed(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, strings.Repeat("a", 4*minCompressBytes))
		panic(http.ErrAbortHandler)
	}))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	func() {
		defer func() { _ = recover() }()
		h.ServeHTTP(rec, r)
	}()
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		return
	}
	if _, err := io.ReadAll(zr); err == nil {
		t.Error("a truncated response looked complete")
	}
}

func TestMatchesTag(t *testing.T) {
	for header, want := range map[string]bool{
		`W/"a"`: true, `"a"`: true, `W/"b", W/"a"`: true, "*": true, `W/"b"`: false, "": false,
	} {
		if got := matchesTag([]string{header}, `W/"a"`); got != want {
			t.Errorf("matchesTag(%s) = %v, want %v", header, got, want)
		}
	}
}
