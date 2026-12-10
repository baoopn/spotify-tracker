package staticsite

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func hashOf(script string) string {
	sum := sha256.Sum256([]byte(script))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func TestCSPAllowsEveryPrerenderedPage(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":            {Data: []byte(`<script>home()</script>`)},
		"404.html":              {Data: []byte(`<script>missing()</script>`)},
		"privacy.html":          {Data: []byte(`<script>privacy()</script>`)},
		"docs/index.html":       {Data: []byte(`<script>docs()</script>`)},
		"_app/immutable/x.html": {Data: []byte(`<script>skipped()</script>`)},
	}
	s := New(dist, Options{})

	for _, script := range []string{"home()", "missing()", "privacy()", "docs()"} {
		if !strings.Contains(s.csp, hashOf(script)) {
			t.Errorf("CSP lacks the hash of %q: %s", script, s.csp)
		}
	}
	if strings.Contains(s.csp, hashOf("skipped()")) {
		t.Errorf("CSP includes a hash from _app/: %s", s.csp)
	}
}

func TestServesPrerenderedPage(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":   {Data: []byte(`home`)},
		"privacy.html": {Data: []byte(`privacy page`)},
	}
	s := New(dist, Options{})

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/privacy", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "privacy page" {
		t.Fatalf("GET /privacy = %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("missing CSP header")
	}
}
