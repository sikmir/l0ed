package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	a := testAPI
	cases := map[string][]string{
		"n54,w33":             {a + "node/54", a + "way/33"},
		"node 1, way/2!, r3*": {a + "node/1", a + "way/2/full", a + "relation/3/relations", a + "relation/3"},
		"n5*":                 {a + "node/5/ways", a + "node/5/relations", a + "node/5"},
		"n5.3,c7":             {a + "node/5/3", a + "changeset/7/download"},
		"!w1,r2":              {a + "way/1/full", a + "relation/2/full"},
		"https://www.openstreetmap.org/way/4#map=1/2/3":             {a + "way/4/full"},
		"https://www.openstreetmap.org/changeset/9":                 {a + "changeset/9/download"},
		"https://api.openstreetmap.org/api/0.6/node/1/history":      {a + "node/1/history"},
		"https://api.openstreetmap.org/api/0.6/nodes?nodes=1,2":     {a + "nodes?nodes=1,2"},
		"https://overpass-api.de/api/interpreter?data=node(1);out;": {"https://overpass-api.de/api/interpreter?data=node(1);out;"},
		"https://www.openstreetmap.org/#map=19/-33.85/151.2":        {a + "map?bbox=151.19970,-33.85030,151.20030,-33.84970"},
		"-33.85, 151.2": {a + "map?bbox=151.19970,-33.85030,151.20030,-33.84970"},
	}
	for in, want := range cases {
		got, err := Resolve(a, in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %v %v, want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"https://evil.example.com/x.osm", "hello"} {
		if _, err := Resolve(a, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestUpload(t *testing.T) {
	var log []string
	var osc, cs string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%s %s without token", r.Method, r.URL)
		}
		b, _ := io.ReadAll(r.Body)
		log = append(log, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/0.6/changeset/create":
			cs = string(b)
			io.WriteString(w, "77")
		case "/api/0.6/changeset/77/upload":
			osc = string(b)
			w.WriteHeader(status)
			io.WriteString(w, "Version mismatch")
		}
	}))
	defer srv.Close()
	api := srv.URL + "/api/0.6/"
	c := &Client{API: api, Token: "tok", HTTP: srv.Client()}
	ex := []*Object{
		{Type: "changeset", Tags: []Tag{{"source", "survey"}, {"comment", "old"}}},
		{Type: "node", ID: 1, Version: 2, Lat: "1", Lon: "2", Action: "modify", Tags: []Tag{{"name", `A & "B"`}}},
	}
	id, err := c.Upload(ex, "new comment")
	if err != nil || id != 77 {
		t.Fatal(id, err)
	}
	want := []string{"PUT /api/0.6/changeset/create", "POST /api/0.6/changeset/77/upload", "PUT /api/0.6/changeset/77/close"}
	if !reflect.DeepEqual(log, want) {
		t.Error(log)
	}
	for _, w := range []string{`k="source" v="survey"`, `k="comment" v="new comment"`, `k="created_by" v="l0ed`} {
		if !strings.Contains(cs, w) {
			t.Errorf("changeset lacks %s:\n%s", w, cs)
		}
	}
	if !strings.Contains(osc, `<node id="1" version="2" lat="1" lon="2" changeset="77">`) || !strings.Contains(osc, `v="A &amp; &#34;B&#34;"`) {
		t.Error(osc)
	}

	// A conflict is reported and the changeset still closed.
	log, status = nil, http.StatusConflict
	if _, err := c.Upload(ex, "x"); err == nil || !strings.Contains(err.Error(), "Version mismatch") {
		t.Error(err)
	}
	if len(log) != 3 {
		t.Error("changeset not closed after failure:", log)
	}

	// No token, no upload.
	c.Token = ""
	if _, err := c.Upload(ex, "x"); err == nil {
		t.Error("upload without token")
	}
}

func TestClientID(t *testing.T) {
	t.Setenv("L0ED_CLIENT_ID", "")
	if ClientID(defaultAPI) == "" {
		t.Error("no built-in id for openstreetmap.org")
	}
	if id := ClientID("https://master.apis.dev.openstreetmap.org/api/0.6/"); id != "" {
		t.Error("unknown server got an id:", id)
	}
	t.Setenv("L0ED_CLIENT_ID", "mine")
	if ClientID(defaultAPI) != "mine" {
		t.Error("L0ED_CLIENT_ID does not override")
	}
}
