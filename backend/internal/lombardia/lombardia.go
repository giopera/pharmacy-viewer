// Package lombardia reads Regione Lombardia's own list of pharmacies ("Elenco
// Completo Farmacie", by ARIA, refreshed every month, CC BY 4.0). Only its
// positions are used: they are much closer to the real ones than the
// Ministry's. The comparison joins them to the Ministry's shops (conflate).
package lombardia

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/pharmacy-viewer/backend/internal/config"
	"github.com/giopera/pharmacy-viewer/backend/internal/conflate"
	"github.com/giopera/pharmacy-viewer/backend/internal/db"
	"github.com/giopera/pharmacy-viewer/backend/internal/netx"
	"github.com/giopera/pharmacy-viewer/backend/internal/pyval"
)

const maxRows = 50000

type row struct {
	Code     string `json:"codice_farmacia"`
	VAT      string `json:"partita_iva"`
	Street   string `json:"indirizzo"`
	City     string `json:"comune"`
	Province string `json:"provincia"`
	Lat      string `json:"latitudine"`
	Lon      string `json:"longitudine"`
}

// Parse reads the JSON rows, dropping those without a position in or near Lombardy.
func Parse(data []byte) ([]conflate.RegionShop, error) {
	var rows []row
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, err
	}
	if len(rows) >= maxRows {
		return nil, fmt.Errorf("%d rows: the list does not fit one request", len(rows))
	}
	seen := map[string]bool{}
	var out []conflate.RegionShop
	for _, r := range rows {
		lon, err1 := strconv.ParseFloat(strings.TrimSpace(r.Lon), 64)
		lat, err2 := strconv.ParseFloat(strings.TrimSpace(r.Lat), 64)
		if err1 != nil || err2 != nil || lon < 8 || lon > 12 || lat < 44 || lat > 47 || r.Code == "" || seen[r.Code] {
			continue
		}
		seen[r.Code] = true
		out = append(out, conflate.RegionShop{Code: r.Code, VAT: r.VAT, Street: r.Street, City: r.City, Province: r.Province, Lon: lon, Lat: lat})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no usable row in %d rows: did the format change?", len(rows))
	}
	return out, nil
}

// Run imports the list when it changed (or force).
func Run(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, force bool) (bool, error) {
	state, err := db.GetMap(ctx, pool, "lombardia")
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s?$limit=%d&$order=codice_farmacia", cfg.LombardiaURL, maxRows), nil)
	if err != nil {
		return false, err
	}
	resp, err := netx.Client(cfg.UserAgent, 2*time.Minute).Do(req)
	if err != nil {
		return false, err
	}
	if err := netx.Check(resp); err != nil {
		return false, err
	}
	defer resp.Body.Close()
	modified := resp.Header.Get("Last-Modified")
	if old, _ := state["last_modified"].(string); modified != "" && modified == old && !force {
		return false, nil
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, err
	}
	shops, err := Parse(data)
	if err != nil {
		return false, err
	}
	if prev, _ := pyval.Float(state["shops"]); float64(len(shops)) < prev*cfg.MSALMinRatio && !force {
		return false, fmt.Errorf("the list looks incomplete (%d pharmacies, %d before): previous one kept", len(shops), int(prev))
	}
	updated := ""
	if t, err := http.ParseTime(modified); err == nil {
		updated = t.UTC().Format("2006-01-02")
	}
	return true, store(ctx, pool, shops, map[string]any{
		"shops": len(shops), "last_modified": modified, "updated": updated, "imported_at": pyval.IsoNow(),
	})
}

func store(ctx context.Context, pool *pgxpool.Pool, shops []conflate.RegionShop, state map[string]any) error {
	src := make([][]any, len(shops))
	for i, s := range shops {
		src[i] = []any{s.Code, s.VAT, s.Street, s.City, s.Province, s.Lon, s.Lat}
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM lombardia_station"); err != nil {
			return err
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"lombardia_station"},
			[]string{"code", "vat", "street", "city", "province", "lon", "lat"}, pgx.CopyFromRows(src)); err != nil {
			return err
		}
		if err := db.SetState(ctx, tx, "lombardia", state); err != nil {
			return err
		}
		return db.MarkDirty(ctx, tx, "lombardia")
	})
	if err == nil {
		slog.Info("imported Lombardy's list", "pharmacies", len(shops), "updated", state["updated"])
	}
	return err
}
