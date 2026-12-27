package main

// Session: downloaded base objects plus the user's Level0L text.
// This is Level0's core.php; the base lives in a JSON file instead of
// a server-side database.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Session struct {
	API  string             `json:"api"`
	Base map[string]*Object `json:"base"`

	dir             string
	Text            string `json:"-"`
	user            []*Object
	issues          []Issue
	added, modified []*Object
}

func Open(dir, api string) (*Session, error) {
	s := &Session{dir: dir, API: api, Base: map[string]*Object{}}
	b, err := os.ReadFile(filepath.Join(dir, "base.json"))
	if err == nil {
		if err := json.Unmarshal(b, s); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Join(dir, "base.json"), err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if s.Base == nil {
		s.Base = map[string]*Object{}
	}
	if len(s.Base) > 0 && s.API != api {
		return nil, fmt.Errorf("the session belongs to %s: set L0ED_API to it or run 'l0ed clear'", s.API)
	}
	s.API = api
	t, err := os.ReadFile(s.TextPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s.SetText(string(t))
	return s, nil
}

func (s *Session) TextPath() string { return filepath.Join(s.dir, "session.l0l") }

func (s *Session) SetText(t string) {
	t = strings.TrimPrefix(t, "\ufeff") // a BOM, as Notepad may write
	s.Text = t
	s.user, s.issues = Parse(t)
}

func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp*")
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Close()
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

func (s *Session) Save() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(s.dir, "base.json"), b); err != nil {
		return err
	}
	return writeFile(s.TextPath(), []byte(s.Text))
}

func (s *Session) Clear() {
	s.Base = map[string]*Object{}
	s.SetText("")
}

func (s *Session) find(typ string, id int64) int {
	for i, u := range s.user {
		if u.Type == typ && u.ID == id {
			return i
		}
	}
	return -1
}

func (s *Session) addUser(o *Object) {
	s.user = append(s.user, o)
	s.added = append(s.added, o)
}

// renumberCreated gives new objects with positive ids (from osmChange
// files) and objects clashing with new objects in old negative ids.
func renumberCreated(data, old []*Object) []*Object {
	existing := map[int64]bool{}
	for _, o := range old {
		if o.ID < 0 {
			existing[o.ID] = true
		}
	}
	id := int64(-1)
	for _, o := range data {
		if o.ID <= id {
			id = o.ID - 1
		}
	}
	for e := range existing {
		if e <= id {
			id = e - 1
		}
	}
	table := map[string]int64{}
	for _, o := range data {
		if (o.Action == "create" && o.ID > 0) || existing[o.ID] {
			table[o.Key()] = id
			o.ID = id
			id--
		}
	}
	if len(table) == 0 {
		return data
	}
	for _, o := range data {
		for i, n := range o.Nodes {
			if nid, ok := table[key("node", n)]; ok {
				o.Nodes[i] = nid
			}
		}
		for i, m := range o.Members {
			if nid, ok := table[key(m.Type, m.Ref)]; ok {
				o.Members[i].Ref = nid
			}
		}
	}
	return data
}

// updateData merges downloaded objects into base and user data.
func (s *Session) updateData(data []*Object) {
	if len(s.user) > 0 {
		data = renumberCreated(data, s.user)
	}
	for _, o := range data {
		nv := o.Clone()
		nv.Version, nv.Complete = 0, false
		k := o.Key()
		i := s.find(o.Type, o.ID)
		switch {
		case o.Type == "changeset":
			if o.ID > 0 {
				continue // metadata of existing changesets is not editable
			}
			if s.find("changeset", 0) >= 0 {
				note("There can be only one changeset metadata.")
				continue
			}
			s.addUser(nv)
		case o.ID <= 0 || o.Action == "create":
			s.addUser(nv)
		case o.Version == 0:
			note("No version for object %s %d.", o.Type, o.ID)
		case o.Deleted:
			note("%s %d is deleted on the server, removed from the session.", o.Type, o.ID)
			delete(s.Base, k)
			if i >= 0 {
				s.user = append(s.user[:i], s.user[i+1:]...)
				s.modified = append(s.modified, o)
			}
		default:
			res := &Object{Type: o.Type, ID: o.ID, Version: o.Version}
			if o.Action == "" {
				res = o.Clone()
				res.Complete = true
			}
			old := s.Base[k]
			switch {
			case old == nil || old.Version == res.Version:
				if old == nil || !old.Complete {
					s.Base[k] = res
				}
				if i < 0 {
					s.addUser(nv)
				}
			case res.Version < old.Version:
				note("Found older version of %s %d: %d instead of %d.", o.Type, o.ID, res.Version, old.Version)
			default:
				s.Base[k] = res
				if i < 0 {
					s.addUser(nv)
					continue
				}
				if isModified(s.user[i], old) {
					nv.Conflict = s.user[i]
					note("Conflict: %s %d was changed on the server (version %d).", o.Type, o.ID, o.Version)
				} else {
					note("%s %d updated to version %d.", o.Type, o.ID, o.Version)
				}
				s.user[i] = nv
				s.modified = append(s.modified, nv)
			}
		}
	}
}

