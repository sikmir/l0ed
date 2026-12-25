package main

// OSM API access: what to download, fetching, uploading, OAuth 2 login.

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const bboxRadius = 0.0003 // degrees around a point

var errConflict = errors.New("conflict")

var (
	reAPIObject = regexp.MustCompile(`/api/0\.6/((?:node|way|relation|changeset)/\d+(?:/[0-9a-z]+)?)$`)
	reAPIMulti  = regexp.MustCompile(`/api/0\.6/((?:nodes\?nodes|ways\?ways|relations\?relations)=\d.*)$`)
	reAPIMap    = regexp.MustCompile(`/api/0\.6/(map\?bbox=.*)$`)
	reWebObject = regexp.MustCompile(`\.org/(?:browse/)?((node|way|relation)/\d+)(?:/[a-z]+)?(?:#.*)?$`)
	reWebCS     = regexp.MustCompile(`\.org/(?:browse/)?(changeset/\d+)(?:#.*)?$`)
	reOverpass  = regexp.MustCompile(`(?:overpass-api\.de/api|dev\.overpass-api\.de/[a-z0-9_]+|overpass\.private\.coffee/api|overpass\.kumi\.systems/api|overpass\.osm\.jp/api|maps\.mail\.ru/osm/tools/overpass/api|api\.openstreetmap\.fr/oapi|overpass\.openstreetmap\.ie/api)/interpreter\?data=.+$`)
	reIDList    = regexp.MustCompile(`^!?\s*[a-y]+[/\s]*[0-9.]+[!*]?(?:\s*,\s*[a-y]+[/\s]*[0-9.]+[!*]?)*$`)
	reID        = regexp.MustCompile(`^\s*(n|nd|node|w|wy|way|r|rel|relation|c|changeset)[\s/]*(\d+)(?:\.(\d+))?([!*]?)\s*$`)
	reMapURL    = regexp.MustCompile(`[0-9]{1,2}/(-?[0-9]{1,2}\.[0-9]+)/(-?[0-9]{1,3}\.[0-9]+)`)
	reLat       = regexp.MustCompile(`(?i)lat=(-?[0-9]{1,2}\.[0-9]+)`)
	reLon       = regexp.MustCompile(`(?i)lon=(-?[0-9]{1,3}\.[0-9]+)`)
	reLatLon    = regexp.MustCompile(`^(-?[0-9]{1,2}(?:\.[0-9]+)?)\s*,\s*(-?[0-9]{1,3}(?:\.[0-9]+)?)$`)
	reCommas    = regexp.MustCompile(`,+`)
)

var typeNames = map[byte]string{'n': "node", 'w': "way", 'r': "relation"}

