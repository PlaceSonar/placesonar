# Changelog

The notable changes of each version of PlaceSonar. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.1] - 2026-12-30

### Changed

- An address typed with a complement ("bâtiment B", "2e étage", "appt 12", "chez Dupont"), before or after it,
  now gives nearly always the same first suggestion as without it. New weight:
  `PLACESONAR_W_TEXT_COMPLEMENT_MATCH`.
- The README starts with an animation of the widget.
- Redis client 9.24.1.

## [0.1.0] - 2026-12-29

First public version: address autocomplete for checkout forms, on your own server.

### Suggestions

- `GET /suggestion` answers an address being typed with deliverable addresses: house number, street,
  postcode, city, country and coordinates.
- The data is OpenStreetMap, searched with Photon: the whole world, or a single country on a small machine.
- Results are scored and sorted for deliveries: shops, monuments and bus stops give way to addresses.
  Every weight can be changed in `.env`.
- A house number that OpenStreetMap does not know is kept, and flagged `housenumber_unverified`.
- Optional second source for France, off by default: the Base Adresse Nationale, searched with Addok. When
  it is slow or down, Photon answers alone.

### Widget

- `widget/`: two files that add the suggestions to an existing address form, without dependency. Keyboard
  and screen readers, light and dark, and the form still works by hand during an outage.

### Access from web pages

- Short-lived signed tokens (HMAC-SHA256), tied to the origin of one site, or for servers with an optional
  pinned IP. The secret can be changed without downtime.
- CORS headers, quotas per shop and per visitor IP, and a cap on the searches in progress.

### Operations

- Docker Compose stack: the Go service, Photon and a Redis cache. When Redis is down, the service still
  answers. It is only published on the local machine; TLS is up to your own reverse proxy.
- The Photon index is downloaded, then checked for updates every 24 hours. The previous index comes back
  when the new one does not answer.
- The addresses being typed are not written to the logs.
- `scripts/quickstart.sh` starts everything on one country, with a test page in English and French that
  explains the score of each suggestion.
- `scripts/check.sh` runs every check, including the replay of 278 real French addresses, cities and hamlets.

[0.1.1]: https://github.com/PlaceSonar/placesonar/releases/tag/v0.1.1
[0.1.0]: https://github.com/PlaceSonar/placesonar/releases/tag/v0.1.0