// Add downloads sources (URLs or files) into the session.
func (s *Session) Add(c *Client, srcs []string, replace bool) error {
	s.added, s.modified = nil, nil
	n, failed := 0, 0
	for _, src := range srcs {
		note("Reading %s", src)
		data, err := c.Get(src)
		if err != nil {
			note("%s: %v", src, err)
			failed++
			continue
		}
		if replace && n == 0 && len(data) > 0 {
			s.Clear()
		}
		n += len(data)
		s.updateData(data)
	}
	if len(s.modified) > 0 {
		s.SetText(Format(s.user))
	} else if len(s.added) > 0 {
		t := Format(s.added)
		if strings.TrimSpace(s.Text) != "" {
			t += "\n" + s.Text
		}
		s.SetText(t)
	}
	if failed == len(srcs) {
		return errors.New("nothing was downloaded")
	}
	if n == 0 {
		note("No objects found.")
	}
	return nil
}

func sameCoord(a, b string) bool {
	x, e1 := strconv.ParseFloat(a, 64)
	y, e2 := strconv.ParseFloat(b, 64)
	if e1 != nil || e2 != nil {
		return a == b
	}
	return x == y
}

// isModified compares a user object with its base version.
func isModified(o, b *Object) bool {
	if o.ID <= 0 || o.Action != "" {
		return true
	}
	if b == nil {
		return false
	}
	if !b.Complete || o.Version > b.Version || len(o.Tags) != len(b.Tags) {
		return true
	}
	for _, t := range o.Tags {
		if v, ok := b.Tag(t.K); !ok || v != t.V {
			return true
		}
	}
	switch o.Type {
	case "node":
		return !sameCoord(o.Lat, b.Lat) || !sameCoord(o.Lon, b.Lon)
	case "way":
		if len(o.Nodes) != len(b.Nodes) {
			return true
		}
		for i := range o.Nodes {
			if o.Nodes[i] != b.Nodes[i] {
				return true
			}
		}
	case "relation":
		if len(o.Members) != len(b.Members) {
			return true
		}
		for i := range o.Members {
			if o.Members[i] != b.Members[i] {
				return true
			}
		}
	}
	return false
}

// exportGrade orders an upload: creations (nodes first), modifications,
// deletions (relations first).
func exportGrade(o *Object) int {
	g := map[string]int{"node": 0, "way": 1}[o.Type]
	if o.Type == "relation" || o.Type == "changeset" {
		g = 2
	}
	switch o.Action {
	case "modify":
		g += 10
	case "delete":
		g = 2 - g + 20
	}
	return g
}

// Export merges base and user data into the upload list: the changeset
// metadata and every object, those to upload with an action set.
func (s *Session) Export() ([]*Object, error) {
	neg := map[string]bool{}
	for _, o := range s.user {
		if o.ID < 0 {
			if neg[o.Key()] {
				return nil, fmt.Errorf("Duplicate ID for %s %d", o.Type, o.ID)
			}
			neg[o.Key()] = true
		}
	}
	var res []*Object
	nid := int64(-1)
	for _, o := range s.user {
		c := o.Clone()
		switch {
		case c.Type == "changeset":
			if c.ID <= 0 {
				res = append(res, c)
			}
			continue
		case c.ID <= 0:
			if c.ID == 0 {
				for neg[key(c.Type, nid)] {
					nid--
				}
				c.ID = nid
				nid--
			}
			c.Version, c.Action = 1, "create"
		default:
			b := s.Base[c.Key()]
			if b == nil {
				return nil, fmt.Errorf("No base data for %s %d, download it first", c.Type, c.ID)
			}
			if c.Version == 0 {
				c.Version = b.Version
			}
			if c.Action != "delete" {
				if isModified(c, b) {
					c.Action = "modify"
				} else {
					c = b.Clone()
				}
			}
		}
		res = append(res, c)
	}
	sort.SliceStable(res, func(i, j int) bool {
		a, b := exportGrade(res[i]), exportGrade(res[j])
		if a != b {
			return a < b
		}
		return res[i].ID < res[j].ID
	})
	return res, nil
}

