package msal

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/pharmacy-viewer/backend/internal/config"
	"github.com/giopera/pharmacy-viewer/backend/internal/db"
	"github.com/giopera/pharmacy-viewer/backend/internal/pyval"
	"github.com/giopera/pharmacy-viewer/backend/internal/street"
)

// Run imports the Ministry's lists when they are new (or force). When the
// Ministry's site fails it uses All The Places, but only if the data in the
// database is missing or older than FallbackDays. It returns true when
// something was imported.
func Run(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, force bool) (bool, error) {
	state, err := db.GetMap(ctx, pool, "msal")
	if err != nil {
		return false, err
	}
	known := map[string]any{}
	if m, ok := state["extraction"].(map[string]any); ok && !force && state["source"] == "ministero" {
		known = m
	}
	d, err := fetchMinistry(ctx, cfg, known)
	if err != nil {
		if s, _ := state["imported_at"].(string); s != "" && !force {
			if t, perr := pyval.ParseIso(s); perr == nil && time.Since(t) < time.Duration(cfg.FallbackDays)*24*time.Hour {
				return false, err
			}
		}
		slog.Warn("Ministry data not available, using All The Places", "err", err)
		atp, aerr := fetchATP(ctx, cfg)
		if aerr != nil {
			return false, fmt.Errorf("%w; All The Places: %v", err, aerr)
		}
		if ok, serr := Store(ctx, cfg, pool, atp, force); serr != nil || !ok {
			return ok, serr
		}
		return true, db.SetState(ctx, pool, "msal.warning", map[string]any{
			"message": "Ministry's site not available, data from All The Places", "error": err.Error(), "at": pyval.IsoNow(),
		})
	}
	if d == nil {
		return false, nil // nothing new
	}
	return Store(ctx, cfg, pool, d, force)
}

// Store replaces the list. A list much smaller than the previous one is
// treated as a broken extraction and kept out (unless force).
func Store(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, d *Data, force bool) (bool, error) {
	state, err := db.GetMap(ctx, pool, "msal")
	if err != nil {
		return false, err
	}
	counts := map[string]int{Farmacia: 0, Parafarmacia: 0}
	for _, s := range d.Stations {
		counts[s.Kind]++
	}
	prev, _ := state["counts"].(map[string]any)
	for kind, n := range counts {
		old, _ := pyval.Float(prev[kind])
		if n == 0 && !force {
			return false, fmt.Errorf("the Ministry's list has no %s", kind)
		}
		if float64(n) < old*cfg.MSALMinRatio && !force {
			slog.Warn("Ministry list looks incomplete; keeping old data", "kind", kind, "count", n, "previous", old)
			err := db.SetState(ctx, pool, "msal.warning", map[string]any{
				"extraction": d.Extraction, "kind": kind, "count": n, "previous": int(old),
				"message": "new list of the Ministry looks incomplete, previous one kept", "at": pyval.IsoNow(),
			})
			return false, err
		}
	}

	near, err := street.Cached(ctx, pool)
	if err != nil {
		return false, err
	}
	approx := MarkApprox(d.Stations)
	seen := map[string]bool{}
	src := make([][]any, 0, len(d.Stations))
	noGeom := 0
	for _, s := range d.Stations {
		if seen[s.Ref] {
			continue
		}
		seen[s.Ref] = true
		var cands []street.Candidate
		if !s.Approx {
			cands = near[s.Ref]
		}
		street.Apply(s.Tags, cands)
		b, err := json.Marshal(s.Tags)
		if err != nil {
			return false, err
		}
		var lon, lat *float64
		if s.HasGeom {
			lon, lat = &s.Lon, &s.Lat
		} else {
			noGeom++
		}
		src = append(src, []any{s.Ref, s.Kind, lon, lat, s.Approx, string(b), d.Extraction[s.Kind]})
	}
	csrc := make([][]any, 0, len(d.Closed))
	for _, c := range d.Closed {
		if seen[c.Ref] {
			continue
		}
		seen[c.Ref] = true
		var on *string
		if c.On != "" {
			on = &c.On
		}
		csrc = append(csrc, []any{c.Ref, c.Kind, c.Name, on})
	}

	var removed int64
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE station_in (ref text PRIMARY KEY, kind text, lon float8, lat float8,
			approx boolean, tags jsonb, extraction text) ON COMMIT DROP`); err != nil {
			return err
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"station_in"}, []string{"ref", "kind", "lon", "lat", "approx", "tags", "extraction"},
			pgx.CopyFromRows(src)); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "DELETE FROM msal_station p WHERE NOT EXISTS (SELECT 1 FROM station_in i WHERE i.ref = p.ref)")
		if err != nil {
			return err
		}
		removed = tag.RowsAffected()
		if _, err := tx.Exec(ctx, `
			INSERT INTO msal_station (ref, kind, geom, approx, tags, extraction, first_seen, last_seen)
			SELECT ref, kind, CASE WHEN lon IS NOT NULL THEN ST_SetSRID(ST_MakePoint(lon, lat), 4326) END, approx, tags,
				extraction, now(), now()
			FROM station_in
			ON CONFLICT (ref) DO UPDATE SET kind = EXCLUDED.kind, geom = EXCLUDED.geom, approx = EXCLUDED.approx,
				tags = EXCLUDED.tags, extraction = EXCLUDED.extraction, last_seen = now()`); err != nil {
			return err
		}
		if d.HasClosed {
			if _, err := tx.Exec(ctx, "DELETE FROM msal_closed"); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "CREATE TEMP TABLE closed_in (ref text, kind text, name text, closed_on text) ON COMMIT DROP"); err != nil {
				return err
			}
			if _, err := tx.CopyFrom(ctx, pgx.Identifier{"closed_in"}, []string{"ref", "kind", "name", "closed_on"}, pgx.CopyFromRows(csrc)); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO msal_closed SELECT ref, kind, name, closed_on::date FROM closed_in"); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, "DELETE FROM msal_closed c USING station_in i WHERE i.ref = c.ref"); err != nil {
			return err
		}
		st := map[string]any{
			"source": d.Source, "extraction": d.Extraction, "stations": len(src), "counts": counts, "removed": removed,
			"no_position": noGeom, "approx_position": approx, "closed": len(csrc), "imported_at": pyval.IsoNow(),
		}
		if err := db.SetState(ctx, tx, "msal", st); err != nil {
			return err
		}
		if err := db.DeleteState(ctx, tx, "msal.warning"); err != nil {
			return err
		}
		return db.MarkDirty(ctx, tx, "msal")
	})
	if err != nil {
		return false, err
	}
	slog.Info("imported the Ministry's lists", "source", d.Source, "extraction", d.Extraction, "counts", counts,
		"without_position", noGeom, "approximate_position", approx, "closed", len(csrc), "removed", removed)
	return true, nil
}
