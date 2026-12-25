package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The whole flow against a fake API: add, edit the file, upload.
func TestRun(t *testing.T) {
	var osc string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/api/0.6/node/1":
			io.WriteString(w, `<osm><node id="1" version="5" lat="1" lon="2"><tag k="a" v="b"/></node></osm>`)
		case "/api/0.6/changeset/create":
			io.WriteString(w, "8")
		case "/api/0.6/changeset/8/upload":
			osc = string(b)
		}
	}))
	defer srv.Close()
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("L0ED_API", srv.URL+"/api/0.6")
	t.Setenv("L0ED_TOKEN", "tok")
	if err := run([]string{"add", "n1"}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"upload", "-m", "x"}); err == nil || !strings.Contains(err.Error(), "nothing to upload") {
		t.Fatal("unchanged session uploaded:", err)
	}
	path := filepath.Join(state, "l0ed", "session.l0l")
	b, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(b), "a = b", "a = c", 1)), 0o600)
	if err := run([]string{"upload"}); err == nil || !strings.Contains(err.Error(), "comment") {
		t.Fatal("uploaded without comment:", err)
	}
	if err := run([]string{"upload", "-m", "x"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(osc, `<node id="1" version="5"`) || !strings.Contains(osc, `v="c"`) {
		t.Error(osc)
	}
	if b, _ := os.ReadFile(path); len(b) != 0 {
		t.Error("session not cleared after upload")
	}
}

// A point with a negative latitude is an argument, not a flag.
func TestRunNegativePoint(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.String()
		io.WriteString(w, `<osm><node id="1" version="1" lat="-33.8568" lon="151.2153"/></osm>`)
	}))
	defer srv.Close()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("L0ED_API", srv.URL+"/api/0.6/")
	if err := run([]string{"add", "-33.8568,151.2153"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "/api/0.6/map?bbox=151.21500,-33.85710,") {
		t.Error(got)
	}
}

// An empty area is a valid answer: no error, so the editor can open.
func TestRunEmptyArea(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<osm version="0.6"><bounds minlat="59.9997" minlon="29.9997" maxlat="60.0003" maxlon="30.0003"/></osm>`)
	}))
	defer srv.Close()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("L0ED_API", srv.URL+"/api/0.6/")
	if err := run([]string{"add", "60,30"}); err != nil {
		t.Fatal(err)
	}
	srv.Close() // a failed download is still an error
	if err := run([]string{"add", "60,30"}); err == nil {
		t.Error("failed download not reported")
	}
}
