# PCS · Pharmacies Completeness Status

Sister project of [CSCS](https://github.com/giopera/pun-viewer) (charging stations) and
[FSCS](https://github.com/giopera/fuel-viewer) (fuel). It matches the pharmacies and
parapharmacies in the open data of the Ministero della Salute with **OpenStreetMap**.

- **Web panel:** `web/` (static, GitHub Pages; at <https://pharmacies.giope.re>)
- **API:** `backend/` (Go, Docker Compose; at <https://api-pharmacies.giope.re>)

```
 ┌─ osm-updater stack (github.com/giopera/osm-updater) ───────────────────┐
 │ OSM Italy extract + minutely diffs ──► updater ──► PostGIS             │
 │                                    control API ◄── "track pharmacies"  │
 └────────────────────────────────────────────┬───────────────────────────┘
                    view osm_feeds.pcs_pharmacies │ (schema `pcs`: PCS tables)
 ┌─ PCS stack (this repository) ──────────────▼───────────────────────────┐
 │ Ministry JSON ──► pharmacies + parapharmacies ─► comparison ─► API ─► web
 │                                                       └─► .osm.pbf dumps
 └────────────────────────────────────────────────────────────────────────┘
```

## Data source

Ministero della Salute, [IODL 2.0](https://www.dati.gov.it/iodl/2.0/):
[Farmacie](https://www.dati.salute.gov.it/it/dataset/farmacie/) (about 20,800 active) and
[Parafarmacie](https://www.dati.salute.gov.it/it/dataset/parafarmacie/) (about 7,200 active).

The file names change with every extraction (`FRM_FARMA_5_20261215.json`), so the worker reads
the link from the dataset page every six hours (`MSAL_CHECK_INTERVAL`) and imports a new
extraction in one transaction. Rows with an end of validity are not active: they only tell
which codes have been closed. A list smaller than 80 % of the previous one is refused
(`MSAL_MIN_RATIO`), and `/v1/status` shows a warning.

The Ministry's server only accepts the RSA key exchange, which Go no longer offers by default:
`netx.RSAClient` turns it on for those requests, with the usual certificate checks.

**Fallback.** [All The Places](https://www.alltheplaces.xyz/) collects the same active rows every
week. The worker uses it when the Ministry's site fails and there is no data yet, or the
data is older than `MSAL_FALLBACK_DAYS` (10). It has no closed codes.

**Positions.** About a third of the shops share their exact coordinates with shops at other
addresses (the centre of a town), and about 1,900 have none. The first are marked
`approx`: they are never matched by distance alone, never get an arrow, are faded on the map,
and the page does not offer to add them at that point. The second can only be matched by
code or VAT number; the ones left are listed by `/v1/unplaced`.

**Lombardy.** Regione Lombardia publishes its own list,
[Elenco Completo Farmacie](https://www.dati.lombardia.it/d/f77v-rpny) (ARIA, about 3,050 pharmacies,
refreshed monthly, no parapharmacies). Its positions are much better: on the pharmacies found on OSM by
code, half are within 13 m of the OSM object, against about 850 m for the Ministry's. The
worker checks it once a day (`LOMBARDIA_CHECK_INTERVAL`) and the comparison uses its positions in
place of the Ministry's. Its codes are its own, so `conflate/region.go` joins the two lists by VAT
number, town and address, and only when one choice is left on both sides (about 96 %). When OSM has the
same name or address near the Ministry's position and not near the region's, the Ministry's
is kept. `position_source` says which one a shop has. Set `LOMBARDIA_URL=` (empty) to turn it off.

The licence is CC BY 4.0 according to [dati.gov.it](https://www.dati.gov.it) (the region's portal states
none). Comparing is fine, but copying into OSM needs a waiver, so the page never offers to
create a point at one of these positions.

## OSM tags from the Ministry

| Tag | From |
| --- | --- |
| `amenity=pharmacy`, `healthcare=pharmacy` | Both lists, as the Italian community tags them. |
| `dispensing` | `yes` for a pharmacy, `no` for a parapharmacy. |
| [`ref:msal`](https://wiki.openstreetmap.org/wiki/IT:Key:ref:msal) | The Ministry's code. Parapharmacy codes have six digits and start with 0: 004839 and 4839 are different shops. |
| `ref:vatin` | The VAT number, with `IT`. |
| `name`, `addr:*` | Shown, never compared or proposed. The Ministry's name is often the company or its owner, not the sign. |

## Comparison with OSM

**`match_type`**

| Type | Meaning |
| --- | --- |
| `ref` | The OSM object carries the shop's `ref:msal`, at any distance. |
| `vat` | It carries the same `ref:vatin`, within 1 km (`VAT_RADIUS_M`; 15 km with an approximate position). |
| `near` | An OSM pharmacy within 75 m (`NEAR_RADIUS_M`). |
| `probable` | A similar name or the same address within 500 m (`MATCH_RADIUS_M`), or 3 km (`APPROX_RADIUS_M`) with an approximate position; or no name on OSM to compare, within 150 m. |
| `msal_only` | Nothing suitable on OSM. The nearest OSM objects are listed as hints. |
| `osm_only` | On OSM, with no active code assigned. `note` says why when its code tells: closed by the Ministry, or also on another object. |

Matching is one-to-one, best score first. An object that carries the code of another active
shop is never taken. A pharmacy and a parapharmacy (as OSM states it) match only by code, or
with a similar name or address, and then `dispensing` is a conflict. `shop=chemist` objects are
in the feed because some parapharmacies are mapped that way: they need a code, or a similar
name or address, and the ones left are ignored.

**`tag_status`** (matched shops): `ok`, `missing` or `conflict`, on `amenity`, `healthcare`,
`dispensing`, `ref:msal` and `ref:vatin`. The `diff` field gives `[ministry, osm, state]` per
differing key. `ambiguous` flags another OSM object that was almost as good a candidate.

## API

All endpoints are read-only and return JSON with ETag caching and gzip. `GET /docs` has the OpenAPI page.

| Endpoint | Description |
| --- | --- |
| `GET /v1/stations?bbox=minLon,minLat,maxLon,maxLat` | Comparison results as GeoJSON (grid clusters when more than `limit`). Filters: `types`, `tags`, `kinds` (farmacia, parafarmacia), `ambiguous`, `name`. |
| `GET /v1/stations/{id}` | Full record (`msal:<ref:msal>` or `osm:n123`): both sets of tags, differences, candidates. |
| `GET /v1/unplaced` | Shops without coordinates and not found on OSM. |
| `GET /v1/stats?by=match_type\|region` | Counts per match type, or per region. |
| `GET /v1/status` | Ministry extraction, Lombardy's list, OSM feed state, last rebuild, errors and warnings. |
| `GET /v1/dumps/latest.osm.pbf` | The latest comparison as an OSM PBF (`msal:*`, `osm:*`, `match:*` tags). |

## Running the API (Docker)

Requirements: Docker with the Compose plugin and a running
[osm-updater](https://github.com/giopera/osm-updater) stack on the same host
(it owns PostGIS and the Docker network `osm`). PCS has its own schema (`pcs`), feed
(`pcs_pharmacies`) and port (8088).

```sh
# 1. In the osm-updater directory: a database login for PCS
docker compose exec updater osm-updater add-client pcs
#    prints postgresql://pcs:<password>@postgis:5432/geo

# 2. Here
git clone https://github.com/giopera/pharmacy-viewer.git && cd pharmacy-viewer
cp .env.example .env        # set PCS_DATABASE_URL (step 1) and UPDATER_TOKEN (the updater's CONTROL_TOKEN)
docker compose up -d        # pulls ghcr.io/giopera/pharmacy-viewer (or: docker compose up -d --build)
docker compose logs -f worker
```

Then point `api-pharmacies.giope.re` at `127.0.0.1:8088`.

To update: `git pull && docker compose pull && docker compose up -d`.

Useful commands:

```sh
docker compose exec worker pcs worker msal       # download and import the Ministry's lists now
docker compose exec worker pcs worker conflate   # rebuild the comparison now
docker compose exec worker pcs worker export     # write a new PBF snapshot now
docker compose exec worker pcs worker osm-feed   # register the OSM feed again and show its state
docker compose exec worker pcs worker streets    # look up street names now
curl -s localhost:8088/v1/status | jq
```

## Web panel

`web/` is a static page in Italian (MapLibre GL, no build step), with the features of the CSCS
map. Circles are pharmacies and squares parapharmacies. Set the API URL and the optional MapTiler
key in `web/config.js` (without a key, or when MapTiler refuses it, the official OSM vector tiles
are used). Test locally with `python -m http.server -d web 5173` and
`http://localhost:5173/?api=http://localhost:8088`.

Lines from the Ministry's position to the OSM object are drawn only up to 500 m; longer ones
appear for the pharmacy open in the details. An open pharmacy is in the address and can be shared:
`?r=msal:2756`, or `?r=n123` for an object only on OSM. The completeness figure counts the whole
Ministry list, including the shops without a position, which are not on the map.

`web/ui.css` and `web/ui.js` are the same files in all the map sites. After a change, copy both
files to the other repositories. MapLibre GL 4.7.1 is in `web/vendor/`, so the page doesn't depend on
a CDN. `web/og.jpg` is the preview image of shared links.

## Development

```sh
cd backend
go vet ./...
DATABASE_URL=postgresql://pcs:pcs@localhost:5432/pcs go test ./...   # without DATABASE_URL only the unit tests run
go build -o pcs ./cmd/pcs
./pcs import FRM_FARMA_5_20261215.json FRM_PFARMA_7_20261215.json     # load local copies (or the All The Places .geojson)
DATA_DIR=./data ./pcs serve                                          # API on :8000
```

## Licences and attribution

- Code: MIT (see `LICENSE`).
- Pharmacies: Ministero della Salute, [IODL 2.0](https://www.dati.gov.it/iodl/2.0/) (attribution required).
- OpenStreetMap data © OpenStreetMap contributors, [ODbL](https://www.openstreetmap.org/copyright).
  The comparison output and PBF snapshots contain OSM data, so they are ODbL too.
- Basemap: as in CSCS (MapTiler with a key, otherwise the OSM vector tiles and the CC0 "colorful" style in `web/basemap/`).
