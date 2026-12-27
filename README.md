# l0ed

Edit OpenStreetMap data as [Level0L](https://wiki.openstreetmap.org/wiki/Level0L)
text in your `$EDITOR`. It is [Level0](https://wiki.openstreetmap.org/wiki/Level0)
for the terminal: download objects, edit the text, validate, upload a changeset.

    $ l0ed n54,w33!
    $EDITOR opens the text; on exit l0ed validates it:
    Changes: node: 1 modified; way: 1 modified
    [u]pload, [e]dit, [s]how osmChange, [q]uit? u
    Changeset comment: fix opening hours
    Changeset 123456 was uploaded successfully: https://www.openstreetmap.org/changeset/123456

## Usage

    l0ed [-r] [-m comment] [what ...]   add to the session and edit it
    l0ed add [-r] what ...              add to the session
    l0ed conflicts                      update modified objects, mark conflicts
    l0ed revert                         undo changes to downloaded objects
    l0ed validate                       check the session
    l0ed upload [-m comment]            validate and upload the session
    l0ed osc | osm | cat                print osmChange, OSM XML or the text
    l0ed clear                          empty the session
    l0ed login | logout
    l0ed version

`what` is what Level0's input field takes:

| Input | Downloads |
|---|---|
| `n54,w33,r7` | node 54, way 33, relation 7 (also `node 54`, `way/33`) |
| `w33!` | the way with its nodes (`/full`); `!w1,r2` does it for all |
| `n54*` | the object and its parent ways and relations |
| `n54.3` | version 3; to undelete, download the last version and write the deleted one in the header: `node 54.4: …` |
| `c123` | the contents of changeset 123 |
| osm.org or API URL | that object, changeset or call |
| map URL with `#map=`, or `lat,lon` | a small box around the point |
| Overpass `interpreter?data=` URL | the query result (use `out meta`) |
| file | an `.osm` or `.osc` file |

`-r` replaces the session instead of adding to it. Start `l0ed` with
nothing to continue editing, or to create objects from scratch.

The session survives between runs: quit, and `l0ed` brings it back.
After a successful upload it is emptied.

## Editing

    changeset              # optional: tags for the changeset
      source = survey

    node 1831881213: 54.0900666, 12.2539381
      name = Neu Broderstorf
      traffic_sign = city_limit

    way 26659127
      highway = unclassified
      nd 292403538
      nd -1                # a new node, defined below

    relation 56688
      type = route
      nd 294942404 stop
      wy 4579143 forward

    node -1: 54.09, 12.25  # new: negative id or no id
    -node 346364767        # delete

Comments start with `#` at the start of a line or after a header or a
member. `=` in keys is written `\=`. Versions are kept by l0ed, not in
the text.

If someone changed an object you edited, `l0ed conflicts` (and a failed
upload in the editor loop) marks it: your version is kept in a comment, the server version
gets a `!` header. Merge them and remove the `!`. Objects you did not
touch are updated quietly.

## Validation

Errors block the upload. Warnings are reported.

Errors (Level0's, plus checks Level0 does not have, marked +):
unresolved conflict `!`; deleting an unsaved object; node without
coordinates; members on a node; non-node members on a way; way with
fewer than two nodes; relation without members; duplicate tag; more than
one changeset block; object without downloaded base data; duplicate new
id; + duplicate object; + malformed header or unparsable line (Level0
silently drops it); + empty key; + coordinates out of range; + key or
value longer than 255 characters; + way with more than 2000 nodes; +
reference to a new object not in the text; + reference to an object
deleted in the text; + more than 10000 changes; + changeset block with
an id.

Warnings: coordinates on a way or relation; role on a way node; tag
without value (ignored); text before the first object; + duplicate
consecutive way nodes; + new untagged node or way that nothing uses; +
new relation without `type`; + key with spaces.

The server checks the rest (e.g. deleting a node still used by a way not
in the session); uploads are atomic, so a rejected one changes nothing.

## Login

    $ l0ed login

Open the printed URL, authorize, paste the code back. The token does not
expire; revoke it in your OSM settings under OAuth 2 applications.

l0ed has a built-in OAuth 2 application for openstreetmap.org. For other
servers (e.g. the dev server) register one at `<server>/oauth2/applications/new`
with redirect URI `urn:ietf:wg:oauth:2.0:oob`, "Confidential application"
unchecked and permissions "Read user preferences" and "Modify the map",
and set `L0ED_CLIENT_ID` to its client id.

## Files and environment

| | |
|---|---|
| `$XDG_STATE_HOME/l0ed/session.l0l` | the text being edited (default `~/.local/state`) |
| `$XDG_STATE_HOME/l0ed/base.json` | downloaded objects, the base for finding changes |
| `$XDG_CONFIG_HOME/l0ed/token-HOST` | OAuth token (default `~/.config`) |
| `L0ED_API` | API URL, default `https://api.openstreetmap.org/api/0.6/`; for testing use `https://master.apis.dev.openstreetmap.org/api/0.6/` |
| `L0ED_TOKEN` | token, instead of the file |
| `L0ED_CLIENT_ID` | OAuth application id for `login`, overrides the built-in one |
| `VISUAL`, `EDITOR` | the editor, default `vi` (Notepad on Windows); vi, nano, emacs, Notepad++, VS Code and others are opened at the first error |

Validation messages are `file:line: error: text`, so editors can jump to them.

## Install

    go install github.com/sikmir/l0ed@latest

or, with the man page:

    make && make install    # PREFIX=/usr/local

Go 1.22 or newer, no dependencies.

On Windows, download `l0ed-windows-amd64.exe` from the releases, rename it
to `l0ed.exe` and put it in a folder on `PATH`. It opens Notepad unless
`EDITOR` names another editor, e.g. `set EDITOR=code --wait` or
`set EDITOR=C:\Program Files\Notepad++\notepad++.exe` (quote the path if
arguments follow it). The session is kept in `%LocalAppData%\l0ed`, the
token in `%AppData%\l0ed`.

## License

ISC, see LICENSE. Level0 and the Level0L format are by Ilya Zverev;
l0ed follows Level0's logic closely.
