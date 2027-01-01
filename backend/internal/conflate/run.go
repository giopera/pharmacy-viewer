package conflate

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/pharmacy-viewer/backend/internal/config"
	"github.com/giopera/pharmacy-viewer/backend/internal/db"
	"github.com/giopera/pharmacy-viewer/backend/internal/pyval"
)

type msalRow struct {
	kind     string
	hasGeom  bool
	approx   bool
	lon, lat float64
	from     string // FromMinistry or FromLombardia
	tags     Tags
}

// vague: the position cannot be used to measure distances on the ground.
func (r msalRow) vague() bool { return r.approx || !r.hasGeom }

type osmRow struct {
	version  *int32
	lon, lat float64
	tags     Tags
}

// haversine gives the distance in metres between two points.
func haversine(lon1, lat1, lon2, lat2 float64) float64 {
	const r = 6371008.8
	p1, p2 := lat1*math.Pi/180, lat2*math.Pi/180
	dp, dl := p2-p1, (lon2-lon1)*math.Pi/180
	a := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}

// pyFloat is written like Python's json.dumps writes a float (29.0, not 29),
// so the stored JSON stays identical to what the Python version wrote.
type pyFloat float64

func (f pyFloat) MarshalJSON() ([]byte, error) { return []byte(pyval.FormatFloat(float64(f))), nil }

// candJSON is one alternative OSM object, as stored in result.candidates.
type candJSON struct {
	OSMType   string  `json:"osm_type"`
	OSMID     int64   `json:"osm_id"`
	Lon       pyFloat `json:"lon"`
	Lat       pyFloat `json:"lat"`
	Name      any     `json:"name"`
	DistanceM pyFloat `json:"distance_m"`
	Score     pyFloat `json:"score"`
	Taken     *bool   `json:"taken,omitempty"`
}

type outRow struct {
	id, mtype   string
	tagStatus   *string
	ambiguous   bool
	kind        string
	approx      bool
	from        *string
	note        map[string]any
	lon, lat    float64
	msalRef     *string
	plon, plat  *float64
	ptags       Tags
	okey        *OSMKey
	version     *int32
	olon, olat  *float64
	otags       Tags
	dist, score *float64
	diff        Diff
	cands       []candJSON
}

// Stats is the summary stored in kv_state["conflation"].
type Stats map[string]any

