English | [Français](README.fr.md)

# PlaceSonar — Address autocomplete (Go service + Photon + Redis)

**Self-hosted address autocomplete for checkout forms.** You type the beginning of an address, PlaceSonar
answers with the deliverable ones: house number, street, postcode, city, coordinates. No third party
sees what your customers type, and there is no bill per request.

<p align="center">
  <picture>
    <source media="(prefers-reduced-motion: reduce)" srcset="docs/widget.en.png">
    <img src="docs/widget.en.gif" width="744" alt="A delivery form: “8 rue de la paix paris” is typed, suggestions appear under the field, the first one is chosen, and the address, postcode 75002 and city Paris fill in">
  </picture>
</p>

- **Made for deliveries**: shops, bus stops and monuments give way to real addresses. The number typed is
  kept even when the map does not know it, and flagged as unverified.
- **Whole world**, from [OpenStreetMap](https://www.openstreetmap.org/) data, updated automatically. Or
  a single country, on a small machine.
- **Even better in France**, with the official address database as an
  [optional second source](#base-adresse-nationale-optional): 96 % of 294 real company addresses are
  among the 8 suggestions.
- **Safe to call from a web page**: tokens signed for one site and short-lived, quotas per shop and per
  visitor.
- **Ready for your form**: a small [widget](widget/README.md) without dependency, usable with the keyboard
  and a screen reader.
- **Every point explained**: the test page shows why a suggestion comes before another, and all the
  weights can be changed.

## Quick start

You need Docker with the compose plugin, and 3 GB of free memory.

```bash
git clone https://github.com/PlaceSonar/placesonar.git
cd placesonar
scripts/quickstart.sh                          # Luxembourg, 67 MB
# or: scripts/quickstart.sh europe/france-monacco   (5 GB)
```

It prints the link of a test page. For a real deployment, see [Deployment](#deployment); to use it in
your site, see the [integration guide](#integration-guide).

## How it works

A small **Go service** (`placesonar`) sits in front of a private
**[Photon](https://github.com/komoot/photon)** geocoder (OpenStreetMap, OpenSearch), **scores** the
candidates so only deliverable addresses bubble up, and **caches** the sorted results in **Redis**.

It exposes a **single business endpoint** — `GET /suggestion` — directly on an HTTP port.
The Go service is the **only consumer** of Photon. Bring **your own front** (TLS-terminating
reverse proxy, a UI, edge rate limiting, ...) in front of it as your deployment needs.

```
  :8080 (local, plain HTTP)                      :2322 internal
client ──────────────────▶  placesonar (Go)  ───────────────▶  photon
 (your front: TLS,         · HMAC token auth                  (OpenSearch,
  UI, rate limiting,        · Redis cache                      planet index,
  ... — optional)           · scoring                          24h auto-update,
                            · two-pass search                  atomic swap)
                                 │
                                 ▼
                            redis  (pure cache, LRU, no persistence)
```

Containers (`docker-compose.yml`): **photon**, **redis**, **placesonar**. For France, the official
address database can be added as a second source: see
[Base Adresse Nationale](#base-adresse-nationale-optional).

---

## Table of contents

- [The `/suggestion` API](#the-suggestion-api)
- [Scoring & result selection](#scoring--result-selection)
- [Authentication (HMAC tokens)](#authentication-hmac-tokens)
- [The demo console](#the-demo-console)
- [Photon (the geocoder)](#photon-the-geocoder)
- [Base Adresse Nationale (optional)](#base-adresse-nationale-optional)
- [Configuration (`.env`)](#configuration-env)
- [Deployment](#deployment)
- [Operations](#operations)
- [Integration guide](#integration-guide)
- [Data licence](#data-licence)
- [Known limitations](#known-limitations)
- [Contributing and licence](#contributing-and-licence)

---

## The `/suggestion` API

### `GET /suggestion`

Required header: **`X-PlaceSonar-Token`** (a query param `?t=` is also accepted but discouraged —
it ends up in logs).

| Param | Type | Required | Default | Rule |
|---|---|---|---|---|
| `q` | string | **yes** | — | Address text being typed. Rejected if empty after trim, or longer than ~120 chars. |
| `lang` | string | no | *auto* | `fr` / `en` / `de`; anything else → no `lang` sent to Photon (auto). |
| `countrycode` | string | no | — | ISO 3166-1 alpha-2 (e.g. `fr`), lower-cased, forwarded to Photon. |
| `limit` | int | no | `8` | Clamped to **1 → 20**. Applied only on output (see caching). |
| `debug` | `1` | no | — | Enriches the `200` body with scoring details (see below). |

### `200 OK`

```json
{
  "query": "12 rue de la paix",
  "lang": "fr",
  "countrycode": "fr",
  "count": 1,
  "cached": false,
  "suggestions": [
    {
      "label": "12 Rue de la Paix, 75002 Paris, France",
      "housenumber": "12", "street": "Rue de la Paix",
      "postcode": "75002", "city": "Paris", "district": null,
      "state": "Île-de-France", "country": "France", "countrycode": "FR",
      "lat": 48.8689, "lon": 2.3299, "type": "house", "score": 2690
    }
  ]
}
```

- `cached`: `true` when the answer came from Redis.
- `score`: the deliverability score (higher = better address). Only meaningful to compare the
  results of one query; do not hard-code a threshold.
- `housenumber_unverified`: present (`true`) when OpenStreetMap knows the street but not the number:
  `housenumber` is then the one the user typed, and `lat`/`lon` are those of the street. The address
  is very often right, but nothing confirms the number: do not refuse it, and do not show it as
  checked either.
- `type`: what OpenStreetMap knows, `house`, `street` (squares included; with an unverified number,
  or none), `locality` (a hamlet gives its name to `street`, a neighbourhood only when a house number
  was typed before it) or `city` (only `city` is filled, and `postcode` when there is just one).
- Places with the same name are told apart in `label` by their county or state
  (`Saint-Denis, Aude, France`).
- `countrycode` in a suggestion is upper case, as returned by Photon.
- `source`: `"ban"` when the address comes from the
  [Base Adresse Nationale](#base-adresse-nationale-optional), absent otherwise.

**Debug mode (`?debug=1`)** adds, per suggestion, `osm_key` / `osm_value` and a
`score_breakdown` (`[{rule, points, detail}]`), plus a top-level `debug` block:
`{ cache_key, photon_requests:[{url, params}], photon_raw:<raw Photon GeoJSON>,
latency_ms:{photon, total}, scoring_version }` (plus `ban_raw` and
`latency_ms.ban` with the BAN).

### Other responses

| Code | Case |
|---|---|
| `204 No Content` | Photon returned nothing (partial input, no such address). Cached with a short TTL. |
| `400 Bad Request` | `q` missing/empty, or too long. |
| `401 Unauthorized` | `X-PlaceSonar-Token` missing or invalid. |
| `414 URI Too Long` | Query string over 4 KB (checked before the token). |
| `429 Too Many Requests` | Quota of the shop or of the client IP exceeded (see [Quotas](#quotas)). |
| `502 Bad Gateway` | Photon unreachable / unreadable. |
| `503 Service Unavailable` | Too many searches in progress (see [Overload](#overload)). |
| `504 Gateway Timeout` | Photon too slow (timeout). |

`GET /health` (no auth) pings Redis + Photon; it is used by the Docker healthcheck
(`/placesonar -healthcheck`). It returns `503` when Photon is down, and `200` with
`"status": "degraded"` when only Redis or the BAN is: the service still answers, monitor that field.

**Without Redis** the service keeps answering straight from Photon: a cache read is cut after
250 ms, writes happen after the response, and after 3 failures in a row Redis is skipped for 5 s.

---

## Scoring & result selection

The service does **not** trust `osm_key`/`osm_value` alone — it evaluates each Photon result's
ability to fill a **deliverable e-commerce address**. The score **only orders** results; it never
filters by threshold. The full sorted list (capped at 20) is what gets cached.

### Photon searches + caching strategy

- Photon is **always queried with `limit=20`**, regardless of the client `limit`. The client
  `limit` only truncates the already-sorted, already-cached list. → one Photon round-trip covers
  every `limit` for a given `q`.
- The **cache key excludes `limit`**: `psn:<scoring_version>:<normalized q>|<lang>|<countrycode>`.
- When `q` **starts with a house number** (`12`, `12 bis`, `12B`, `12-14`), the service fires **two
  concurrent Photon searches** — the full query *and* the query without the leading number — then
  **combines** them. Otherwise (including a leading postcode), a single search runs. If only the
  second search fails, the incomplete result is served but **not cached**.
- When `q` holds a **complement** (`bâtiment B`), these searches run without it, and one more runs with the
  whole of `q`. The BAN, when enabled, is searched both ways too.
- Identical concurrent requests **share one search**, which goes on when the client that started it
  leaves.
- Results are **de-duplicated**:
  - by coordinates + properties (same feature returned by both searches);
  - by **address** (after scoring): identical labels collapse to one, and a street is dropped when
    the list holds the same street with **the number the user typed** (`27 Rue X, City` covers
    `Rue X, City` for the query `27 rue x`). Any other number leaves the street in the list;
  - places with the same label are **kept** when their county (or state) differs and they are over
    10 km apart.
- **Typed number unknown to OpenStreetMap**: the street is proposed with that number, flagged
  `housenumber_unverified`. The number must come right before the street, or right after it in the
  countries where it is the custom (`Hauptstrasse 12`); elsewhere it may be a postcode. When the
  number is known on another stretch of the same street, only that one gets it.

### How a query is read

The query is read **against each result**, because a word can play different parts: in
`rue du 8 mai 1945`, `8` belongs to the street, not to the address.

- **Complement**: what says where to go once at the address is set aside before the search, at the start of
  the query or after the street: a unit and its code (`bâtiment B`, `appt 12`, `esc. 2`, `flat 3`), a floor
  (`2e étage`, `rdc`), or a name after `chez`, `résidence`, `immeuble`… `14 rue saint honore paris bâtiment B`
  gives the same address as without `bâtiment B`. The complement is not returned. A street that is itself named
  after it (`Résidence du Parc Bâtiment B`) comes first.
- **House number**: the number at the start, else the first number outside the street
  (`Hauptstrasse 12`). `12 bis` = `12bis`; `12` against `12 bis` is neutral; `12-16` covers 12, 14
  and 16. Numbers of 5 digits or more are postcodes.
- **Postcode and city**: looked up in what is left once the number and the street are removed, so
  `rue de Lyon` does not designate the city of Lyon.
- **`st`**: a saint or a street, depending on the result (`St Denis`, `Main St`). Letters such as
  `œ`, `ß` or `ł` match `oe`, `ss` and `l`.
- **Unmatched words**: typed words found nowhere in the result. This is what keeps
  `12 rue victor hugo lyon` in Lyon, even when OpenStreetMap only knows a n° 12 elsewhere.
- **The typed street**: its words follow one another in the query, or the query is their beginning,
  and the result lacks none of the typed words. `14 rue saint honore paris` gives the Rue
  Saint-Honoré, even flagged `housenumber_unverified`, before the streets that only contain these
  words (`14 Rue du Faubourg Saint-Honoré`). The same street with a known number still comes first.

### Scoring scale

```
score = completeness + photon_layer_type + country + text_match + osm_signals
        − osm_noise_penalty +/− checkout_rules
```

| Block | Examples |
|---|---|
| **Completeness** | housenumber +250 (only when it is the typed one), street +200, postcode +120 (always for a city: large ones have several), city +120, countrycode +60, coords +80 |
| **Photon layer** (`type`) | house +250, street +170, locality +70, city +60, district +30, county −120, state −150, country −200, other −100 |
| **Country** (asymmetric) | exact match +200, wrong country −500, missing when expected −50, present when free +40, missing when free −20 |
| **Text match** vs the typed query | housenumber match +150, mismatch −300, not typed −150; street recognized +250 (+600 more for the typed one, after a house number), very different −80; all words present +300, or as prefixes +200; city in query +40; postcode match +150 (half while being typed); unmatched word −400 each (2 at most); query = city name +700, or its beginning +500; query starting with the whole name of a hamlet +150; street named after the typed complement +1300 |
| **OSM signals** | building +80, highway +60, place +20, residential value +30 |
| **OSM noise penalty** | tourism/historic/railway/natural/waterway −150, leisure −120, amenity/man_made −80, shop/office/craft −60 |
| **Checkout rules** | neither street nor number (city, locality and district exempted) −250; street without city −80; `house` without a number (bus stop, named building) −250 |

**Every weight above is configurable** via `PLACESONAR_W_*` environment variables (see
[Configuration](#configuration-env)) — defaults equal the table. The `scoring_version` (a hash of
the weights + Photon filters + a logic version) is part of the cache key, so **any change
auto-invalidates the cache**.

### Photon query filters

Each Photon request injects:
- `layer=` the **deliverable layers** (`PLACESONAR_PHOTON_LAYERS`, default `street,house,locality,city`);
- `osm_tag=!key` **exclusions** for non-address POIs (`PLACESONAR_PHOTON_EXCLUDE_OSM_TAGS`, default
  `amenity,shop,tourism,man_made,railway`).

---

## Authentication (HMAC tokens)

Access is gated by a **short-lived HMAC token**, validated **in the Go service** (fail-closed).
The signing secret (`PLACESONAR_HMAC_SECRET`) is shared with whatever mints tokens (e.g. your shop
backend) and never leaves the server side.

### Token specification

- **Algorithm**: HMAC-SHA256; the key is the secret **string**.
- **Encoding**: base64url, **no padding**.
- **Format**: `base64url(payloadJson) + "." + base64url( HMAC_SHA256(secret, base64url(payloadJson)) )`
  — note the HMAC is computed over the **encoded** payload segment.
- **Browser token** payload: `{ "o": "<exact origin>", "sid": "<shop id>", "exp": <unix s> }`
  — bound to the request `Origin` (or to the `Referer` when the browser sends no `Origin`, i.e. on a
  same-origin call).
- **Server token** payload: `{ "aud": "server", "sid": "<id>", "exp": <unix s>, "ip": "<opt>" }`
  — no Origin check; optional IP pinning. For server-to-server / cron / scripts only (works from
  anywhere if leaked).
- **Transport**: header `X-PlaceSonar-Token` (or `?t=`).
- **Rotation**: the service also accepts `PLACESONAR_HMAC_SECRET_PREV`, so the key can be rolled with
  no downtime.
- The client IP used for server-token pinning and for the quotas is taken from `X-Real-IP`, which **your** reverse
  proxy must set (and strip from client input). Exposed directly, `X-Real-IP` is spoofable.

Generate test tokens with [`scripts/gen-token.sh`](scripts/gen-token.sh) (reads the secret from
`.env`):

```bash
# Browser token (Origin-bound):
scripts/gen-token.sh https://shop.example shop123 600
# Server token (no Origin):
scripts/gen-token.sh --server my-client 3600 [pinnedIp]
```

### CORS

`/suggestion` can be called from any page: preflight requests are answered and every response,
errors included, carries `Access-Control-Allow-Origin: *`. This opens nothing by itself, a browser
token only works from the origin it was signed for. If your front already adds CORS headers, set
`PLACESONAR_CORS=false` (or remove them from the front): browsers reject duplicated headers.

### Quotas

A browser token is public: anyone can copy it from a shop page. Requests made with one are limited
**per client IP** (`PLACESONAR_RATE_IP`, 10/s) then **per shop** (`PLACESONAR_RATE_SHOP`, 20/s, keyed on
`sid`), with bursts of twice the rate. Beyond that the answer is `429` with `Retry-After`, and one
log line per minute (`rate limit reached by …`).

- **Server tokens are exempt**: keep them on your servers.
- **The IP quota needs `X-Real-IP`**, set by your front. When the address is a private one (front
  that does not send it), the IP quota is skipped, otherwise all customers would share it. A front
  on a *public* address must send `X-Real-IP`, or set `PLACESONAR_RATE_IP=0`.
- The counters are in memory: they do not depend on Redis, restart from zero with the service, and
  are per instance.

### Overload

At most `PLACESONAR_PHOTON_CONCURRENCY` (16) searches run at the same time, all clients included. When
no slot is free within 300 ms the answer is `503` with `Retry-After`; cached answers are still
served. This keeps Photon working at full speed and lets the service recover at once. It does not
tell attackers from customers: under a massive attack using the tokens of many shops from many
addresses, customers get `503` too, and the filtering has to happen at your front.

---

## The demo console

![The test page: suggestions for an address being typed, with their score](docs/demo.jpg)

A single-file vanilla-JS console lives at [`demo/index.html`](demo/index.html), wired to
`GET /suggestion` only. It is a debugging tool: type an address and watch the scored suggestions
plus a full debug pane (request + **Photon filters**, response chips, decoded token, raw JSON,
reproducible `curl`, per-result **score breakdown**, and the raw **unsorted** Photon GeoJSON). It is in
English or French, and loads nothing from other sites.

[`scripts/quickstart.sh`](#quick-start) starts it by itself. To add it to a running stack, use
the commands below, then open <http://localhost:8081> and paste a server token:

```bash
docker compose --profile demo up -d --no-deps demo
scripts/gen-token.sh --server demo 3600       # the first line is the token
docker compose --profile demo rm -sf demo     # remove the console
```

It only listens on the machine itself (`PLACESONAR_DEMO_PORT`); from another one, use an SSH tunnel:
`ssh -L 8081:localhost:8081 <server>`. The token is kept in the `localStorage` of the browser.

---

## Photon (the geocoder)

Photon is a standalone geocoder built on **OpenSearch** (it does *not* use GraphHopper as an
engine). This deployment uses the **GraphHopper prebuilt dump** (download + extract) rather than
building from Nominatim — the simplest/robust trade-off for the planet (no PostgreSQL, no import;
the cost is ~weekly freshness instead of near-real-time).

### Host requirements (planet)

| Resource | Recommendation |
|---|---|
| **Disk** | ~200–250 GB free (index ~95 GB + staging during the swap), **SSD/NVMe** strongly advised |
| **RAM** | 64 GB+ ideal (works with less, but slower; mind the `PHOTON_HEAP`) |
| **Network** | multi-hour initial download (~64 GB compressed) |
| Docker | Docker Engine + the `docker compose` plugin |

### Automatic database update (every 24h)

Driven internally by [`photon/entrypoint.sh`](photon/entrypoint.sh): every `UPDATE_INTERVAL`,
fetch the dump's remote MD5; if unchanged → no download; otherwise stream-download into a staging
dir while the live instance keeps serving (PARALLEL), then **swap** + JVM restart. The
Photon container and its `photon_data` volume are **never touched** by `placesonar` rebuilds, so the
planet index is not re-downloaded on app deploys.

- **Interruptions**: the dump is fetched in chunks (`DOWNLOAD_CHUNK_MB`), each retried on its own
  (about 25 min of outage tolerated by default). Restarting the container starts the download over.
- **Swap**: Photon is fully stopped before the directories are renamed.
- **Rollback**: the previous index is deleted only once the new one answers. After 3 crashes, or
  `VALIDATION_TIMEOUT` without an answer, it is restored and the faulty version is not downloaded
  again (`WARNING: version … was rejected` in the logs, at each check).
- **Unexpected stop**: a container killed at any point of the swap resumes it at the next start.

The supervisor has its own tests (fake JVM, faulty mirror; Docker only, less than a minute once the
image is built): `python3 photon/tests/run.py`.

> Iterate fast without the planet: point `DUMP_URL` to a small country extract in `.env`, e.g.
> Andorra (2 MB)
> `https://download1.graphhopper.com/public/europe/andorra/photon-db-andorra-1.0-latest.tar.bz2`.

---

## Base Adresse Nationale (optional)

The [BAN](https://adresse.data.gouv.fr) is the official French address database. OpenStreetMap knows
most French streets but misses many house numbers and hamlets; the BAN has them. It is searched with
[Addok](https://github.com/addok/addok), next to Photon and only for the requests with
`countrycode=fr`. **It is off by default.**

Measured on the whole of France, on 294 company addresses picked at random in the SIRENE register,
typed in full:

| | Photon alone | with the BAN |
|---|---|---|
| Right address in the 8 suggestions, number confirmed | 157 (53 %) | 265 (90 %) |
| … or number `housenumber_unverified` | 274 (93 %) | 283 (96 %) |

It costs about **4 GB of memory** (plan for 6) and 3.3 GB of disk (6 GB more while updating). To turn it on, set
`PLACESONAR_BAN_URL=http://addok:7878` in `.env`, then:

```bash
docker compose --profile ban up -d --no-deps ban-data ban-redis addok placesonar
```

The index (2.5 GB) is downloaded first. To refresh it, every month for example:

```bash
docker compose --profile ban run --rm --no-deps -e BAN_UPDATE=1 ban-data   # the service keeps running
docker compose --profile ban restart ban-redis addok                       # Photon alone for ~1 min
```

To turn it off, empty `PLACESONAR_BAN_URL`, run `docker compose up -d --no-deps placesonar`, then
`docker compose --profile ban rm -sf ban-data ban-redis addok`.

- **It never blocks the answer**: past `PLACESONAR_BAN_TIMEOUT_MS`, or when Addok is down, Photon
  answers alone, and that result is cached for a short time only. After 3 failures in a row, Addok is
  skipped for 5 s. Conversely, the BAN answers alone when Photon is down.
- The cities still come from Photon only, which orders them by importance.
- The Addok image is built from [`ban/`](ban/): the one of the BAN dates back to October 2022 and logs
  every address being typed. Rebuild it from time to time for the security fixes of Python and Debian
  (`docker compose --profile ban build --pull addok`, then `up -d --no-deps addok`).
- `addok-fr` and `addok-france` must stay at the versions that built the index, see
  `ban/requirements.txt`. After changing any version there, or if confirmed numbers become rare after
  a refresh, check that `13 rue de la paix 75002 paris` still gives a number without
  `housenumber_unverified`.

---

## Configuration (`.env`)

Copy `.env.example` to `.env` and adjust. The `placesonar` service reads it via `env_file: .env`;
the others only receive the variables that concern them, never the HMAC secret. (The Go service's internal endpoints — `PLACESONAR_PHOTON_URL`, `PLACESONAR_REDIS_ADDR`,
`PLACESONAR_LISTEN_ADDR` — are also pinned in `docker-compose.yml` so the wiring is correct even if
`.env` omits them.)

**Service & infra**

| Variable | Default | Purpose |
|---|---|---|
| `PLACESONAR_HMAC_SECRET` | *(required)* | HMAC secret (`openssl rand -hex 32`); shared with the minting side. |
| `PLACESONAR_HMAC_SECRET_PREV` | *(empty)* | Second secret accepted during rotation. |
| `PLACESONAR_PHOTON_URL` | `http://photon:2322` | Photon base URL (the only consumer). |
| `PLACESONAR_PHOTON_TIMEOUT_MS` | `1500` | Per-call Photon timeout. |
| `PLACESONAR_PHOTON_LIMIT` | `20` | Fixed limit sent to Photon. |
| `PLACESONAR_PHOTON_CONCURRENCY` | `16` | Searches in progress at the same time (`0` = no cap), see [Overload](#overload). |
| `PLACESONAR_BAN_URL` | *(empty)* | Addok base URL, see [Base Adresse Nationale](#base-adresse-nationale-optional). Empty = disabled. |
| `PLACESONAR_BAN_TIMEOUT_MS` | `500` | Time given to Addok. |
| `BAN_WORKERS` | `4` | Processes of Addok. |
| `BAN_DATA_URL` | adresse.data.gouv.fr | Index of Addok to download. |
| `PLACESONAR_REDIS_ADDR` | `redis:6379` | Redis address. |
| `PLACESONAR_REDIS_DB` | `0` | Redis DB index. |
| `PLACESONAR_REDIS_MAXMEMORY` | `20gb` | Redis `maxmemory` (compose substitution; LRU eviction, no persistence). |
| `PLACESONAR_CACHE_TTL_POSITIVE` | `120h` | TTL for positive entries (5 days; `0` = not cached). |
| `PLACESONAR_CACHE_TTL_NEGATIVE` | `60s` | TTL for negative (empty-result) entries (`0` = not cached). |
| `PLACESONAR_DEFAULT_LIMIT` | `8` | Default `limit`. |
| `PLACESONAR_CORS` | `true` | [CORS](#cors) headers on `/suggestion`. |
| `PLACESONAR_RATE_SHOP` / `PLACESONAR_RATE_IP` | `20` / `10` | [Quotas](#quotas), in requests per second (`0` = no limit). |
| `PLACESONAR_LISTEN_ADDR` | `:8080` | Go HTTP bind address (inside the container). |
| `PLACESONAR_PORT` | `8080` | Host port docker-compose publishes the Go service on. |
| `PLACESONAR_BIND` | `127.0.0.1` | Address of that port: this machine only. For a front on another server, the private address of this one; Docker bypasses `ufw`, avoid `0.0.0.0`. |
| `PLACESONAR_REDIS_MEMORY_LIMIT` | `24gb` | Memory limit of the Redis container, 20 % above `PLACESONAR_REDIS_MAXMEMORY`. |
| `PLACESONAR_DEMO_PORT` | `8081` | Local port of the [demo console](#the-demo-console). |

**Photon filters**

| Variable | Default | Purpose |
|---|---|---|
| `PLACESONAR_PHOTON_LAYERS` | `street,house,locality,city` | Deliverable layers (comma list). |
| `PLACESONAR_PHOTON_EXCLUDE_OSM_TAGS` | `amenity,shop,tourism,man_made,railway` | osm keys excluded (the client prefixes `!`). |

`PLACESONAR_STOP_WORDS` replaces the list of small words ignored when the input is compared with a street or
a city (`de`, `la`, `of`, `the`…).

**Scoring weights** — every weight from the [scoring table](#scoring-scale) is overridable:
`PLACESONAR_W_COMPLETENESS_*`, `PLACESONAR_W_TYPE_*`, `PLACESONAR_W_COUNTRY_*`, `PLACESONAR_W_TEXT_*`,
`PLACESONAR_W_OSM_*`, `PLACESONAR_W_SOURCE_BAN`, `PLACESONAR_W_NOISE_*`, `PLACESONAR_W_RULE_*` (full list with defaults in
`.env.example`). A value that is not an integer stops the service at startup, with its name.

**Photon image**

| Variable | Default | Purpose |
|---|---|---|
| `PHOTON_VERSION` | `1.2.0` | Photon jar version (komoot release tag). |
| `PHOTON_REGION` | `planet` | Coverage. |
| `PHOTON_HEAP` | `8G` | JVM heap (raise to match RAM). |
| `PHOTON_MEMORY_LIMIT` | `0` (none) | Memory limit of the container. It includes the page cache: too low, Photon is slow. |
| `UPDATE_INTERVAL` | `24h` | Update check interval. |
| `INITIAL_DOWNLOAD` | `true` | Download the index when the volume is empty. |
| `BASE_URL` / `DUMP_URL` | graphhopper | Dump source / explicit dump override. |
| `VALIDATION_TIMEOUT` | `900` | Seconds given to a new index to answer before the rollback. |
| `DOWNLOAD_CHUNK_MB` / `DOWNLOAD_MAX_RETRIES` | `256` / `10` | Chunk size / retries per chunk. |
| `ENABLE_METRICS` | `false` | Prometheus metrics of Photon (`/metrics`), on the internal network only. |

---

## Deployment

The steps below assume a fresh **Debian** VPS with **Docker + the compose plugin** installed,
`vm.max_map_count=262144` set (required by Photon's OpenSearch engine), and enough disk/RAM (see
[Host requirements](#host-requirements-planet)). TLS, a public domain and any UI are **out of
scope** — put your own front (nginx, Caddy, Traefik, a load balancer, ...) in front of the
published Go port.

### 1. Configure `.env`

```bash
git clone https://github.com/PlaceSonar/placesonar.git
cd placesonar
cp .env.example .env
# set at least: PLACESONAR_HMAC_SECRET (openssl rand -hex 32), PHOTON_HEAP, PLACESONAR_PORT
```

### 2. Start the stack

```bash
docker compose up -d          # photon then downloads the planet (hours, watch the logs)
```

The three containers start at once. Until the index is ready, `photon` and `placesonar` are reported
`unhealthy` and `/suggestion` answers `502`: this is expected, there is nothing to restart. Do not
recreate `photon` in the meantime, the download would start over.

### 3. Verify

```bash
docker compose ps                                         # all healthy once the index is ready
docker compose exec placesonar /placesonar -healthcheck   # exit 0 once Photon is ready

TOK=$(./scripts/gen-token.sh --server test 600)     # server token: no Origin needed for curl
curl -s -H "X-PlaceSonar-Token: $TOK" \
  "http://localhost:8080/suggestion?q=12+rue+de+la+paix&countrycode=fr&limit=5&debug=1"
# no token → 401 · empty q → 400 · no result → 204
```

---

## Operations

```bash
docker compose ps
docker compose logs -f placesonar          # Go service (startup logs photon/redis/scoring version)
docker compose logs -f photon              # supervisor + Photon (download/swap)
```

Failed Photon searches are logged with their cause (`search failed: …`), once every 10 s at most and
without the address being typed.

**Deploy a `placesonar` code change (without touching Photon/Redis):**

```bash
git pull
docker compose build placesonar
docker compose up -d --no-deps placesonar
```

The requests in progress finish before the old container stops. New ones are refused until the new
container listens (a second or two): have your front retry them if that matters.

> A bare `docker compose up -d` only recreates **photon** when one of its own variables changed (see
> the *Photon image* table). `--no-deps <service>` makes sure of it.

**Run every check** (tests, quality of the suggestions, deployment files, Photon supervisor), before
each commit; it only needs Docker, bash and python3:

```bash
scripts/check.sh        # or only one part: go, deploy, photon, widget
```

The quality check replays 278 real addresses, cities and hamlets of France against recorded answers of
Photon and Addok, and fails when fewer of them are found, or ranked first, than before
(`placesonar/internal/server/quality_test.go`).

**Flush the Redis cache (live, no downtime):**

```bash
docker compose exec redis redis-cli FLUSHALL ASYNC
```

Usually unnecessary: changing scoring weights, Photon filters, or the dedup/search logic changes
`scoring_version`, which already invalidates old cache keys automatically.

---

## Integration guide

The geocoding API is meant to be called from shop frontends. Calls are authorized by a short-lived
HMAC token **minted server-side** by your backend (the secret never reaches the browser)
and **sent by the frontend** on every call.

### Backend (PHP): minting

```php
final class PlaceSonarToken {
    public function __construct(private string $secret) {}

    // Browser token, bound to the shop origin (no path, no trailing slash).
    public function mint(string $origin, string $shopId, int $ttl = 600): string {
        $p   = self::b64url(json_encode(
            ['o' => $origin, 'sid' => $shopId, 'exp' => time() + $ttl],
            JSON_UNESCAPED_SLASHES | JSON_THROW_ON_ERROR));
        $sig = self::b64url(hash_hmac('sha256', $p, $this->secret, true));
        return "$p.$sig";
    }
    private static function b64url(string $b): string {
        return rtrim(strtr(base64_encode($b), '+/', '-_'), '=');
    }
}

// Server token (no Origin), for server-to-server / cron:
function placesonar_server_token(string $clientId, string $secret, int $ttl = 3600, ?string $ip = null): string {
    $claims = ['aud' => 'server', 'sid' => $clientId, 'exp' => time() + $ttl];
    if ($ip !== null) { $claims['ip'] = $ip; }
    $p   = rtrim(strtr(base64_encode(json_encode($claims, JSON_UNESCAPED_SLASHES)), '+/', '-_'), '=');
    $sig = rtrim(strtr(base64_encode(hash_hmac('sha256', $p, $secret, true)), '+/', '-_'), '=');
    return "$p.$sig";
}
```

Inject the token at page render and expose a small **session-authenticated** refresh endpoint
(e.g. `GET /placesonar-token` returning `{ "token": "...", "expiresIn": 600 }`) so long-lived pages
can renew on `401`. Always derive `origin`/`shopId` **server-side** (from the shop/session),
never from client input.

> **Node.js** equivalent: `b64url(crypto.createHmac('sha256', secret).update(p).digest())` with
> the same payload.

### Frontend: the ready-made widget

[`widget/`](widget/README.md) adds the suggestions to an existing address form: two files to copy, no
dependency nor build step. It handles the token renewal, the keyboard, screen readers, outages and the
credit of the data.

```html
<link rel="stylesheet" href="/placesonar.css">
<script src="/placesonar.js"></script>
<script>
  PlaceSonar.attach({
    url: "https://geo.example.com",
    token: () => fetch("/placesonar-token").then((r) => r.json()).then((answer) => answer.token),
    input: "#address",
    fields: { address: "#address", postcode: "#postcode", city: "#city", country: "#country" },
    countrycode: "fr",
  });
</script>
```

To try it on this machine: `python3 widget/example-server.py`, then <http://localhost:8090>.

### Frontend: calling `/suggestion` yourself

```js
async function suggest(q) {
  const url = `https://geo.example.com/suggestion?` +
    new URLSearchParams({ q, limit: 8, lang: 'fr', countrycode: 'fr' });
  let r = await fetch(url, { headers: { 'X-PlaceSonar-Token': window.PLACESONAR_TOKEN } });
  if (r.status === 401) {                          // token expired/invalid
    window.PLACESONAR_TOKEN = await refreshToken();   // GET /placesonar-token on YOUR backend
    r = await fetch(url, { headers: { 'X-PlaceSonar-Token': window.PLACESONAR_TOKEN } });
  }
  if (r.status === 204 || r.status === 429) return []; // no suggestion / too fast
  if (!r.ok) throw new Error(`PlaceSonar ${r.status}`);
  return (await r.json()).suggestions;             // [{ label, housenumber, street, city, lat, lon, score, ... }]
}
```

When the chosen suggestion has `housenumber_unverified: true`, fill the form as usual and let the
customer correct the number. Credit OpenStreetMap next to the suggestions (see
[Data licence](#data-licence)).

Recommended UX: **debounce ≥ 250 ms**, require **≥ 3 characters**, and cancel the in-flight
request (`AbortController`) when the user keeps typing.

| Status | Meaning | What to do |
|---|---|---|
| `200` | OK | Render `suggestions`. |
| `204` | No suggestion for this input | Clear the dropdown. |
| `400` | `q` empty/too long | Fix input. |
| `401` | Token missing/invalid/expired | Refresh and retry **once**. |
| `429` | Quota exceeded | Ignore it: the next keystroke asks again. |
| `502` / `503` / `504` | Photon unavailable / saturated / slow | Back off and retry. |

---

## Data licence

The addresses come from **OpenStreetMap**, under the
[ODbL](https://opendatacommons.org/licenses/odbl/). A geocoder and the applications that use it
**must credit OpenStreetMap**
([attribution guidelines](https://osmfoundation.org/wiki/Licence/Attribution_Guidelines)): each shop
that shows the suggestions has to display it, for example under the list:

```html
<small><a href="https://www.openstreetmap.org/copyright">© OpenStreetMap contributors</a></small>
```

With the [BAN](#base-adresse-nationale-optional) turned on, credit it too: its
[Licence Ouverte 2.0](https://www.etalab.gouv.fr/licence-ouverte-open-licence/) asks for the source
and the date of the data (`docker compose exec addok cat /data/ready`), for example
`Base Adresse Nationale, 29/12/2026`.

The recorded answers of the quality check (`placesonar/internal/server/testdata/`) are extracts of both
databases, under the same licences.

---

## Known limitations

- **No front / TLS provided.** The Go service speaks plain HTTP on its port; bring your own
  reverse proxy (nginx, Caddy, Traefik, a load balancer, ...) for TLS, a UI and edge controls.
- **Quotas and the search cap are per instance**; the quotas only cover browser tokens.
- **Index swap window**: reloading the planet index takes seconds to ~1–2 min; during it Photon is
  briefly unavailable (the Go service returns `502`/`504`; clients should retry). A fully
  zero-downtime hot swap would double the RAM and is not used for the planet.
- **Data freshness** is bound to the GraphHopper dump cadence (~weekly). Sub-weekly freshness would
  require a Nominatim build stack (not provided here).
```

---

## Contributing and licence

See [CONTRIBUTING.md](CONTRIBUTING.md), and [SECURITY.md](SECURITY.md) for vulnerabilities. The code is
under the [MIT licence](LICENSE); the addresses have [their own](#data-licence).