// Revert restores modified objects from base; deleted ones stay deleted.
func (s *Session) Revert() int {
	n := 0
	for i, o := range s.user {
		b := s.Base[o.Key()]
		if o.ID > 0 && b != nil && b.Complete && isModified(o, b) {
			nv := b.Clone()
			nv.Version, nv.Complete = 0, false
			if o.Action == "delete" {
				nv.Action = "delete"
			}
			s.user[i] = nv
			n++
		}
	}
	s.SetText(Format(s.user))
	return n
}

// CheckConflicts downloads current versions of modified objects:
// untouched outdated objects are updated, edited ones become conflicts.
func (s *Session) CheckConflicts(c *Client) error {
	ex, err := s.Export()
	if err != nil {
		return err
	}
	ids := map[string][]string{}
	for _, o := range ex {
		if o.Action != "" && o.ID > 0 && o.Type != "changeset" {
			ids[o.Type] = append(ids[o.Type], strconv.FormatInt(o.ID, 10))
		}
	}
	var urls []string
	for _, t := range []string{"node", "way", "relation"} {
		for l := ids[t]; len(l) > 0; {
			n := min(len(l), 500) // keeps the URL short
			urls = append(urls, fmt.Sprintf("%s%ss?%ss=%s", s.API, t, t, strings.Join(l[:n], ",")))
			l = l[n:]
		}
	}
	if len(urls) == 0 {
		return errors.New("nothing is modified, not going to update everything")
	}
	if err := s.Add(c, urls, false); err != nil {
		return err
	}
	if len(s.modified) == 0 {
		note("All modified objects are up to date.")
	}
	return nil
}

// Report is the result of validating the session before upload.
type Report struct {
	Issues  []Issue
	Export  []*Object
	Changes int
	Severe  bool
	Line    int // first line to look at
	Summary string
}

func (s *Session) Check() *Report {
	r := &Report{Issues: append([]Issue(nil), s.issues...)}
	ex, err := s.Export()
	if err != nil {
		r.Issues = append(r.Issues, Issue{Severe: true, Msg: err.Error()})
	}
	r.Export = ex
	counts := map[string]map[string]int{}
	for _, o := range ex {
		if o.Action != "" && o.Type != "changeset" {
			r.Changes++
			if counts[o.Type] == nil {
				counts[o.Type] = map[string]int{}
			}
			counts[o.Type][o.Action]++
		}
	}
	if r.Changes > maxChanges {
		r.Issues = append(r.Issues, Issue{Severe: true, Msg: fmt.Sprintf("%d changes, the API accepts at most %d per changeset", r.Changes, maxChanges)})
	}
	for _, is := range r.Issues {
		if is.Severe && !r.Severe {
			r.Severe, r.Line = true, is.Line
		}
	}
	if r.Line == 0 && len(r.Issues) > 0 {
		r.Line = r.Issues[0].Line
	}
	var parts []string
	for _, t := range []string{"node", "way", "relation"} {
		var p []string
		for _, a := range []string{"create", "modify", "delete"} {
			if n := counts[t][a]; n > 0 {
				p = append(p, fmt.Sprintf("%d %s", n, map[string]string{"create": "created", "modify": "modified", "delete": "deleted"}[a]))
			}
		}
		if len(p) > 0 {
			parts = append(parts, t+": "+strings.Join(p, ", "))
		}
	}
	r.Summary = strings.Join(parts, "; ")
	return r
}

func (r *Report) Print(path string) {
	for _, is := range r.Issues {
		kind := "warning"
		if is.Severe {
			kind = "error"
		}
		if is.Line > 0 {
			fmt.Fprintf(os.Stderr, "%s:%d: %s: %s\n", path, is.Line, kind, is.Msg)
		} else {
			fmt.Fprintf(os.Stderr, "%s: %s: %s\n", path, kind, is.Msg)
		}
	}
	if r.Changes > 0 {
		fmt.Fprintf(os.Stderr, "Changes: %s\n", r.Summary)
	}
}

func (r *Report) Comment() string {
	for _, o := range r.Export {
		if o.Type == "changeset" {
			v, _ := o.Tag("comment")
			return v
		}
	}
	return ""
}
