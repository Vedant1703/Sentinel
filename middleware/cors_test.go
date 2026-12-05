package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Vedant1703/Sentinel/middleware"
)

func TestCORS(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	h := middleware.CORS([]string{"https://good.example"})(ok)

	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Origin", "https://good.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "https://good.example" || w.Code != http.StatusTeapot {
		t.Fatalf("allowed origin: headers=%v code=%d", w.Header(), w.Code)
	}

	r.Header.Set("Origin", "https://evil.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("disallowed origin got CORS headers")
	}

	r = httptest.NewRequest("OPTIONS", "/", nil)
	r.Header.Set("Origin", "https://good.example")
	r.Header.Set("Access-Control-Request-Method", "POST")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("preflight code %d", w.Code)
	}

	wildcard := middleware.CORS([]string{"*"})(ok)
	r = httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Origin", "https://anything.example")
	w = httptest.NewRecorder()
	wildcard.ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "https://anything.example" {
		t.Fatal("wildcard did not allow origin")
	}

	// A trailing slash or different case in the configured value still matches.
	sloppy := middleware.CORS([]string{"HTTPS://Good.example/"})(ok)
	r = httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Origin", "https://good.example")
	w = httptest.NewRecorder()
	sloppy.ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "https://good.example" {
		t.Fatal("origin with trailing slash or different case not matched")
	}
}
