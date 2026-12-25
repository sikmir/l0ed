package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testAPI = "https://api.example.org/api/0.6/"

const baseXML = `<?xml version="1.0" encoding="UTF-8"?>
<osm version="0.6">
 <node id="1" version="3" lat="10.0" lon="20.0" user="a" uid="1" changeset="9"><tag k="amenity" v="cafe"/></node>
 <node id="2" version="1" lat="10.1" lon="20.1"/>
 <node id="3" version="1" lat="10.2" lon="20.2"/>
 <way id="10" version="2"><nd ref="2"/><nd ref="3"/><tag k="highway" v="path"/></way>
</osm>`

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func newSession(t *testing.T) (*Session, *Client) {
	t.Helper()
	s, err := Open(t.TempDir(), testAPI)
	if err != nil {
		t.Fatal(err)
	}
	return s, &Client{API: testAPI}
}

func TestSession(t *testing.T) {
	s, c := newSession(t)
	if err := s.Add(c, []string{writeTemp(t, "a.osm", baseXML)}, false); err != nil {
		t.Fatal(err)
	}
	want := "node 1: 10.0, 20.0\n  amenity = cafe\n\nway 10\n  highway = path\n  nd 2\n  nd 3\n\nnode 2: 10.1, 20.1\nnode 3: 10.2, 20.2\n"
	if s.Text != want {
		t.Fatalf("text:\n%s", s.Text)
	}
	if r := s.Check(); r.Changes != 0 || len(r.Issues) != 0 {
		t.Fatalf("unchanged: %+v", r)
	}

	// Persisted and reloaded.
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(s.dir, testAPI)
	if err != nil || s2.Text != want || len(s2.Base) != 4 {
		t.Fatalf("reopen: %v %d", err, len(s2.Base))
	}
	if _, err := Open(s.dir, "https://other/api/0.6/"); err == nil {
		t.Error("API mismatch not detected")
	}

	// Coordinates written differently are not a change.
	edited := strings.Replace(want, "node 2: 10.1, 20.1", "node 2: 10.10, 20.100", 1)
	edited = strings.Replace(edited, "amenity = cafe", "amenity = restaurant", 1)
	edited = strings.Replace(edited, "  nd 3\n", "  nd 3\n  nd -1\n", 1)
	edited += "node -1: 10.3, 20.3\n-node 7\nchangeset\n  comment = test\n"
	s.SetText(edited)
	r := s.Check()
	if !r.Severe || !strings.Contains(r.Issues[0].Msg, "No base data for node 7") {
		t.Fatalf("expected missing base: %+v", r.Issues)
	}
	s.SetText(strings.Replace(edited, "-node 7\n", "", 1))
	r = s.Check()
	if r.Severe || r.Changes != 3 || r.Comment() != "test" {
		t.Fatalf("report: %+v", r)
	}
	if r.Summary != "node: 1 created, 1 modified; way: 1 modified" {
		t.Error(r.Summary)
	}
	osc := WriteOSC(r.Export, 42)
	for _, w := range []string{
		`<create>
    <node id="-1" version="1" lat="10.3" lon="20.3" changeset="42"/>
  </create>
  <modify>
    <node id="1" version="3" lat="10.0" lon="20.0" changeset="42">`,
		`<tag k="amenity" v="restaurant"/>`,
		`<way id="10" version="2" changeset="42">
      <nd ref="2"/>
      <nd ref="3"/>
      <nd ref="-1"/>`,
	} {
		if !strings.Contains(osc, w) {
			t.Errorf("osc lacks %s\n%s", w, osc)
		}
	}

	// Revert.
	if n := s.Revert(); n != 2 {
		t.Errorf("reverted %d", n)
	}
	if strings.Contains(s.Text, "restaurant") || !strings.Contains(s.Text, "node -1") {
		t.Error(s.Text)
	}
}

func TestDeleteOrder(t *testing.T) {
	s, c := newSession(t)
	s.Add(c, []string{writeTemp(t, "a.osm", baseXML)}, false)
	s.SetText("-way 10\n-node 2\n-node 3\n")
	r := s.Check()
	if r.Severe || r.Changes != 3 {
		t.Fatalf("%+v", r)
	}
	osc := WriteOSC(r.Export, 0)
	if strings.Index(osc, `<way id="10"`) > strings.Index(osc, `<node id="2"`) {
		t.Error("ways must be deleted before nodes\n" + osc)
	}
}

