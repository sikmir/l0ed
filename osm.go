package main

// OSM data model, OSM XML / osmChange reading and writing.

import (
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type Tag struct {
	K string `json:"k"`
	V string `json:"v"`
}

type Member struct {
	Type string `json:"type"`
	Ref  int64  `json:"ref"`
	Role string `json:"role,omitempty"`
}

// Object is a node, way, relation or changeset. Coordinates are kept
// as text so that they are written back exactly as read.
type Object struct {
	Type      string   `json:"type"`
	ID        int64    `json:"id"`
	Version   int64    `json:"version,omitempty"`
	Lat       string   `json:"lat,omitempty"`
	Lon       string   `json:"lon,omitempty"`
	Tags      []Tag    `json:"tags,omitempty"`
	Nodes     []int64  `json:"nodes,omitempty"`
	Members   []Member `json:"members,omitempty"`
	Action    string   `json:"action,omitempty"` // create, modify, delete
	Complete  bool     `json:"complete,omitempty"`
	Deleted   bool     `json:"-"`
	User      string   `json:"user,omitempty"`
	UID       string   `json:"uid,omitempty"`
	Changeset string   `json:"changeset,omitempty"`
	Timestamp string   `json:"timestamp,omitempty"`

	Conflict *Object `json:"-"` // user's version, when the server has a newer one
	Line     int     `json:"-"` // header line in the Level0L text
}

func key(typ string, id int64) string { return typ + strconv.FormatInt(id, 10) }

func (o *Object) Key() string    { return key(o.Type, o.ID) }
func (o *Object) HasCoord() bool { return o.Lat != "" && o.Lon != "" }

func (o *Object) Tag(k string) (string, bool) {
	for _, t := range o.Tags {
		if t.K == k {
			return t.V, true
		}
	}
	return "", false
}

func (o *Object) SetTag(k, v string) {
	for i := range o.Tags {
		if o.Tags[i].K == k {
			o.Tags[i].V = v
			return
		}
	}
	o.Tags = append(o.Tags, Tag{k, v})
}

func (o *Object) Clone() *Object {
	c := *o
	c.Tags = append([]Tag(nil), o.Tags...)
	c.Nodes = append([]int64(nil), o.Nodes...)
	c.Members = append([]Member(nil), o.Members...)
	c.Conflict = nil
	return &c
}

func phpTrim(s string) string { return strings.Trim(s, " \t\n\r\x00\x0b") }

func hardTrim(s string) string {
	s = strings.ReplaceAll(phpTrim(s), "\r", "")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.ReplaceAll(s, "\x00", "")
}

func attrs(se xml.StartElement) map[string]string {
	m := make(map[string]string, len(se.Attr))
	for _, a := range se.Attr {
		m[a.Name.Local] = a.Value
	}
	return m
}

// ReadOSM reads OSM XML, osmChange or Overpass XML output. Notes are
// messages for the user (truncation, Overpass remarks).
func ReadOSM(r io.Reader) (res []*Object, notes []string, err error) {
	d := xml.NewDecoder(r)
	var cur *Object
	mode := ""
	remark, inRemark := "", false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return res, notes, nil
		}
		if err != nil {
			return res, notes, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			a := attrs(t)
			switch name := t.Name.Local; name {
			case "create", "modify", "delete":
				mode = name
			case "node", "way", "relation", "changeset":
				cur = nil
				s, ok := a["id"]
				if !ok {
					s = "0"
				}
				id, err := strconv.ParseInt(s, 10, 64)
				if err != nil {
					continue
				}
				cur = &Object{Type: name, ID: id, Action: mode}
				if mode == "" {
					cur.Action = a["action"] // JOSM .osm files
				}
				if v, err := strconv.ParseInt(a["version"], 10, 64); err == nil && v > 0 {
					cur.Version = v
				}
				cur.User, cur.UID, cur.Changeset = a["user"], a["uid"], a["changeset"]
				cur.Timestamp = a["timestamp"]
				cur.Deleted = a["visible"] == "false"
				if name == "node" {
					_, e1 := strconv.ParseFloat(a["lat"], 64)
					_, e2 := strconv.ParseFloat(a["lon"], 64)
					if e1 == nil && e2 == nil {
						cur.Lat, cur.Lon = a["lat"], a["lon"]
					}
				}
			case "tag":
				k, kok := a["k"]
				v, vok := a["v"]
				if cur == nil || !kok || !vok {
					continue
				}
				tk, tv := hardTrim(k), hardTrim(v)
				if tk != "" && tv != "" {
					cur.SetTag(tk, tv)
				}
				if cur.Action == "" && (k != tk || v != tv) {
					cur.Action = "modify"
				}
			case "nd":
				if ref, err := strconv.ParseInt(a["ref"], 10, 64); err == nil && cur != nil {
					cur.Nodes = append(cur.Nodes, ref)
				}
			case "member":
				ref, err := strconv.ParseInt(a["ref"], 10, 64)
				typ := a["type"]
				if err == nil && cur != nil && (typ == "node" || typ == "way" || typ == "relation") {
					cur.Members = append(cur.Members, Member{typ, ref, a["role"]})
				}
			case "remark":
				inRemark, remark = true, ""
			}
		case xml.CharData:
			if inRemark {
				remark += string(t)
			}
		case xml.EndElement:
			switch name := t.Name.Local; {
			case name == "remark":
				inRemark = false
				notes = append(notes, "Overpass: "+strings.TrimSpace(remark))
			case name == mode:
				mode = ""
			case cur != nil && name == cur.Type:
				res = keepNewest(res, cur)
				cur = nil
			}
		}
	}
}