// Resolve turns user input into URLs (or a local file) to download:
// object lists like "n54,w33!,r7*,n5.3,c123", osm.org and API URLs,
// Overpass URLs, map URLs and "lat,lon" (a small box around).
func Resolve(api, in string) ([]string, error) {
	s := strings.Trim(reCommas.ReplaceAllString(strings.TrimSpace(in), ","), ",")
	if m := reAPIObject.FindStringSubmatch(s); m != nil {
		return []string{api + m[1]}, nil
	}
	if m := reAPIMulti.FindStringSubmatch(s); m != nil {
		return []string{api + m[1]}, nil
	}
	if m := reAPIMap.FindStringSubmatch(s); m != nil {
		return []string{api + m[1]}, nil
	}
	if m := reWebObject.FindStringSubmatch(s); m != nil {
		u := api + m[1]
		if m[2] == "way" {
			u += "/full"
		}
		return []string{u}, nil
	}
	if m := reWebCS.FindStringSubmatch(s); m != nil {
		return []string{api + m[1] + "/download"}, nil
	}
	if m := reOverpass.FindString(s); m != "" {
		return []string{"https://" + m}, nil
	}
	if reIDList.MatchString(s) {
		full := strings.HasPrefix(s, "!")
		var urls []string
		for _, obj := range strings.Split(strings.TrimLeft(s, "! \t"), ",") {
			m := reID.FindStringSubmatch(obj)
			if m == nil {
				return nil, fmt.Errorf("cannot parse %q", obj)
			}
			if m[1][0] == 'c' {
				urls = append(urls, api+"changeset/"+m[2]+"/download")
				continue
			}
			typ := typeNames[m[1][0]]
			u := api + typ + "/" + m[2]
			switch {
			case m[3] != "":
				u += "/" + m[3]
			case m[4] == "*":
				if typ == "node" {
					urls = append(urls, u+"/ways")
				}
				urls = append(urls, u+"/relations")
			case typ != "node" && (m[4] == "!" || full):
				u += "/full"
			}
			urls = append(urls, u)
		}
		return urls, nil
	}
	lat, lon := "", ""
	if m := reLatLon.FindStringSubmatch(s); m != nil {
		lat, lon = m[1], m[2]
	}
	if m := reMapURL.FindStringSubmatch(s); m != nil {
		lat, lon = m[1], m[2]
	}
	if m := reLat.FindStringSubmatch(s); m != nil {
		lat = m[1]
	}
	if m := reLon.FindStringSubmatch(s); m != nil {
		lon = m[1]
	}
	if lat != "" && lon != "" {
		y, _ := strconv.ParseFloat(lat, 64)
		x, _ := strconv.ParseFloat(lon, 64)
		return []string{fmt.Sprintf("%smap?bbox=%.5f,%.5f,%.5f,%.5f", api,
			x-bboxRadius, y-bboxRadius, x+bboxRadius, y+bboxRadius)}, nil
	}
	if st, err := os.Stat(in); err == nil && !st.IsDir() {
		return []string{in}, nil
	}
	return nil, fmt.Errorf("could not parse %q", in)
}

type Client struct {
	API   string
	Token string
	HTTP  *http.Client
}

func short(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

func (c *Client) request(method, u, body, ctype string) (int, []byte, error) {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, u, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", "l0ed/"+version)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if c.Token != "" && strings.HasPrefix(u, c.API) { // never leak it to Overpass
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	return resp.StatusCode, b, err
}

// Get downloads and parses a URL or reads a local OSM/osmChange file.
func (c *Client) Get(src string) ([]*Object, error) {
	var b []byte
	var err error
	if strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "http://") {
		var st int
		st, b, err = c.request("GET", src, "", "")
		if err == nil && st != http.StatusOK {
			err = fmt.Errorf("HTTP %d: %s", st, short(b))
		}
	} else {
		b, err = os.ReadFile(src)
	}
	if err != nil {
		return nil, err
	}
	data, notes, err := ReadOSM(bytes.NewReader(b))
	for _, n := range notes {
		note("%s", n)
	}
	if err != nil {
		return nil, fmt.Errorf("parsing XML: %w", err)
	}
	return renumberCreated(data, nil), nil
}

// Upload creates a changeset, uploads the osmChange and closes it.
func (c *Client) Upload(ex []*Object, comment string) (int64, error) {
	if c.Token == "" {
		return 0, errors.New("not logged in, run 'l0ed login'")
	}
	cs := &Object{}
	for _, o := range ex {
		if o.Type == "changeset" {
			cs.Tags = append(cs.Tags, o.Tags...)
		}
	}
	if comment != "" {
		cs.SetTag("comment", comment)
	}
	cs.SetTag("created_by", generator)
	st, b, err := c.request("PUT", c.API+"changeset/create", ChangesetXML(cs.Tags), "text/xml")
	if err != nil {
		return 0, err
	}
	if st != http.StatusOK {
		return 0, fmt.Errorf("failed to create a changeset: HTTP %d: %s", st, short(b))
	}
	id, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("could not acquire changeset id: %s", short(b))
	}
	st, b, err = c.request("POST", fmt.Sprintf("%schangeset/%d/upload", c.API, id), WriteOSC(ex, id), "text/xml")
	cst, cb, cerr := c.request("PUT", fmt.Sprintf("%schangeset/%d/close", c.API, id), "", "")
	switch {
	case err != nil:
		return id, err
	case st == http.StatusConflict:
		return id, fmt.Errorf("%w while uploading changeset %d: %s", errConflict, id, short(b))
	case st != http.StatusOK:
		return id, fmt.Errorf("failed to upload changeset %d: HTTP %d: %s", id, st, short(b))
	}
	if cerr != nil || cst != http.StatusOK {
		note("warning: could not close changeset %d: %v %s", id, cerr, short(cb))
	}
	return id, nil
}

