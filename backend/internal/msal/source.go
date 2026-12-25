package msal

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/giopera/pharmacy-viewer/backend/internal/config"
	"github.com/giopera/pharmacy-viewer/backend/internal/netx"
)

// Data is one import: both lists, from one source.
type Data struct {
	Source     string // "ministero" or "alltheplaces"
	Extraction map[string]string
	Stations   []Station
	// Closed codes, known only from the Ministry's own files (HasClosed).
	Closed    []Closed
	HasClosed bool
}

func fetch(ctx context.Context, c *http.Client, u string) ([]byte, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 10 * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.Do(req)
		if err != nil {
			last = err
			continue
		}
		if err := netx.Check(resp); err != nil {
			last = err
			continue
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			last = err
			continue
		}
		return b, nil
	}
	return nil, fmt.Errorf("%s: %w", u, last)
}

var (
	hrefRe = regexp.MustCompile(`href\s*=\s*["']([^"']+)["']`)
	dateRe = regexp.MustCompile(`_(\d{4})(\d{2})(\d{2})\.json`)
)

// findJSON finds the link to the JSON file in a dataset page. The file name
// has the day of the extraction (FRM_FARMA_5_20261215.json).
func findJSON(page []byte, base, prefix string) (link, extraction string, err error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", "", err
	}
	for _, m := range hrefRe.FindAllSubmatch(page, -1) {
		h := html.UnescapeString(string(m[1]))
		if !strings.Contains(h, "/"+prefix) || !strings.Contains(h, ".json") {
			continue
		}
		u, err := b.Parse(h)
		if err != nil {
			continue
		}
		if d := dateRe.FindStringSubmatch(h); d != nil {
			extraction = d[1] + "-" + d[2] + "-" + d[3]
		}
		return u.String(), extraction, nil
	}
	return "", "", fmt.Errorf("no link to %s*.json in %s", prefix, base)
}

type dataset struct{ kind, page, prefix, spider string }

func datasets(cfg *config.Config) []dataset {
	return []dataset{
		{Farmacia, cfg.FarmaciePage, "FRM_FARMA_", "gov_salute_farmacie_it"},
		{Parafarmacia, cfg.ParafarmaciePage, "FRM_PFARMA_", "gov_salute_parafarmacie_it"},
	}
}

// fetchMinistry reads the Ministry's files. It returns nil when the files are
// the ones already imported (known: extraction by kind).
func fetchMinistry(ctx context.Context, cfg *config.Config, known map[string]any) (*Data, error) {
	c := netx.RSAClient(cfg.UserAgent, 5*time.Minute)
	d := &Data{Source: "ministero", Extraction: map[string]string{}, HasClosed: true}
	links := map[string]string{}
	fresh := false
	for _, s := range datasets(cfg) {
		page, err := fetch(ctx, c, s.page)
		if err != nil {
			return nil, err
		}
		link, day, err := findJSON(page, s.page, s.prefix)
		if err != nil {
			return nil, err
		}
		links[s.kind], d.Extraction[s.kind] = link, day
		fresh = fresh || day == "" || known[s.kind] != day
	}
	if !fresh {
		return nil, nil
	}
	for _, s := range datasets(cfg) {
		b, err := fetch(ctx, c, links[s.kind])
		if err != nil {
			return nil, err
		}
		active, closed, err := ParseMinistry(b, s.kind)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.kind, err)
		}
		d.Stations = append(d.Stations, active...)
		d.Closed = append(d.Closed, closed...)
	}
	return d, nil
}

// fetchATP reads the same data as collected every week by All The Places.
func fetchATP(ctx context.Context, cfg *config.Config) (*Data, error) {
	c := netx.Client(cfg.UserAgent, 5*time.Minute)
	b, err := fetch(ctx, c, cfg.ATPLatestURL)
	if err != nil {
		return nil, err
	}
	var run struct {
		OutputURL string `json:"output_url"`
	}
	if err := json.Unmarshal(b, &run); err != nil || !strings.HasSuffix(run.OutputURL, "/output.zip") {
		return nil, fmt.Errorf("%s: no output_url (%v)", cfg.ATPLatestURL, err)
	}
	d := &Data{Source: "alltheplaces", Extraction: map[string]string{}}
	for _, s := range datasets(cfg) {
		b, err := fetch(ctx, c, strings.TrimSuffix(run.OutputURL, ".zip")+"/"+s.spider+".geojson")
		if err != nil {
			return nil, err
		}
		day, active, err := ParseATP(b, s.kind)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.spider, err)
		}
		d.Extraction[s.kind] = day
		d.Stations = append(d.Stations, active...)
	}
	return d, nil
}

// ReadFiles reads local copies of the two lists, in either format.
func ReadFiles(farmacie, parafarmacie string) (*Data, error) {
	d := &Data{Source: "ministero", Extraction: map[string]string{}, HasClosed: true}
	for _, f := range []struct{ kind, path string }{{Farmacia, farmacie}, {Parafarmacia, parafarmacie}} {
		b, err := os.ReadFile(f.path)
		if err != nil {
			return nil, err
		}
		var active []Station
		var closed []Closed
		if strings.HasSuffix(f.path, ".geojson") {
			d.Source, d.HasClosed = "alltheplaces", false
			d.Extraction[f.kind], active, err = ParseATP(b, f.kind)
		} else {
			if m := dateRe.FindStringSubmatch(f.path); m != nil {
				d.Extraction[f.kind] = m[1] + "-" + m[2] + "-" + m[3]
			}
			active, closed, err = ParseMinistry(b, f.kind)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.path, err)
		}
		d.Stations = append(d.Stations, active...)
		d.Closed = append(d.Closed, closed...)
	}
	return d, nil
}
