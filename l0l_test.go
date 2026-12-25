package main

import (
	"strings"
	"testing"
)

// From Level0's test/Level0lTest.php.
func TestRoundTrip(t *testing.T) {
	l0l := "node 123: 51.12, 21.34\n  building = yes\n  key = value\n"
	data, iss := Parse(l0l)
	if len(iss) != 0 || len(data) != 1 {
		t.Fatalf("issues %v, data %v", iss, data)
	}
	o := data[0]
	if o.ID != 123 || o.Lat != "51.12" || o.Lon != "21.34" || len(o.Tags) != 2 || o.Tags[1] != (Tag{"key", "value"}) {
		t.Fatalf("got %+v", o)
	}
	if got := Format(data); got != l0l {
		t.Fatalf("format: %q", got)
	}
}

// From comfort0's Level0LParserTest, with JOSM comments after members.
func TestRelationComments(t *testing.T) {
	data, iss := Parse(`relation 56688 # member types: nd, wy, rel; roles are put after ids
  nd 294942404
  nd 364933006 # the second node
  wy 4579143 forward
  nd 249673494 stop # the end
  name = Küstenbus Linie 123–124
  ref = 123
  type = route
`)
	if len(iss) != 0 {
		t.Fatal(iss)
	}
	r := data[0]
	want := []Member{{"node", 294942404, ""}, {"node", 364933006, ""}, {"way", 4579143, "forward"}, {"node", 249673494, "stop"}}
	for i, m := range want {
		if r.Members[i] != m {
			t.Errorf("member %d: %+v, want %+v", i, r.Members[i], m)
		}
	}
	if v, _ := r.Tag("name"); v != "Küstenbus Linie 123–124" {
		t.Error(v)
	}
}

func TestParseSyntax(t *testing.T) {
	data, iss := Parse("changeset\n  source = survey\n\nnode: 1.5, 2.5\n  a\\=b = c=d\n  #hash = x\n-way 7\n")
	if len(iss) != 0 {
		t.Fatal(iss)
	}
	if data[0].Type != "changeset" || data[1].ID != 0 || data[2].Action != "delete" {
		t.Fatalf("%+v %+v %+v", data[0], data[1], data[2])
	}
	if v, _ := data[1].Tag("a=b"); v != "c=d" {
		t.Error("escaped key")
	}
	if _, ok := data[1].Tag("#hash"); !ok {
		t.Error("indented # key")
	}
	if !strings.Contains(Format(data[1:2]), `a\=b = c=d`) {
		t.Error("key escaping on output")
	}
}

func TestValidation(t *testing.T) {
	cases := []struct {
		text, msg string
		severe    bool
	}{
		{"!node 1: 1, 2\n", "resolve conflict", true},
		{"-node -1: 1, 2\n", "unsaved object", true},
		{"node 1\n", "without coordinates", true},
		{"way 1: 1, 2\n  nd 1\n  nd 2\n", "Coordinates specified", false},
		{"node 1: 1, 2\n  nd 5\n", "cannot have member", true},
		{"way 1\n  nd 1\n  wy 2\n", "besides nodes", true},
		{"way 1\n  nd 1 inner\n  nd 2\n", "Role name", false},
		{"node 1: 1, 2\n  a = 1\n  a = 2\n", "Duplicated tag", true},
		{"way 1\n  nd 1\n", "less than two", true},
		{"relation 1\n  type = x\n", "no members", true},
		{"changeset\nchangeset\n", "only one changeset", true},
		{"changeset 5\n", "Changeset metadata", true},
		{"garbage\n", "Unknown and unparsed", false},
		{"node 1: 1, 2\n  what is this\n", "Unknown content", true},
		{"node 1: 1, 2\nnode: 1.5\n", "Malformed header", true},
		{"-way 1 2\n", "Malformed header", true},
		{"node 1: 1, 2\n  a =\n", "no value", false},
		{"node 1: 1, 2\n  = x\n", "Empty tag key", true},
		{"node 1: 1, 2\nnode 1: 1, 2\n", "Duplicate node 1", true},
		{"node 1: 95, 2\n", "out of range", true},
		{"node 1: 1, 2\n  k = " + strings.Repeat("я", 256) + "\n", "longer than", true},
		{"way 1\n  nd 1\n  nd -2\n", "not in the text", true},
		{"-node 2\nway 1\n  nd 1\n  nd 2\n", "deleted but still used", true},
		{"way 1\n  nd 1\n  nd 1\n  nd 2\n", "duplicate consecutive", false},
		{"node -1: 1, 2\n", "no tags and is not used", false},
		{"relation -1\n  nd 5\n", "no type tag", false},
		{"node 1: 1, 2\n  my key = x\n", "contains spaces", false},
	}
	for _, c := range cases {
		_, iss := Parse(c.text)
		found := false
		for _, is := range iss {
			if strings.Contains(is.Msg, c.msg) && is.Severe == c.severe {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: want %q (severe %v), got %+v", c.text, c.msg, c.severe, iss)
		}
	}
	// A new way with new tagged nodes, a relation using it: clean.
	_, iss := Parse("node -1: 1, 2\n  a = b\nnode -2: 1, 3\nway -1\n  nd -1\n  nd -2\nrelation -1\n  wy -1 outer\n  type = multipolygon\n")
	if len(iss) != 0 {
		t.Errorf("clean text: %+v", iss)
	}
}

func TestFormatConflict(t *testing.T) {
	mine := &Object{Type: "node", ID: 5, Lat: "1", Lon: "2", Tags: []Tag{{"a", "mine"}}}
	theirs := &Object{Type: "node", ID: 5, Lat: "1", Lon: "2", Tags: []Tag{{"a", "theirs"}}, Conflict: mine}
	out := Format([]*Object{theirs})
	if !strings.Contains(out, "#   a = mine\n") || !strings.Contains(out, "!node 5: 1, 2\n  a = theirs\n") {
		t.Fatal(out)
	}
	if _, iss := Parse(out); len(iss) != 1 || !iss[0].Severe {
		t.Fatalf("conflict must block upload: %+v", iss)
	}
}
