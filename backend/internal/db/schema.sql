-- PCS schema. Idempotent: safe to run at every start. With the OSM updater's
-- database the tables go to the schema named like the login role (`pcs`).

-- Small key/value store for pipeline checkpoints. Updated in the same
-- transaction as the data it describes, so a crash never desynchronises them.
CREATE TABLE IF NOT EXISTS kv_state (
    key        text PRIMARY KEY,
    value      jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- One row per active pharmacy or parapharmacy, ref = ref:msal (the codes of
-- the parapharmacies have six digits and start with 0, so the two lists never
-- share one). geom is NULL without valid coordinates; approx marks a position
-- shared by shops with other addresses (the centre of a town).
CREATE TABLE IF NOT EXISTS msal_station (
    ref        text PRIMARY KEY,
    kind       text NOT NULL, -- farmacia or parafarmacia
    geom       geometry(Point, 4326),
    approx     boolean NOT NULL DEFAULT false,
    tags       jsonb NOT NULL,
    extraction text NOT NULL,
    first_seen timestamptz NOT NULL DEFAULT now(),
    last_seen  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS msal_station_geom_idx ON msal_station USING gist (geom);

-- Codes the Ministry has closed (no active row left).
CREATE TABLE IF NOT EXISTS msal_closed (
    ref       text PRIMARY KEY,
    kind      text NOT NULL,
    name      text NOT NULL,
    closed_on date
);

-- Regione Lombardia's own list, used for its positions. Its codes are not the
-- Ministry's: the comparison joins the two lists by VAT number and address.
CREATE TABLE IF NOT EXISTS lombardia_station (
    code     text PRIMARY KEY,
    vat      text NOT NULL,
    street   text NOT NULL,
    city     text NOT NULL,
    province text NOT NULL,
    lon      float8 NOT NULL,
    lat      float8 NOT NULL
);

-- OSM pharmacies: the view osm_station over the OSM updater's feed
-- (osm_feeds.<name>) is created by osmfeed.EnsureView once the feed exists.

-- Conflation output. Rebuilt atomically (DELETE + INSERT in one transaction),
-- so readers always see one complete generation.
CREATE TABLE IF NOT EXISTS result (
    id          text PRIMARY KEY,
    match_type  text NOT NULL,
    tag_status  text,
    ambiguous   boolean NOT NULL DEFAULT false,
    kind        text NOT NULL,                  -- farmacia or parafarmacia
    approx      boolean NOT NULL DEFAULT false, -- the Ministry has no exact position
    note        jsonb,                          -- osm_only: why (closed code, code used twice)
    geom        geometry(Point, 4326) NOT NULL,
    msal_ref   text,
    msal_geom  geometry(Point, 4326),
    msal_tags  jsonb,
    osm_type    char(1),
    osm_id      bigint,
    osm_version integer,
    osm_geom    geometry(Point, 4326),
    osm_tags    jsonb,
    distance_m  real,
    score       real,
    diff        jsonb,
    candidates  jsonb,
    generation  integer NOT NULL
);
-- Where the official position comes from: ministero or lombardia.
ALTER TABLE result ADD COLUMN IF NOT EXISTS position_source text;
CREATE INDEX IF NOT EXISTS result_geom_idx ON result USING gist (geom);
CREATE INDEX IF NOT EXISTS result_type_idx ON result (match_type);
CREATE INDEX IF NOT EXISTS result_tag_idx ON result (tag_status);
CREATE INDEX IF NOT EXISTS result_ref_idx ON result (msal_ref);

-- Names of the OSM streets near each pharmacy (from the OSM updater's
-- POST /v1/nearby), to complete street names that lack their DUG.
-- candidates: [{"name": "Via Roma", "d": 12.5}, ...], nearest first.
CREATE TABLE IF NOT EXISTS street_lookup (
    ref               text PRIMARY KEY,
    geom              geometry(Point, 4326) NOT NULL,
    candidates        jsonb NOT NULL,
    extract_timestamp timestamptz,
    checked_at        timestamptz NOT NULL DEFAULT now()
);
