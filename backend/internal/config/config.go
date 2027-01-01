// Package config reads the runtime configuration from environment variables.
package config

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	DatabaseURL string
	DataDir     string

	// Open data of the Ministero della Salute (MSAL): the pages of the two
	// datasets, where the link to the latest JSON file is looked up.
	FarmaciePage      string
	ParafarmaciePage  string
	MSALCheckInterval int
	// Refuse a new list smaller than this share of the previous one.
	MSALMinRatio float64
	// All The Places collects the same lists every week: used when the
	// Ministry's site fails and the data is older than FallbackDays.
	ATPLatestURL string
	FallbackDays int

	// Regione Lombardia's list, used for its positions. Empty URL: not used.
	LombardiaURL           string
	LombardiaCheckInterval int

	// OpenStreetMap data comes from the OSM updater (github.com/giopera/osm-updater).
	UpdaterURL           string
	UpdaterToken         string
	OSMFeedName          string
	FeedRegisterInterval int
	// Street names: DUG completed from the OSM streets near each station
	// (the updater's POST /v1/nearby). StreetLookup=false turns it off.
	StreetLookup        bool
	StreetRadiusM       float64
	StreetRefreshDays   int
	StreetCheckInterval int

	// Conflation
	MatchRadiusM        float64
	NearRadiusM         float64
	ApproxRadiusM       float64
	VATRadiusM          float64
	ConflateMinInterval int
	ExportsKeep         int

	// API
	CORSOrigins    string
	APIMaxFeatures int
	ListenAddr     string

	UserAgent string
}

func env(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return def
}

func envInt(name string, def int) int {
	if v, ok := os.LookupEnv(name); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			panic("invalid " + name + ": " + v)
		}
		return n
	}
	return def
}

func envFloat(name string, def float64) float64 {
	if v, ok := os.LookupEnv(name); ok {
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			panic("invalid " + name + ": " + v)
		}
		return f
	}
	return def
}

func Load() *Config {
	return &Config{
		DatabaseURL: env("DATABASE_URL", "postgresql://pcs:pcs@localhost:5432/pcs"),
		DataDir:     env("DATA_DIR", "/data"),

		FarmaciePage:      env("MSAL_FARMACIE_PAGE", "https://www.dati.salute.gov.it/it/dataset/farmacie/"),
		ParafarmaciePage:  env("MSAL_PARAFARMACIE_PAGE", "https://www.dati.salute.gov.it/it/dataset/parafarmacie/"),
		MSALCheckInterval: envInt("MSAL_CHECK_INTERVAL", 21600),
		MSALMinRatio:      envFloat("MSAL_MIN_RATIO", 0.8),
		ATPLatestURL:      env("ATP_LATEST_URL", "https://data.alltheplaces.xyz/runs/latest.json"),
		FallbackDays:      envInt("MSAL_FALLBACK_DAYS", 10),

		LombardiaURL:           env("LOMBARDIA_URL", "https://www.dati.lombardia.it/resource/f77v-rpny.json"),
		LombardiaCheckInterval: envInt("LOMBARDIA_CHECK_INTERVAL", 86400),

		UpdaterURL:           env("UPDATER_URL", "http://osm-updater:8000"),
		UpdaterToken:         env("UPDATER_TOKEN", ""),
		OSMFeedName:          env("OSM_FEED_NAME", "pcs_pharmacies"),
		FeedRegisterInterval: envInt("FEED_REGISTER_INTERVAL", 3600),
		StreetLookup:         env("STREET_LOOKUP", "true") == "true",
		StreetRadiusM:        envFloat("STREET_RADIUS_M", 150),
		StreetRefreshDays:    envInt("STREET_REFRESH_DAYS", 30),
		StreetCheckInterval:  envInt("STREET_CHECK_INTERVAL", 3600),

		MatchRadiusM:        envFloat("MATCH_RADIUS_M", 500),
		NearRadiusM:         envFloat("NEAR_RADIUS_M", 75),
		ApproxRadiusM:       envFloat("APPROX_RADIUS_M", 3000),
		VATRadiusM:          envFloat("VAT_RADIUS_M", 1000),
		ConflateMinInterval: envInt("CONFLATE_MIN_INTERVAL", 180),
		ExportsKeep:         envInt("EXPORTS_KEEP", 14),

		CORSOrigins:    env("CORS_ORIGINS", "https://pharmacies.giope.re,https://giopera.github.io,http://localhost:5173,http://localhost:8000"),
		APIMaxFeatures: envInt("API_MAX_FEATURES", 4000),
		ListenAddr:     env("LISTEN_ADDR", ":8000"),

		UserAgent: env("USER_AGENT", "pharmacy-viewer/0.1 (+https://github.com/giopera/pharmacy-viewer)"),
	}
}