// WebBase is the website for an API URL, which also serves OAuth.
func WebBase(api string) string {
	u, err := url.Parse(api)
	if err != nil {
		return api
	}
	if u.Host == "api.openstreetmap.org" {
		u.Host = "www.openstreetmap.org"
	}
	return u.Scheme + "://" + u.Host
}

func tokenPath(api string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	u, err := url.Parse(api)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "l0ed", "token-"+u.Host), nil
}

func LoadToken(api string) string {
	if t := os.Getenv("L0ED_TOKEN"); t != "" {
		return t
	}
	p, err := tokenPath(api)
	if err != nil {
		return ""
	}
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

const oob = "urn:ietf:wg:oauth:2.0:oob"

// Built-in OAuth 2 applications by API host: public clients (no
// secret, PKCE), redirect URI oob, scopes read_prefs and write_api.
var clientIDs = map[string]string{
	"api.openstreetmap.org": "ofZKdAmaBlsWABBuhFmelesnAinKnQozq9iiwyBx0UE",
	"www.openstreetmap.org": "ofZKdAmaBlsWABBuhFmelesnAinKnQozq9iiwyBx0UE",
}

// ClientID is L0ED_CLIENT_ID or the built-in id for the API host.
func ClientID(api string) string {
	if id := os.Getenv("L0ED_CLIENT_ID"); id != "" {
		return id
	}
	if u, err := url.Parse(api); err == nil {
		return clientIDs[u.Host]
	}
	return ""
}

// Login runs the OAuth 2 authorization code flow with PKCE, where the
// user copies the code from the browser.
func Login(c *Client, in *bufio.Reader) error {
	web := WebBase(c.API)
	cid := ClientID(c.API)
	if cid == "" {
		return fmt.Errorf(`no built-in OAuth application for this server. Register one at
  %s/oauth2/applications/new
with redirect URI %s, "Confidential application" unchecked and
permissions "Read user preferences" and "Modify the map", then set
L0ED_CLIENT_ID to its client id`, web, oob)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	verifier := base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {cid},
		"redirect_uri":          {oob},
		"scope":                 {"read_prefs write_api"},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	fmt.Fprintf(os.Stderr, "Open this URL, authorize l0ed and paste the code here:\n\n  %s/oauth2/authorize?%s\n\nCode: ", web, q.Encode())
	code, err := in.ReadString('\n')
	if code = strings.TrimSpace(code); code == "" {
		return fmt.Errorf("no code given: %v", err)
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {oob},
		"client_id":     {cid},
		"code_verifier": {verifier},
	}
	st, b, err := c.request("POST", web+"/oauth2/token", form.Encode(), "application/x-www-form-urlencoded")
	if err != nil {
		return err
	}
	var t struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error_description"`
	}
	if json.Unmarshal(b, &t); t.AccessToken == "" {
		return fmt.Errorf("token request failed: HTTP %d: %s %s", st, t.Error, short(b))
	}
	p, err := tokenPath(c.API)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(p, []byte(t.AccessToken+"\n"), 0o600); err != nil {
		return err
	}
	c.Token = t.AccessToken
	st, b, err = c.request("GET", c.API+"user/details", "", "")
	var u struct {
		User struct {
			Name string `xml:"display_name,attr"`
		} `xml:"user"`
	}
	if err != nil || st != http.StatusOK || xml.Unmarshal(b, &u) != nil {
		return fmt.Errorf("token saved to %s, but checking it failed: %v %s", p, err, short(b))
	}
	note("Logged in as %s, token saved to %s.", u.User.Name, p)
	return nil
}

func Logout(api string) error {
	p, err := tokenPath(api)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
