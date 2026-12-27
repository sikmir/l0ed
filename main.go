// l0ed edits OpenStreetMap data as Level0L text in $EDITOR.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

const defaultAPI = "https://api.openstreetmap.org/api/0.6/"

var (
	version   = "dev" // set with go build -ldflags "-X main.version=..."
	generator string  // created_by of changesets
)

func init() {
	// go install ...@vX.Y.Z and go build in a git checkout record the version.
	if bi, ok := debug.ReadBuildInfo(); ok && version == "dev" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		version = strings.TrimPrefix(bi.Main.Version, "v")
	}
	generator = "l0ed " + version
}

const usage = `usage: l0ed [-r] [-m comment] [what ...]   add to the session and edit it
       l0ed add [-r] what ...                  add to the session
       l0ed conflicts                          update modified objects, mark conflicts
       l0ed revert                             undo changes to downloaded objects
       l0ed validate                           check the session
       l0ed upload [-m comment]                validate and upload the session
       l0ed osc | osm | cat                    print osmChange, OSM XML or the text
       l0ed clear                              empty the session
       l0ed login | logout
       l0ed version

what: n54,w33!,r7*,n5.3,c123 (! with members, * with parents, .N version,
      c changeset), osm.org or API URL, Overpass interpreter URL, map URL,
      "lat,lon", or an .osm/.osc file. -r replaces the session.
`

var errSilent = errors.New("")

func note(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }

func main() {
	log.SetFlags(0)
	log.SetPrefix("l0ed: ")
	if err := run(os.Args[1:]); err == errSilent {
		os.Exit(1)
	} else if err != nil {
		log.Fatal(err)
	}
}

func stateDir() (string, error) {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "l0ed"), nil
	}
	if runtime.GOOS == "windows" {
		d, err := os.UserCacheDir() // %LocalAppData%
		return filepath.Join(d, "l0ed"), err
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "l0ed"), err
}

func run(args []string) error {
	api := os.Getenv("L0ED_API")
	if api == "" {
		api = defaultAPI
	}
	if !strings.HasSuffix(api, "/") {
		api += "/"
	}
	c := &Client{API: api, Token: LoadToken(api), HTTP: &http.Client{Timeout: 5 * time.Minute}}
	in := bufio.NewReader(os.Stdin)

	cmd := "edit"
	if len(args) > 0 {
		switch args[0] {
		case "add", "conflicts", "revert", "validate", "upload", "osc", "osm", "cat", "clear", "login", "logout":
			cmd, args = args[0], args[1:]
		case "help", "-h", "--help":
			fmt.Print(usage)
			return nil
		case "version", "-v", "--version":
			fmt.Println("l0ed", version)
			return nil
		}
	}
	// "-33.85,151.2" is a point, not a flag.
	for i, a := range args {
		if reLatLon.MatchString(strings.TrimSpace(a)) {
			args = append(args[:i:i], append([]string{"--"}, args[i:]...)...)
			break
		}
	}
	fs := flag.NewFlagSet("l0ed", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	replace := fs.Bool("r", false, "")
	comment := fs.String("m", "", "")
	if err := fs.Parse(args); err != nil {
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("%v", err)
	}
	args = fs.Args()

	switch cmd {
	case "login":
		return Login(c, in)
	case "logout":
		return Logout(api)
	}
	dir, err := stateDir()
	if err != nil {
		return err
	}
	s, err := Open(dir, api)
	if err != nil {
		return err
	}

	switch cmd {
	case "edit", "add":
		if cmd == "add" && len(args) == 0 {
			fmt.Fprint(os.Stderr, usage)
			return errSilent
		}
		if len(args) > 0 {
			var urls []string
			for _, a := range args {
				u, err := Resolve(api, a)
				if err != nil {
					return err
				}
				urls = append(urls, u...)
			}
			err := s.Add(c, urls, *replace)
			if serr := s.Save(); serr != nil {
				return serr
			}
			if err != nil {
				return err
			}
		}
		if cmd == "edit" {
			return edit(s, c, in, *comment)
		}
	case "conflicts":
		if err := s.CheckConflicts(c); err != nil {
			return err
		}
		s.Check().Print(s.TextPath())
		return s.Save()
	case "revert":
		note("Reverted %d objects.", s.Revert())
		return s.Save()
	case "validate":
		r := s.Check()
		r.Print(s.TextPath())
		if r.Severe {
			return errSilent
		}
	case "upload":
		r := s.Check()
		r.Print(s.TextPath())
		switch {
		case r.Severe:
			return errors.New("there are severe validation errors, please fix them")
		case r.Changes == 0:
			return errors.New("nothing to upload")
		case *comment == "" && r.Comment() == "":
			return errors.New("please give a changeset comment with -m")
		}
		err := upload(s, c, r, *comment)
		if errors.Is(err, errConflict) {
			err = fmt.Errorf("%w\nrun 'l0ed conflicts' to get the current versions", err)
		}
		return err
	case "osc", "osm":
		ex, err := s.Export()
		if err != nil {
			return err
		}
		if cmd == "osc" {
			fmt.Print(WriteOSC(ex, 0))
		} else {
			fmt.Print(WriteOSM(ex))
		}
	case "cat":
		fmt.Print(s.Text)
	case "clear":
		s.Clear()
		return s.Save()
	}
	return nil
}

func upload(s *Session, c *Client, r *Report, comment string) error {
	id, err := c.Upload(r.Export, comment)
	if err != nil {
		return err
	}
	note("Changeset %d was uploaded successfully: %s/changeset/%d", id, WebBase(s.API), id)
	s.Clear()
	return s.Save()
}

// Editors known to take "+LINE file".
var lineEditors = map[string]bool{"vi": true, "vim": true, "gvim": true, "nvim": true, "nano": true,
	"emacs": true, "mg": true, "kak": true, "micro": true, "joe": true, "ne": true, "mcedit": true}

// fileArgs returns the arguments that open path in the editor prog, at line
// if the editor is known to take one.
func fileArgs(prog, path string, line int) []string {
	if line <= 0 {
		return []string{path}
	}
	name := strings.ToLower(filepath.Base(prog))
	switch filepath.Ext(name) {
	case ".exe", ".cmd", ".bat":
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	n := strconv.Itoa(line)
	switch {
	case lineEditors[name]:
		return []string{"+" + n, path}
	case name == "notepad++":
		return []string{"-n" + n, path}
	case name == "code" || name == "codium" || name == "code-insiders":
		return []string{"--goto", path + ":" + n}
	case name == "subl":
		return []string{path + ":" + n}
	}
	return []string{path}
}

// splitCommand splits a Windows editor command: the program, quoted or
// not (an unquoted path may contain spaces), then its arguments.
func splitCommand(s string) []string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `"`) {
		if i := strings.Index(s[1:], `"`); i >= 0 {
			return append([]string{s[1 : i+1]}, strings.Fields(s[i+2:])...)
		}
	}
	if strings.ContainsAny(s, " \t") {
		if _, err := exec.LookPath(s); err == nil {
			return []string{s}
		}
	}
	return strings.Fields(s)
}