func TestConflicts(t *testing.T) {
	s, c := newSession(t)
	s.Add(c, []string{writeTemp(t, "a.osm", baseXML)}, false)
	s.SetText(strings.Replace(s.Text, "amenity = cafe", "amenity = bar", 1))
	newer := `<osm><node id="1" version="4" lat="10.0" lon="20.0"><tag k="amenity" v="pub"/></node>
<node id="2" version="2" lat="11" lon="21"/></osm>`
	s.Add(c, []string{writeTemp(t, "b.osm", newer)}, false)
	if !strings.Contains(s.Text, "#   amenity = bar") || !strings.Contains(s.Text, "!node 1: 10.0, 20.0\n  amenity = pub") {
		t.Fatalf("conflict not marked:\n%s", s.Text)
	}
	// Node 2 was not edited, so it is updated quietly.
	if !strings.Contains(s.Text, "\nnode 2: 11, 21\n") || s.Base["node2"].Version != 2 {
		t.Fatalf("node 2 not updated:\n%s", s.Text)
	}
	if r := s.Check(); !r.Severe {
		t.Fatal("conflict must block the upload")
	}
	// Resolving: drop the '!' and keep the server version plus an edit.
	s.SetText(strings.Replace(s.Text, "!node 1", "node 1", 1))
	r := s.Check()
	if r.Severe {
		t.Fatalf("%+v", r.Issues)
	}
	for _, o := range r.Export {
		if o.ID == 1 && o.Version != 4 {
			t.Errorf("version %d, want 4", o.Version)
		}
	}
}

func TestOsmChangeInput(t *testing.T) {
	s, c := newSession(t)
	s.SetText("node -1: 1, 2\n  a = b\n")
	osc := `<osmChange version="0.6"><create>
<node id="5" lat="1" lon="1" version="1"/><node id="-1" lat="2" lon="2" version="1"/>
<way id="6" version="1"><nd ref="5"/><nd ref="-1"/><tag k="highway" v="path"/></way>
</create></osmChange>`
	s.Add(c, []string{writeTemp(t, "c.osc", osc)}, false)
	data, iss := Parse(s.Text)
	if len(iss) != 0 {
		t.Fatalf("%v\n%s", iss, s.Text)
	}
	ids := map[int64]bool{}
	for _, o := range data {
		if o.ID >= 0 || ids[o.ID] {
			t.Fatalf("bad renumbering:\n%s", s.Text)
		}
		ids[o.ID] = true
	}
}

func TestReplace(t *testing.T) {
	s, c := newSession(t)
	s.SetText("node -1: 1, 2\n  a = b\n")
	s.Add(c, []string{writeTemp(t, "a.osm", baseXML)}, true)
	if strings.Contains(s.Text, "node -1") || len(s.Base) != 4 {
		t.Fatal(s.Text)
	}
}

// /way/N/full lists the nodes first: a long way must not be cut off.
func TestLongWayFull(t *testing.T) {
	var b strings.Builder
	b.WriteString("<osm>")
	for i := 1; i <= 1500; i++ {
		fmt.Fprintf(&b, `<node id="%d" version="1" lat="1" lon="%d.0"/>`, i, i%180)
	}
	b.WriteString(`<way id="7" version="1">`)
	for i := 1; i <= 1500; i++ {
		fmt.Fprintf(&b, `<nd ref="%d"/>`, i)
	}
	b.WriteString(`<tag k="highway" v="path"/></way></osm>`)
	data, _, err := ReadOSM(strings.NewReader(b.String()))
	if err != nil || len(data) != 1501 || data[1500].Type != "way" {
		t.Fatalf("got %d objects, err %v", len(data), err)
	}
}

// The conflict check fetches modified objects in batches of 500.
func TestConflictsBatches(t *testing.T) {
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.URL.Query().Get("nodes"))
		io.WriteString(w, "<osm/>")
	}))
	defer srv.Close()
	s, err := Open(t.TempDir(), srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for i := int64(1); i <= 1001; i++ {
		s.Base[key("node", i)] = &Object{Type: "node", ID: i, Version: 1, Lat: "1", Lon: "1", Complete: true}
		fmt.Fprintf(&text, "node %d: 2, 2\n", i)
	}
	s.SetText(text.String())
	s.CheckConflicts(&Client{API: s.API, HTTP: srv.Client()})
	if len(reqs) != 3 || strings.Count(reqs[0], ",") != 499 || reqs[2] != "1001" {
		t.Errorf("%d requests: %.40q…", len(reqs), reqs)
	}
}