// keepNewest appends o unless an equal or newer version is already there.
func keepNewest(res []*Object, o *Object) []*Object {
	for i, p := range res {
		if p.Type == o.Type && p.ID == o.ID {
			if p.Version > o.Version {
				return res
			}
			return append(append(res[:i:i], res[i+1:]...), o)
		}
	}
	return append(res, o)
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeElem(b *strings.Builder, o *Object, ind, extra string, osc bool) {
	fmt.Fprintf(b, "%s<%s id=\"%d\"", ind, o.Type, o.ID)
	if o.Version > 0 && (osc || o.ID > 0) {
		fmt.Fprintf(b, " version=\"%d\"", o.Version)
	}
	if o.Type == "node" && o.HasCoord() {
		fmt.Fprintf(b, " lat=\"%s\" lon=\"%s\"", o.Lat, o.Lon)
	}
	b.WriteString(extra)
	if len(o.Tags)+len(o.Nodes)+len(o.Members) == 0 {
		b.WriteString("/>\n")
		return
	}
	b.WriteString(">\n")
	for _, n := range o.Nodes {
		fmt.Fprintf(b, "%s  <nd ref=\"%d\"/>\n", ind, n)
	}
	for _, m := range o.Members {
		fmt.Fprintf(b, "%s  <member type=\"%s\" ref=\"%d\" role=\"%s\"/>\n", ind, m.Type, m.Ref, esc(m.Role))
	}
	for _, t := range o.Tags {
		fmt.Fprintf(b, "%s  <tag k=\"%s\" v=\"%s\"/>\n", ind, esc(t.K), esc(t.V))
	}
	fmt.Fprintf(b, "%s</%s>\n", ind, o.Type)
}

// WriteOSC writes objects that have an action as osmChange; data must
// be in upload order (see Session.Export). cs 0 omits the changeset id.
func WriteOSC(data []*Object, cs int64) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	fmt.Fprintf(&b, "<osmChange version=\"0.6\" generator=\"%s\">\n", generator)
	extra, last := "", ""
	if cs > 0 {
		extra = fmt.Sprintf(" changeset=\"%d\"", cs)
	}
	for _, o := range data {
		if o.Action == "" || o.Type == "changeset" {
			continue
		}
		if o.Action != last {
			if last != "" {
				fmt.Fprintf(&b, "  </%s>\n", last)
			}
			fmt.Fprintf(&b, "  <%s>\n", o.Action)
			last = o.Action
		}
		writeElem(&b, o, "    ", extra, true)
	}
	if last != "" {
		fmt.Fprintf(&b, "  </%s>\n", last)
	}
	b.WriteString("</osmChange>\n")
	return b.String()
}

// WriteOSM writes an OSM XML file with JOSM action attributes.
func WriteOSM(data []*Object) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	fmt.Fprintf(&b, "<osm version=\"0.6\" upload=\"true\" generator=\"%s\">\n", generator)
	for _, o := range data {
		if o.Type == "changeset" {
			continue
		}
		extra := ""
		for _, kv := range [][2]string{{"user", o.User}, {"uid", o.UID}, {"changeset", o.Changeset}, {"timestamp", o.Timestamp}} {
			if kv[1] != "" {
				extra += fmt.Sprintf(" %s=\"%s\"", kv[0], esc(kv[1]))
			}
		}
		if o.Action == "modify" || o.Action == "delete" {
			extra += fmt.Sprintf(" action=\"%s\"", o.Action)
		}
		writeElem(&b, o, "  ", extra, false)
	}
	b.WriteString("</osm>\n")
	return b.String()
}

// ChangesetXML is the body of a changeset/create request.
func ChangesetXML(tags []Tag) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<osm>\n  <changeset>\n")
	for _, t := range tags {
		if strings.TrimSpace(t.V) != "" {
			fmt.Fprintf(&b, "    <tag k=\"%s\" v=\"%s\"/>\n", esc(t.K), esc(t.V))
		}
	}
	b.WriteString("  </changeset>\n</osm>\n")
	return b.String()
}
