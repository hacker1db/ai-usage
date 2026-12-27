package web

import (
	"log/slog"
	"net/http"
	"testing"
)

func TestStaticFilesRevalidateWithoutABody(t *testing.T) {
	s, err := New(nil, 8790, "", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	tags := map[string]string{}
	for _, path := range []string{"/static/app.css", "/static/app.js", "/tokens.css"} {
		first := serve(s, path, map[string]string{"Accept-Encoding": "gzip"})
		tag := first.Header().Get("ETag")
		if first.Code != http.StatusOK || tag == "" || first.Body.Len() == 0 {
			t.Fatalf("%s: status %d, tag %q, %d bytes", path, first.Code, tag, first.Body.Len())
		}
		if other, seen := tags[tag]; seen {
			t.Errorf("%s and %s share tag %s", path, other, tag)
		}
		tags[tag] = path

		again := serve(s, path, map[string]string{"Accept-Encoding": "gzip", "If-None-Match": tag})
		if again.Code != http.StatusNotModified || again.Body.Len() != 0 || again.Header().Get("Content-Encoding") != "" {
			t.Errorf("%s: revalidation status %d, %d bytes", path, again.Code, again.Body.Len())
		}
		stale := serve(s, path, map[string]string{"If-None-Match": `W/"old"`})
		if stale.Code != http.StatusOK || stale.Body.Len() == 0 {
			t.Errorf("%s: stale tag got status %d, %d bytes", path, stale.Code, stale.Body.Len())
		}
	}
	if missing := serve(s, "/static/none.js", nil); missing.Code != http.StatusNotFound || missing.Header().Get("ETag") != "" {
		t.Errorf("missing file: status %d, tag %q", missing.Code, missing.Header().Get("ETag"))
	}
}

func TestTokensCSSIsStableAcrossRestarts(t *testing.T) {
	first := tokensCSS()
	for range 20 {
		if tokensCSS() != first {
			t.Fatal("token order changed between builds")
		}
	}
}
