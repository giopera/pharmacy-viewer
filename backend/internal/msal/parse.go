// Package msal reads the open data of the Ministero della Salute (MSAL) on
// the pharmacies ("Farmacie") and the parapharmacies ("Parafarmacie") open to
// the public, published under the IODL 2.0 licence.
//
// Both files list every authorization ever given, one row per validity
// period: the rows with data_fine_validita "-" are the active ones. The
// others tell which codes have been closed. Without the Ministry's site, the
// same active rows can be read from All The Places (see source.go).
package msal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"github.com/giopera/pharmacy-viewer/backend/internal/conflate"
)

// Kinds of shop.
const (
	Farmacia     = conflate.Farmacia
	Parafarmacia = conflate.Parafarmacia
)

// Station is one active pharmacy or parapharmacy, already turned into OSM tags.
type Station struct {
	Ref      string
	Kind     string
	Lon, Lat float64
	HasGeom  bool
	// Approx: the position is shared by shops with other addresses (the
	// centre of a town, where the Ministry's geocoding found nothing better).
	Approx bool
	Tags   map[string]any
}

// Closed is a code with no active row.
type Closed struct {
	Ref  string
	Kind string
	Name string
	On   string // YYYY-MM-DD, the latest end of validity
}

var spaces = regexp.MustCompile(`\s+`)

// clean trims a value, drops the "-" used for "no value" and repairs UTF-8
// text that was decoded as Latin-1 ("LocalitÃ  Padule").
func clean(s string) string {
	if strings.ContainsRune(s, 'Ã') || strings.ContainsRune(s, 'Â') {
		if b, err := charmap.Windows1252.NewEncoder().Bytes([]byte(s)); err == nil && utf8.Valid(b) {
			s = string(b)
		} else {
			s = strings.ReplaceAll(s, "Ã ", "à ") // its second byte, a no-break space, became a space
		}
	}
	s = strings.TrimSpace(spaces.ReplaceAllString(strings.ReplaceAll(s, "\u00a0", " "), " "))
	if s == "-" {
		return ""
	}
	return s
}

// Italy with a margin (Campione d'Italia, Lampedusa, Livigno).
func inItaly(lon, lat float64) bool { return lat > 35 && lat < 47.2 && lon > 6.5 && lon < 18.8 }

func parseCoord(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.ReplaceAll(clean(s), ",", "."), 64)
	return f, err == nil && f != 0
}

func (s *Station) setPosition(lon, lat float64) {
	if !inItaly(lon, lat) && inItaly(lat, lon) {
		lat, lon = lon, lat
	}
	if inItaly(lon, lat) {
		s.Lon, s.Lat, s.HasGeom = lon, lat, true
	}
}

// isoDate turns DD/MM/YYYY into YYYY-MM-DD ("" when it is not a date).
func isoDate(s string) string {
	for _, layout := range []string{"02/01/2006", "2006-01-02"} {
		if t, err := time.Parse(layout, clean(s)); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return ""
}

// small words kept lower case inside a title-cased place name.
var smallWords = map[string]bool{"di": true, "del": true, "della": true, "dei": true, "delle": true, "degli": true,
	"d": true, "e": true, "in": true, "sul": true, "sulla": true, "al": true, "alla": true, "da": true, "de": true,
	"nel": true, "nell": true, "nella": true, "dell": true, "sull": true, "dal": true, "con": true, "a": true, "ed": true,
	"la": true, "lo": true, "le": true, "il": true, "sopra": true, "sotto": true}

// TitleCase writes an all-caps name the way OSM does: "REGGIO NELL'EMILIA"
// becomes "Reggio nell'Emilia". Mixed-case text is kept.
func TitleCase(s string) string {
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	if s != strings.ToUpper(s) {
		return s
	}
	var b strings.Builder
	first, word := true, ""
	flush := func() {
		if word == "" {
			return
		}
		r := []rune(strings.ToLower(word))
		if first || !smallWords[string(r)] {
			r[0] = unicode.ToUpper(r[0])
		}
		b.WriteString(string(r))
		word, first = "", false
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word += string(r)
			continue
		}
		flush()
		b.WriteRune(r)
	}
	flush()
	return b.String()
}

// The address type is often written twice: "Via via Carlo Bernari", "Via VIALE EUROPA".
var doubleDUG = regexp.MustCompile(`(?i)^(?:via|viale|piazza|corso|largo|strada|vicolo|localit(?:à|a'?))\s+((?:via|viale|v\.le|piazza|p\.zza|piazzale|corso|c\.so|largo|strada|vicolo|contrada|localit(?:à|a')|frazione)\s)`)

func address(s string) string { return doubleDUG.ReplaceAllString(clean(s), "$1") }

// record is one row, with the fields both files have in common.
type record struct {
	kind, ref, name, street, city, province, region, postcode, hamlet, vat, start, tipo string
	lon, lat                                                                            float64
	hasGeom                                                                             bool
}

func (r record) station() Station {
	s := Station{Ref: r.ref, Kind: r.kind, Tags: map[string]any{
		"amenity": "pharmacy", "healthcare": "pharmacy", "dispensing": "yes", conflate.RefKey: r.ref}}
	if r.kind == Parafarmacia {
		s.Tags["dispensing"] = "no"
	}
	if r.hasGeom {
		s.setPosition(r.lon, r.lat)
	}
	if v := conflate.VAT(r.vat); v != "" {
		s.Tags[conflate.VATKey] = "IT" + v
	}
	for k, v := range map[string]string{"name": r.name, "addr:street_address": r.street, "addr:city": TitleCase(r.city),
		"addr:postcode": r.postcode, "addr:province": strings.ToUpper(r.province), "@regione": TitleCase(r.region),
		"@frazione": TitleCase(r.hamlet), "@tipologia": r.tipo, "@inizio_validita": r.start} {
		if v != "" {
			s.Tags[k] = v
		}
	}
	return s
}

