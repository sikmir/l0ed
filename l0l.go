package main

// Level0L text format: https://wiki.openstreetmap.org/wiki/Level0L

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxWayNodes = 2000  // API limit
	maxChanges  = 10000 // API limit per changeset
	maxTagLen   = 255   // API limit, in characters
)

var (
	reHeader  = regexp.MustCompile(`^(!)?(-)?(node|way|relation|changeset)(?:\s+(-?[0-9]+)(?:\.([0-9]+))?)?(?:\s*:\s*(-?\d{1,2}(?:\.\d+)?)\s*,\s*(-?\d{1,3}(?:\.\d+)?))?\s*(?:#.*)?$`)
	reMember  = regexp.MustCompile(`^\s*(nd|wy|rel)\s+(-?\d+)(?:\s+(.+?))?\s*$`)
	reComment = regexp.MustCompile(`(?:^|\s)#.*$`)
	reBadHead = regexp.MustCompile(`^[!-]*(node|way|relation|changeset)\b`)
)

var refType = map[string]string{"nd": "node", "wy": "way", "rel": "relation"}
var refName = map[string]string{"node": "nd", "way": "wy", "relation": "rel"}

type Issue struct {
	Line   int
	Severe bool // severe issues block the upload
	Msg    string
}

func formatGrade(o *Object) int {
	switch o.Type {
	case "changeset":
		return -1
	case "node":
		if len(o.Tags) > 0 {
			return 0
		}
		return 4
	case "way":
		return 1
	}
	return 2
}

// Format writes objects as Level0L: changeset, tagged nodes, ways,
// relations, untagged nodes.
func Format(data []*Object) string {
	d := append([]*Object(nil), data...)
	sort.SliceStable(d, func(i, j int) bool {
		a, b := formatGrade(d[i]), formatGrade(d[j])
		if a != b {
			return a < b
		}
		return d[i].ID < d[j].ID
	})
	var b strings.Builder
	nl := false
	for _, o := range d {
		if nl || o.Type != "node" {
			b.WriteByte('\n')
		}
		nl = o.Type != "node" || len(o.Tags) > 0 || o.Conflict != nil
		if o.Conflict != nil {
			msg := "Conflict! Your edits to the old version are saved in this comment.\n" +
				"Please make appropriate changes and remove '!' character from the entity header.\n" +
				Format([]*Object{o.Conflict})
			for _, l := range strings.Split(strings.TrimRight(msg, "\n"), "\n") {
				b.WriteString(strings.TrimRight("# "+l, " ") + "\n")
			}
			b.WriteByte('!')
		}
		if o.Action == "delete" {
			b.WriteByte('-')
		}
		b.WriteString(o.Type)
		if o.ID != 0 {
			fmt.Fprintf(&b, " %d", o.ID)
			if o.Version > 0 {
				fmt.Fprintf(&b, ".%d", o.Version)
			}
		}
		if o.Type == "node" && o.HasCoord() {
			fmt.Fprintf(&b, ": %s, %s", o.Lat, o.Lon)
		}
		b.WriteByte('\n')
		for _, t := range o.Tags {
			fmt.Fprintf(&b, "  %s = %s\n", strings.ReplaceAll(t.K, "=", `\=`), t.V)
		}
		for _, n := range o.Nodes {
			fmt.Fprintf(&b, "  nd %d\n", n)
		}
		for _, m := range o.Members {
			fmt.Fprintf(&b, "  %s %d", refName[m.Type], m.Ref)
			if m.Role != "" {
				b.WriteString(" " + m.Role)
			}
			b.WriteByte('\n')
		}
	}
	return strings.TrimLeft(b.String(), "\n")
}

// findEq returns the index of the first '=' not escaped with '\'.
func findEq(line string) int {
	for i := 1; i < len(line); i++ {
		if line[i] == '=' && line[i-1] != '\\' {
			return i
		}
	}
	return -1
}