func jsonOrNil(v any, isNil bool) any {
	if isNil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// Run rebuilds the result table in one transaction.
func Run(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool) (Stats, error) {
	t0 := time.Now()
	dirty, err := db.GetMap(ctx, pool, "conflation.dirty")
	if err != nil {
		return nil, err
	}
	osmState, err := db.GetMap(ctx, pool, "osm")
	if err != nil {
		return nil, err
	}
	osmTS := osmState["timestamp"] // OSM data this run reflects

	msal := map[string]msalRow{}
	rows, err := pool.Query(ctx, `SELECT ref, kind, geom IS NOT NULL, approx, COALESCE(ST_X(geom), 0), COALESCE(ST_Y(geom), 0), tags
		FROM msal_station ORDER BY ref`)
	if err != nil {
		return nil, err
	}
	var msalOrder []string
	for rows.Next() {
		var ref string
		var r msalRow
		var raw []byte
		if err := rows.Scan(&ref, &r.kind, &r.hasGeom, &r.approx, &r.lon, &r.lat, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if r.tags, err = pyval.DecodeTags(raw); err != nil {
			rows.Close()
			return nil, err
		}
		if r.tags == nil {
			r.tags = Tags{}
		}
		if r.hasGeom {
			r.from = FromMinistry
		}
		msal[ref] = r
		msalOrder = append(msalOrder, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var region []RegionShop
	if cfg.LombardiaURL != "" {
		rows, err = pool.Query(ctx, "SELECT code, vat, street, city, province, lon, lat FROM lombardia_station ORDER BY code")
		if err != nil {
			return nil, err
		}
		var s RegionShop
		if _, err := pgx.ForEachRow(rows, []any{&s.Code, &s.VAT, &s.Street, &s.City, &s.Province, &s.Lon, &s.Lat}, func() error {
			region = append(region, s)
			return nil
		}); err != nil {
			return nil, err
		}
	}
	joined := joinRegion(region, msal)
	before := place(msal, joined)

	osm := map[OSMKey]osmRow{}
	var osmOrder []OSMKey
	byRefOSM := map[string][]OSMKey{} // ref:msal on OSM -> objects
	byVATOSM := map[string][]OSMKey{} // ref:vatin on OSM -> objects
	rows, err = pool.Query(ctx, "SELECT osm_type::text, osm_id, version, ST_X(geom), ST_Y(geom), tags FROM osm_station ORDER BY osm_type, osm_id")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k OSMKey
		var r osmRow
		var raw []byte
		if err := rows.Scan(&k.Type, &k.ID, &r.version, &r.lon, &r.lat, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		if r.tags, err = pyval.DecodeTags(raw); err != nil {
			rows.Close()
			return nil, err
		}
		if r.tags == nil {
			r.tags = Tags{}
		}
		osm[k] = r
		osmOrder = append(osmOrder, k)
		for id := range RefIDs(r.tags) {
			byRefOSM[id] = append(byRefOSM[id], k)
		}
		for _, v := range splitValues(r.tags[VATKey]) {
			if v = VAT(v); v != "" {
				byVATOSM[v] = append(byVATOSM[v], k)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	vatCount := map[string]int{} // active shops per VAT number (chains have many)
	for _, m := range msal {
		vatCount[VAT(str(m.tags[VATKey]))]++
	}
	// The objects carrying the code of another active shop belong to it.
	owned := map[OSMKey]bool{}
	for k, o := range osm {
		for id := range RefIDs(o.tags) {
			if _, ok := msal[id]; ok {
				owned[k] = true
			}
		}
	}

	// Candidates: every OSM object within MatchRadiusM (ApproxRadiusM around
	// an approximate position), plus the objects carrying the shop's code or
	// VAT number at any distance.
	radii := Radii{Near: cfg.NearRadiusM, Match: cfg.MatchRadiusM, Approx: cfg.ApproxRadiusM, VAT: cfg.VATRadiusM}
	const deg = 1.6 / 111_320 // degrees per metre for the bbox prefilter, generous for longitude at 47°N
	var refs []string
	var lons, lats, within []float64
	var alts []bool
	ask := func(ref string, m msalRow, alt bool) {
		if m.hasGeom {
			refs, lons, lats, alts = append(refs, ref), append(lons, m.lon), append(lats, m.lat), append(alts, alt)
			if m.approx {
				within = append(within, cfg.ApproxRadiusM)
			} else {
				within = append(within, cfg.MatchRadiusM)
			}
		}
	}
	for _, ref := range msalOrder {
		ask(ref, msal[ref], false)
		ask(ref, before[ref], true)
	}
	rows, err = pool.Query(ctx, `
		WITH p AS MATERIALIZED (
			SELECT ref, alt, ST_SetSRID(ST_MakePoint(lon, lat), 4326) AS geom, radius
			FROM unnest($1::text[], $2::float8[], $3::float8[], $4::float8[], $5::boolean[]) AS u(ref, lon, lat, radius, alt))
		SELECT p.ref, p.alt, o.osm_type::text, o.osm_id, ST_Distance(p.geom::geography, o.geom::geography) AS d
		FROM p JOIN osm_station o ON o.geom && ST_Expand(p.geom, p.radius * $6::float8)
		WHERE ST_DWithin(p.geom::geography, o.geom::geography, p.radius)
		ORDER BY p.ref, p.alt, o.osm_type, o.osm_id`, refs, lons, lats, within, alts, deg) // ties are broken the same way every run
	if err != nil {
		return nil, err
	}
	byMSAL := map[string][]*Cand{}
	type pair struct {
		ref string
		osm OSMKey
		alt bool
	}
	have := map[pair]bool{}
	addCand := func(ref string, k OSMKey, d float64, alt bool) {
		key := pair{ref, k, alt}
		if have[key] {
			return
		}
		m, o := msal[ref], osm[k]
		if alt {
			m = before[ref]
		}
		c := &Cand{MSAL: ref, OSM: k, Dist: d, Sim: Similarity(m.tags, o.tags), Ref: RefIDs(o.tags)[ref],
			VAT: sameVAT(m.tags, o.tags), Approx: m.vague(), Pharmacy: IsPharmacy(o.tags), Alt: alt}
		if owned[k] && !c.Ref {
			return
		}
		kind, explicit := OSMKind(o.tags)
		c.KindOK = !explicit || kind == m.kind
		c.Score = ScorePair(*c, radii)
		byMSAL[ref] = append(byMSAL[ref], c)
		have[key] = true
	}
	for rows.Next() {
		var ref string
		var k OSMKey
		var d float64
		var alt bool
		if err := rows.Scan(&ref, &alt, &k.Type, &k.ID, &d); err != nil {
			rows.Close()
			return nil, err
		}
		addCand(ref, k, d, alt)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, ref := range msalOrder {
		m := msal[ref]
		vat := VAT(str(m.tags[VATKey]))
		keys := append([]OSMKey(nil), byRefOSM[ref]...)
		if vat != "" && (m.hasGeom || vatCount[vat] == 1 && len(byVATOSM[vat]) == 1) {
			keys = append(keys, byVATOSM[vat]...)
		}
		for _, k := range keys {
			d := -1.0
			if m.hasGeom {
				d = haversine(m.lon, m.lat, osm[k].lon, osm[k].lat)
			}
			addCand(ref, k, d, false)
		}
	}
	closed := map[string]*string{}
	rows, err = pool.Query(ctx, "SELECT ref, closed_on::text FROM msal_closed")
	if err != nil {
		return nil, err
	}
	var cref string
	var con *string
	if _, err := pgx.ForEachRow(rows, []any{&cref, &con}, func() error {
		closed[cref] = con
		return nil
	}); err != nil {
		return nil, err
	}
	var all []*Cand
	for _, ref := range msalOrder {
		all = append(all, byMSAL[ref]...)
	}

	// Greedy one-to-one assignment, best score first.
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Score != all[j].Score {
			return all[i].Score > all[j].Score
		}
		return all[i].Dist < all[j].Dist
	})
	usedMSAL := map[string]bool{}
	usedOSM := map[OSMKey]bool{}
	type matched struct {
		mtype  string
		c      *Cand
		others []*Cand
	}
	var matches []matched
	for _, c := range all {
		if usedMSAL[c.MSAL] || usedOSM[c.OSM] {
			continue
		}
		mtype := Classify(*c, radii)
		if mtype == "" {
			continue
		}
		var close []*Cand
		if mtype == "near" || mtype == "probable" {
			for _, o := range byMSAL[c.MSAL] {
				if o != c && o.OSM != c.OSM && !usedOSM[o.OSM] && math.Abs(o.Score-c.Score) < 0.02 && Classify(*o, radii) != "" {
					close = append(close, o)
				}
			}
		}
		if c.Alt { // OSM agrees with the Ministry, not with the region
			msal[c.MSAL] = before[c.MSAL]
		}
		usedMSAL[c.MSAL] = true
		usedOSM[c.OSM] = true
		matches = append(matches, matched{mtype, c, close})
	}

	cstate, err := db.GetMap(ctx, pool, "conflation")
	if err != nil {
		return nil, err
	}
	prevGen, _ := pyval.Float(cstate["generation"])
	gen := int(prevGen) + 1

	counts := map[string]int{}
	tagCounts := map[string]int{}
	kindCounts := map[string]int{}
	nAmbiguous, nApprox := 0, 0
	var out []outRow

	candOf := func(o *Cand, taken *bool) candJSON {
		r := osm[o.OSM]
		var br any
		if v, ok := r.tags["name"]; ok {
			br = v
		}
		return candJSON{OSMType: o.OSM.Type, OSMID: o.OSM.ID, Lon: pyFloat(r.lon), Lat: pyFloat(r.lat),
			Name: br, DistanceM: pyFloat(pyval.Round(o.Dist, 1)), Score: pyFloat(o.Score), Taken: taken}
	}
	add := func(r outRow) {
		if r.msalRef != nil {
			p := msal[*r.msalRef]
			r.kind, r.approx = p.kind, p.vague()
			if p.from != "" {
				r.from = &p.from
			}
			// An approximate position is not worth an arrow to the OSM object.
			if !r.approx || r.okey == nil {
				r.plon, r.plat = &p.lon, &p.lat
			}
		}
		if r.okey != nil {
			o := osm[*r.okey]
			r.version, r.olon, r.olat, r.otags = o.version, &o.lon, &o.lat, o.tags
			if r.msalRef == nil {
				r.kind, _ = OSMKind(o.tags)
			}
			if r.ptags != nil {
				st, diff := TagCheck(r.ptags, o.tags)
				r.tagStatus, r.diff = &st, diff
				tagCounts[st]++
			}
		}
		counts[r.mtype]++
		kindCounts[r.kind]++
		if r.approx {
			nApprox++
		}
		if r.ambiguous {
			nAmbiguous++
		}
		out = append(out, r)
	}
	ptr := func(f float64) *float64 { return &f }

	for _, m := range matches {
		c := m.c
		p := msal[c.MSAL]
		others := append([]*Cand(nil), m.others...)
		sort.SliceStable(others, func(i, j int) bool { return others[i].Score > others[j].Score })
		if len(others) > 5 {
			others = others[:5]
		}
		var cands []candJSON
		for _, o := range others {
			cands = append(cands, candOf(o, nil))
		}
		ref, key := c.MSAL, c.OSM
		lon, lat, dist := p.lon, p.lat, ptr(pyval.Round(c.Dist, 1))
		if p.vague() { // shown where OSM has it
			lon, lat, dist = osm[key].lon, osm[key].lat, nil
		}
		add(outRow{id: "msal:" + ref, mtype: m.mtype, lon: lon, lat: lat, msalRef: &ref, ptags: p.tags, okey: &key,
			dist: dist, score: ptr(c.Score), cands: cands, ambiguous: len(m.others) > 0})
	}
	unplaced := map[string]int{Farmacia: 0, Parafarmacia: 0}
	for _, ref := range msalOrder {
		if usedMSAL[ref] {
			continue
		}
		p := msal[ref]
		if !p.hasGeom {
			unplaced[p.kind]++ // nowhere to show it: listed by /v1/unplaced
			continue
		}
		// Nearest (unassigned or not) OSM objects as a hint for mappers.
		var near []*Cand
		for _, c := range byMSAL[ref] {
			if c.Dist <= cfg.MatchRadiusM && !c.Alt {
				near = append(near, c)
			}
		}
		sort.SliceStable(near, func(i, j int) bool { return near[i].Dist < near[j].Dist })
		if len(near) > 3 {
			near = near[:3]
		}
		var cands []candJSON
		for _, o := range near {
			taken := usedOSM[o.OSM]
			cands = append(cands, candOf(o, &taken))
		}
		ref := ref
		add(outRow{id: "msal:" + ref, mtype: "msal_only", lon: p.lon, lat: p.lat, msalRef: &ref, ptags: p.tags, cands: cands})
	}
	refOwner := map[string]OSMKey{}
	for _, m := range matches {
		if m.c.Ref {
			refOwner[m.c.MSAL] = m.c.OSM
		}
	}
	notes := map[string]int{}
	for _, k := range osmOrder {
		if usedOSM[k] {
			continue
		}
		o := osm[k]
		if !IsPharmacy(o.tags) {
			continue // a chemist's shop
		}
		k := k
		// Why it has no match, when its code tells.
		var note map[string]any
		for _, id := range sortedKeys(RefIDs(o.tags)) {
			if other, ok := refOwner[id]; ok {
				note = map[string]any{"why": "duplicate", "ref": id, "osm_type": other.Type, "osm_id": other.ID}
				break
			}
			if on, ok := closed[id]; ok {
				note = map[string]any{"why": "closed", "ref": id, "on": on}
			}
		}
		if note != nil {
			notes[note["why"].(string)]++
		}
		add(outRow{id: fmt.Sprintf("osm:%s%d", k.Type, k.ID), mtype: "osm_only", lon: o.lon, lat: o.lat, okey: &k, note: note})
	}

	stats := Stats{
		"generation": gen, "model": ModelVersion, "osm_timestamp": osmTS, "built_at": pyval.IsoNow(),
		"counts": counts, "tag_counts": tagCounts, "ambiguous": nAmbiguous,
		"kind_counts": kindCounts, "approx": nApprox, "unplaced": unplaced, "osm_only_notes": notes,
		"msal_total": len(msal), "osm_total": len(osm),
		"lombardia": map[string]int{"shops": len(region), "joined": len(joined), "positions": len(before)},
	}
	dirtyAt, _ := pyval.Float(dirty["at"])

	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE result_in (
			id text, match_type text, tag_status text, ambiguous boolean, kind text, approx boolean, note jsonb, lon float8, lat float8,
			msal_ref text, plon float8, plat float8, msal_tags jsonb, osm_type text, osm_id bigint, osm_version integer,
			olon float8, olat float8, osm_tags jsonb, distance_m real, score real, diff jsonb, candidates jsonb, position_source text
		) ON COMMIT DROP`); err != nil {
			return err
		}
		src := make([][]any, len(out))
		for i, r := range out {
			var ot *string
			var oid *int64
			if r.okey != nil {
				ot, oid = &r.okey.Type, &r.okey.ID
			}
			var dist, score *float32
			if r.dist != nil {
				d := float32(*r.dist)
				dist = &d
			}
			if r.score != nil {
				s := float32(*r.score)
				score = &s
			}
			src[i] = []any{r.id, r.mtype, r.tagStatus, r.ambiguous, r.kind, r.approx, jsonOrNil(r.note, r.note == nil), r.lon, r.lat, r.msalRef, r.plon, r.plat,
				jsonOrNil(r.ptags, r.ptags == nil), ot, oid, r.version, r.olon, r.olat,
				jsonOrNil(r.otags, r.otags == nil), dist, score,
				jsonOrNil(r.diff, r.diff == nil), jsonOrNil(r.cands, r.cands == nil), r.from}
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"result_in"}, []string{"id", "match_type", "tag_status", "ambiguous", "kind", "approx", "note",
			"lon", "lat", "msal_ref", "plon", "plat", "msal_tags", "osm_type", "osm_id", "osm_version", "olon", "olat",
			"osm_tags", "distance_m", "score", "diff", "candidates", "position_source"}, pgx.CopyFromRows(src)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM result"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO result (id, match_type, tag_status, ambiguous, kind, approx, note, geom, msal_ref, msal_geom,
				msal_tags, osm_type, osm_id, osm_version, osm_geom, osm_tags, distance_m, score, diff, candidates, position_source, generation)
			SELECT id, match_type, tag_status, ambiguous, kind, approx, note, ST_SetSRID(ST_MakePoint(lon, lat), 4326), msal_ref,
				CASE WHEN plon IS NOT NULL THEN ST_SetSRID(ST_MakePoint(plon, plat), 4326) END, msal_tags,
				osm_type, osm_id, osm_version,
				CASE WHEN olon IS NOT NULL THEN ST_SetSRID(ST_MakePoint(olon, olat), 4326) END, osm_tags,
				distance_m, score, diff, candidates, position_source, $1
			FROM result_in`, gen); err != nil {
			return err
		}
		stats["duration_s"] = pyval.Round(time.Since(t0).Seconds(), 1)
		if err := db.SetState(ctx, tx, "conflation", stats); err != nil {
			return err
		}
		// Only clear the flag if nothing changed since we read the inputs.
		_, err := tx.Exec(ctx, "DELETE FROM kv_state WHERE key = 'conflation.dirty' AND (value->>'at')::float8 <= $1", dirtyAt)
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("conflation done", "generation", gen, "counts", counts, "seconds", stats["duration_s"])
	return stats, nil
}