// field returns the first of the named fields a row has.
func field(row map[string]any, names ...string) string {
	for _, n := range names {
		switch v := row[n].(type) {
		case string:
			return clean(v)
		case json.Number:
			return v.String()
		}
	}
	return ""
}

// ParseMinistry reads one of the Ministry's JSON files. extraction is not in
// the file: it comes from its name.
func ParseMinistry(data []byte, kind string) (active []Station, closed []Closed, err error) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	if !utf8.Valid(data) {
		if data, err = charmap.Windows1252.NewDecoder().Bytes(data); err != nil {
			return nil, nil, err
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var rows []map[string]any
	if err := dec.Decode(&rows); err != nil {
		return nil, nil, err
	}
	latest := map[string]record{}
	ended := map[string]Closed{}
	var order, closedOrder []string
	for _, row := range rows {
		r := record{kind: kind,
			ref:      field(row, "cod_farmacia", "codice_identificativo_sito"),
			name:     field(row, "descrizione_farmacia", "sito_logistico"),
			street:   address(field(row, "indirizzo")),
			city:     field(row, "comune", "descrizione_comune"),
			province: field(row, "sigla_provincia", "sigla_provinciale"),
			region:   field(row, "regione", "descrizione_regione"),
			postcode: field(row, "cap"),
			hamlet:   field(row, "frazione"),
			vat:      field(row, "p_iva", "partita_iva"),
			start:    isoDate(field(row, "data_inizio_validita")),
			tipo:     field(row, "descrizione_tipologia"),
		}
		if r.ref == "" {
			continue
		}
		if end := field(row, "data_fine_validita"); end != "" {
			c, seen := ended[r.ref]
			if !seen {
				closedOrder = append(closedOrder, r.ref)
			}
			if on := isoDate(end); !seen || on > c.On {
				ended[r.ref] = Closed{Ref: r.ref, Kind: kind, Name: r.name, On: on}
			}
			continue
		}
		lat, ok1 := parseCoord(field(row, "latitudine"))
		lon, ok2 := parseCoord(field(row, "longitudine"))
		r.lon, r.lat, r.hasGeom = lon, lat, ok1 && ok2
		// More than one active row: the most recent one.
		if old, ok := latest[r.ref]; !ok {
			order = append(order, r.ref)
		} else if old.start > r.start {
			continue
		}
		latest[r.ref] = r
	}
	for _, ref := range order {
		active = append(active, latest[ref].station())
	}
	for _, ref := range closedOrder {
		if _, ok := latest[ref]; !ok {
			closed = append(closed, ended[ref])
		}
	}
	if len(active) == 0 {
		return nil, nil, fmt.Errorf("no active row in %d rows: did the format change?", len(rows))
	}
	return active, closed, nil
}

// ParseATP reads the output of an All The Places spider (GeoJSON, active rows only).
func ParseATP(data []byte, kind string) (collected string, active []Station, err error) {
	var fc struct {
		Attributes map[string]any `json:"dataset_attributes"`
		Features   []struct {
			Properties map[string]any `json:"properties"`
			Geometry   *struct {
				Coordinates []float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	if err := json.Unmarshal(data, &fc); err != nil {
		return "", nil, err
	}
	collected, _ = fc.Attributes["spider:collection_time"].(string)
	collected, _, _ = strings.Cut(collected, "T")
	seen := map[string]bool{}
	for _, f := range fc.Features {
		p := f.Properties
		r := record{kind: kind, ref: field(p, "ref:msal", "ref"), name: field(p, "name"),
			street: address(field(p, "addr:street_address")), city: field(p, "addr:city"), region: field(p, "addr:state"),
			postcode: field(p, "addr:postcode"), hamlet: field(p, "addr:suburb"), vat: field(p, conflate.VATKey),
			start: isoDate(field(p, "start_date"))}
		if field(p, "pharmacy") == "dispensario" {
			r.tipo = "Dispensario"
			if field(p, "seasonal") == "yes" {
				r.tipo = "Dispensario stagionale"
			}
		}
		if r.ref == "" || seen[r.ref] {
			continue
		}
		seen[r.ref] = true
		if f.Geometry != nil && len(f.Geometry.Coordinates) == 2 {
			r.lon, r.lat, r.hasGeom = f.Geometry.Coordinates[0], f.Geometry.Coordinates[1], true
		}
		active = append(active, r.station())
	}
	if len(active) == 0 {
		return "", nil, fmt.Errorf("no feature in the All The Places file")
	}
	return collected, active, nil
}

// MarkApprox flags the positions shared by shops with different addresses.
func MarkApprox(stations []Station) int {
	key := func(s Station) [2]int64 {
		return [2]int64{int64(math.Round(s.Lon * 1e5)), int64(math.Round(s.Lat * 1e5))}
	}
	addrs := map[[2]int64]map[string]bool{}
	for _, s := range stations {
		if s.HasGeom {
			k := key(s)
			if addrs[k] == nil {
				addrs[k] = map[string]bool{}
			}
			street, _ := s.Tags["addr:street_address"].(string)
			addrs[k][conflate.AddressKey(street)] = true
		}
	}
	n := 0
	for i := range stations {
		if stations[i].HasGeom && len(addrs[key(stations[i])]) > 1 {
			stations[i].Approx = true
			n++
		}
	}
	return n
}