func runEditor(in *bufio.Reader, path string, line int) error {
	ed := os.Getenv("VISUAL")
	if strings.TrimSpace(ed) == "" {
		ed = os.Getenv("EDITOR")
	}
	if strings.TrimSpace(ed) == "" {
		ed = "vi"
		if runtime.GOOS == "windows" {
			ed = "notepad"
		}
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// No sh on Windows, and it would eat the backslashes of paths.
		f := splitCommand(ed)
		cmd = exec.Command(f[0], append(f[1:], fileArgs(f[0], path, line)...)...)
	} else {
		f := strings.Fields(ed)
		cmd = exec.Command("sh", append([]string{"-c", ed + ` "$@"`, ed}, fileArgs(f[0], path, line)...)...)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	before, _ := os.Stat(path)
	start := time.Now()
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("editor %q: %w", ed, err)
	}
	// Some Windows editors (Notepad with tabs, code without --wait) hand the
	// file to a running window and return at once.
	if runtime.GOOS == "windows" && time.Since(start) < 2*time.Second {
		after, err := os.Stat(path)
		if err == nil && before != nil && after.ModTime().Equal(before.ModTime()) && after.Size() == before.Size() {
			ask(in, "Press Enter when the file is saved. ")
		}
	}
	return nil
}

func ask(in *bufio.Reader, prompt string) (string, bool) {
	fmt.Fprint(os.Stderr, prompt)
	s, err := in.ReadString('\n')
	if err != nil && s == "" {
		fmt.Fprintln(os.Stderr)
		return "", false
	}
	return strings.TrimSpace(s), true
}

// edit runs the editor on the session text until it is uploaded or the
// user quits; the session is kept on disk between runs.
func edit(s *Session, c *Client, in *bufio.Reader, comment string) error {
	line := 0
	for {
		if err := s.Save(); err != nil {
			return err
		}
		if err := runEditor(in, s.TextPath(), line); err != nil {
			return err
		}
		b, err := os.ReadFile(s.TextPath())
		if err != nil {
			return err
		}
		s.SetText(string(b))
		r := s.Check()
		r.Print(s.TextPath())
		line = r.Line
		if !r.Severe && r.Changes == 0 {
			note("Nothing to upload.")
			return nil
		}
	menu:
		for {
			prompt := "[u]pload, [e]dit, [s]how osmChange, [q]uit? "
			if r.Severe {
				prompt = "[e]dit, [q]uit? "
			}
			a, ok := ask(in, prompt)
			if !ok {
				a = "q"
			}
			switch {
			case a == "e":
				break menu
			case a == "q":
				note("The session is kept, run l0ed to continue.")
				return nil
			case a == "s" && !r.Severe:
				fmt.Print(WriteOSC(r.Export, 0))
			case a == "u" && !r.Severe:
				def := comment
				if def == "" {
					def = r.Comment()
				}
				p := "Changeset comment: "
				if def != "" {
					p = fmt.Sprintf("Changeset comment [%s]: ", def)
				}
				cm, _ := ask(in, p)
				if cm == "" {
					cm = def
				}
				if cm == "" {
					note("Please enter changeset comment.")
					continue
				}
				comment = cm
				err := upload(s, c, r, cm)
				if errors.Is(err, errConflict) {
					note("l0ed: %v", err)
					if err := s.CheckConflicts(c); err != nil {
						return err
					}
					break menu
				}
				if err != nil {
					note("l0ed: %v", err)
					continue
				}
				return nil
			}
		}
	}
}
