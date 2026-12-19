package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWizardAssets(t *testing.T) {
	handler := Handler()
	for _, name := range []string{"index.html", "app.css", "app.js", "en.js"} {
		t.Run(name, func(t *testing.T) {
			path := "/" + name
			if name == "index.html" {
				path = "/"
			}
			want, err := files.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != 200 || len(want) == 0 || !bytes.Equal(w.Body.Bytes(), want) {
				t.Fatalf("%s returned %d and %d bytes", path, w.Code, w.Body.Len())
			}
		})
	}
}
