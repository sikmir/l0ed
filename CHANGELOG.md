# Changelog

## 0.1.0 (2026-12-25)

Initial release.

- Download OpenStreetMap objects by ids or URLs (osm.org, API, Overpass,
  map), around a point, or from `.osm`/`.osc` files.
- Edit them as Level0L text in `$EDITOR`; the session is kept until it is
  uploaded.
- Validation before upload, with `file:line:` messages.
- Conflict check, revert, osmChange and OSM XML export.
- Upload with a changeset comment and tags; OAuth 2 login.