// Parse reads Level0L text and validates it.
func Parse(text string) ([]*Object, []Issue) {
	var data []*Object
	var iss []Issue
	var cur *Object
	issue := func(ln int, severe bool, f string, a ...any) {
		iss = append(iss, Issue{ln, severe, fmt.Sprintf(f, a...)})
	}
	csFound := false
	for i, line := range strings.Split(text, "\n") {
		ln := i + 1
		line = strings.TrimRight(line, "\r")
		if phpTrim(line) == "" || line[0] == '#' {
			continue
		}
		if m := reHeader.FindStringSubmatch(line); m != nil {
			if cur != nil {
				data = append(data, cur)
			}
			cur = &Object{Type: m[3], Line: ln}
			if m[4] != "" {
				id, err := strconv.ParseInt(m[4], 10, 64)
				if err != nil {
					issue(ln, true, "Bad identifier %s", m[4])
				}
				cur.ID = id
			}
			if m[5] != "" {
				cur.Version, _ = strconv.ParseInt(m[5], 10, 64)
			}
			if m[1] == "!" {
				issue(ln, true, "Please resolve conflict of %s %d", cur.Type, cur.ID)
			}
			if m[2] == "-" {
				if cur.ID > 0 {
					cur.Action = "delete"
				} else {
					issue(ln, true, "Deleting an unsaved object")
				}
			}
			if cur.Type == "changeset" {
				if cur.ID > 0 || cur.Version > 0 || cur.Action != "" {
					issue(ln, true, "Changeset metadata must have no identifier, version or '-'")
				}
				if csFound {
					issue(ln, true, "There can be only one changeset metadata")
				}
				csFound = true
			}
			if m[6] != "" {
				if cur.Type == "node" {
					cur.Lat, cur.Lon = m[6], m[7]
				} else {
					issue(ln, false, "Coordinates specified for %s %d", cur.Type, cur.ID)
				}
			} else if cur.Type == "node" && cur.Action != "delete" {
				issue(ln, true, "Node without coordinates")
			}
			continue
		}
		if reBadHead.MatchString(line) && findEq(line) < 0 {
			issue(ln, true, "Malformed header, expected <type> [<id>][: <lat>, <lon>]")
			continue
		}
		if cur == nil {
			issue(ln, false, "Unknown and unparsed content found")
			continue
		}
		if m := reMember.FindStringSubmatch(line); m != nil {
			ref, err := strconv.ParseInt(m[2], 10, 64)
			if err != nil {
				issue(ln, true, "Bad identifier %s", m[2])
				continue
			}
			role := strings.TrimSpace(reComment.ReplaceAllString(m[3], ""))
			switch cur.Type {
			case "node":
				issue(ln, true, "A node cannot have member objects")
			case "way":
				if m[1] != "nd" {
					issue(ln, true, "Ways cannot have members besides nodes")
					continue
				}
				cur.Nodes = append(cur.Nodes, ref)
				if role != "" {
					issue(ln, false, "Role name specified for a way node")
				}
			case "relation":
				cur.Members = append(cur.Members, Member{refType[m[1]], ref, role})
			default:
				issue(ln, true, "Unknown content while parsing %s", cur.Type)
			}
			continue
		}
		if eq := findEq(line); eq > 0 {
			k := strings.ReplaceAll(phpTrim(line[:eq]), `\=`, "=")
			v := phpTrim(line[eq+1:])
			switch _, dup := cur.Tag(k); {
			case k == "":
				issue(ln, true, "Empty tag key")
			case v == "":
				issue(ln, false, "Tag %s has no value, it is ignored", k)
			case dup:
				issue(ln, true, "Duplicated tag %s", k)
			default:
				cur.Tags = append(cur.Tags, Tag{k, v})
			}
			continue
		}
		// Level0 only warns here, but the line would be silently lost.
		issue(ln, true, "Unknown content while parsing %s %d", cur.Type, cur.ID)
	}
	if cur != nil {
		data = append(data, cur)
	}
	iss = append(iss, Validate(data)...)
	sort.SliceStable(iss, func(i, j int) bool { return iss[i].Line < iss[j].Line })
	return data, iss
}

// Validate checks parsed objects as a whole.
func Validate(data []*Object) []Issue {
	var iss []Issue
	issue := func(o *Object, severe bool, f string, a ...any) {
		iss = append(iss, Issue{o.Line, severe, fmt.Sprintf(f, a...)})
	}
	seen := map[string]bool{}
	deleted := map[string]bool{}
	used := map[string]bool{}
	for _, o := range data {
		if o.Type == "changeset" || o.ID == 0 {
			continue
		}
		if seen[o.Key()] {
			issue(o, true, "Duplicate %s %d", o.Type, o.ID)
		}
		seen[o.Key()] = true
		if o.Action == "delete" {
			deleted[o.Key()] = true
		}
	}
	for _, o := range data {
		for _, t := range o.Tags {
			if utf8.RuneCountInString(t.K) > maxTagLen || utf8.RuneCountInString(t.V) > maxTagLen {
				issue(o, true, "Tag %.20s… is longer than %d characters", t.K, maxTagLen)
			}
			if strings.ContainsAny(t.K, " \t") {
				issue(o, false, "Tag key %q contains spaces", t.K)
			}
		}
		if o.Type == "changeset" || o.Action == "delete" {
			continue
		}
		ref := func(typ string, id int64) {
			k := key(typ, id)
			used[k] = true
			if id <= 0 && !seen[k] {
				issue(o, true, "%s %d references %s %d which is not in the text", o.Type, o.ID, typ, id)
			}
			if deleted[k] {
				issue(o, true, "%s %d is deleted but still used by %s %d", typ, id, o.Type, o.ID)
			}
		}
		switch o.Type {
		case "node":
			lat, _ := strconv.ParseFloat(o.Lat, 64)
			lon, _ := strconv.ParseFloat(o.Lon, 64)
			if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
				issue(o, true, "Node %d has coordinates out of range", o.ID)
			}
		case "way":
			if len(o.Nodes) < 2 {
				issue(o, true, "Way %d has less than two nodes", o.ID)
			}
			if len(o.Nodes) > maxWayNodes {
				issue(o, true, "Way %d has more than %d nodes", o.ID, maxWayNodes)
			}
			for i, n := range o.Nodes {
				if i > 0 && n == o.Nodes[i-1] {
					issue(o, false, "Way %d has duplicate consecutive node %d", o.ID, n)
				}
				ref("node", n)
			}
		case "relation":
			if len(o.Members) == 0 {
				issue(o, true, "Relation %d has no members", o.ID)
			}
			for _, m := range o.Members {
				ref(m.Type, m.Ref)
			}
		}
	}
	for _, o := range data {
		if o.ID > 0 || o.Type == "changeset" || len(o.Tags) > 0 && o.Type != "relation" {
			continue
		}
		if o.Type == "relation" {
			if _, ok := o.Tag("type"); !ok {
				issue(o, false, "New relation %d has no type tag", o.ID)
			}
		} else if !used[o.Key()] {
			issue(o, false, "New %s %d has no tags and is not used by any way or relation", o.Type, o.ID)
		}
	}
	return iss
}
