package dashboard

import (
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuiltApplicationAndAssetsAreEmbedded(t *testing.T) {
	handler := Handler()

	for _, path := range []string{"/", "/favicon.svg"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("GET", path, nil))
		if recorder.Code != 200 ||
			recorder.Header().Get("Content-Security-Policy") == "" ||
			recorder.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("asset %s: %d", path, recorder.Code)
		}
	}

	files, err := fs.Glob(assets, "dist/assets/*.js")
	if err != nil || len(files) == 0 {
		t.Fatal("missing built JavaScript")
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", "/"+strings.TrimPrefix(files[0], "dist/"), nil))
	if recorder.Code != 200 || !strings.Contains(recorder.Header().Get("Cache-Control"), "immutable") {
		t.Fatal("built asset not served")
	}

	for _, path := range []string{
		"/assets/",
		"/assets/missing.js",
		"/index.html",
		"/api/v1/status",
		"/src/main.ts",
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("GET", path, nil))
		if recorder.Code != 404 {
			t.Errorf("%s exposed as %d", path, recorder.Code)
		}
	}
}
