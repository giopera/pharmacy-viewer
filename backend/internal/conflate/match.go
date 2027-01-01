// Package conflate matches the pharmacies and parapharmacies of the Ministero
// della Salute to the pharmacies on OSM.
//
// Every result has independent classifications plus flags.
//
// Match type (how the Ministry's shop was found on OSM):
//
//	ref        the OSM object carries its ref:msal, at any distance.
//	vat        the OSM object carries its VAT number (ref:vatin), within
//	           VAT_RADIUS_M (1 km; farther when the position is approximate).
//	near       an OSM pharmacy within NEAR_RADIUS_M (75 m).
//	probable   up to MATCH_RADIUS_M (500 m) with a similar name or the same
//	           address, or up to twice NEAR_RADIUS_M when OSM has no name to
//	           compare (two pharmacies are at least 200 m apart by law);
//	           within APPROX_RADIUS_M with a similar name or the same address
//	           when the Ministry's position is only the centre of the town.
//	msal_only  no suitable OSM object.
//	osm_only   OSM pharmacy with no active code of the Ministry assigned.
//
// Tag status (matched shops only):
//
//	ok         every Ministry tag is on OSM with the same (or an equivalent) value.
//	missing    no conflicts, but some Ministry tags are absent on OSM.
//	conflict   at least one tag is present on both sides with different values.
//
// Kind: farmacia or parafarmacia. ambiguous: another OSM object is an almost
// equally good candidate. approx: there is no exact official position. The
// positions are the Ministry's, or Regione Lombardia's where it has the shop
// (region.go).
package conflate

import (
	"math"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/giopera/pharmacy-viewer/backend/internal/pyval"
)

// Tags is a tag dictionary (values are usually strings).
type Tags = pyval.Tags

const (
	// RefKey holds the Ministry's code on OSM, VATKey the VAT number.
	RefKey = "ref:msal"
	VATKey = "ref:vatin"

	Farmacia     = "farmacia"
	Parafarmacia = "parafarmacia"
)

// ModelVersion: bump when the meaning of the result table changes; the worker
// then rebuilds the comparison on start-up instead of waiting for new data.
const ModelVersion = 2

func splitValues(v any) []string {
	var out []string
	if !pyval.Truthy(v) {
		return nil
	}
	for _, p := range strings.Split(str(v), ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// RefIDs are the codes an OSM object carries. The zeros matter: 004839 is a
// parapharmacy and 4839 a pharmacy. On an object tagged as a parapharmacy
// (dispensing=no) a code that lost its zeros gets them back.
func RefIDs(tags Tags) map[string]bool {
	out := map[string]bool{}
	for _, p := range splitValues(tags[RefKey]) {
		if str(tags["dispensing"]) == "no" && len(p) < 6 {
			p = strings.Repeat("0", 6-len(p)) + p
		}
		out[p] = true
	}
	return out
}

var vatRe = regexp.MustCompile(`^(?:IT)?(\d{11})$`)

// VAT gives the 11 digits of an Italian VAT number, "" if it is not one.
func VAT(s string) string {
	s = strings.ToUpper(strings.NewReplacer(" ", "", ".", "", "-", "").Replace(s))
	if m := vatRe.FindStringSubmatch(s); m != nil && strings.Trim(m[1], "0") != "" {
		return m[1]
	}
	return ""
}

func sameVAT(msal, osm Tags) bool {
	v := VAT(str(msal[VATKey]))
	if v == "" {
		return false
	}
	for _, p := range splitValues(osm[VATKey]) {
		if VAT(p) == v {
			return true
		}
	}
	return false
}

// IsPharmacy tells an OSM pharmacy from the other objects of the feed
// (shop=chemist, which some parapharmacies are mapped as).
func IsPharmacy(osm Tags) bool {
	return str(osm["amenity"]) == "pharmacy" || str(osm["healthcare"]) == "pharmacy"
}

// OSMKind says what an OSM object is; explicit is false when nothing on it
// says so (then it is taken as a pharmacy, the usual meaning in Italy).
func OSMKind(osm Tags) (kind string, explicit bool) {
	switch str(osm["dispensing"]) {
	case "yes":
		return Farmacia, true
	case "no":
		return Parafarmacia, true
	}
	if ids := splitValues(osm[RefKey]); len(ids) > 0 {
		if strings.HasPrefix(ids[0], "0") {
			return Parafarmacia, true
		}
		return Farmacia, true
	}
	n := NormName(str(osm["name"]))
	switch {
	case strings.Contains(n, "parafarmacia") || strings.Contains(n, "para farmacia"):
		return Parafarmacia, true
	case !IsPharmacy(osm):
		return Parafarmacia, false
	}
	return Farmacia, false
}

var (
	nonAlnum = regexp.MustCompile(`[^a-z0-9 ]`)
	spaces   = regexp.MustCompile(`\s+`)
	legal    = regexp.MustCompile(`\b(s\.?\s?p\.?\s?a|s\.?\s?r\.?\s?l\.?\s?s?|s\.?\s?a\.?\s?s|s\.?\s?n\.?\s?c|spa|srl|srls|sas|snc)\b\.?`)
)

// NormName lower-cases a name and strips accents, punctuation and legal
// forms. "" means nothing left.
func NormName(value string) string {
	if value == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range norm.NFKD.String(value) {
		if r < 128 {
			b.WriteRune(r)
		} else if r == '’' {
			b.WriteRune(' ')
		}
	}
	s := legal.ReplaceAllString(strings.ToLower(b.String()), " ")
	s = strings.NewReplacer("&", " ", ".", " ", "-", " ", "_", " ", "/", " ", "'", " ", ",", " ").Replace(s)
	s = nonAlnum.ReplaceAllString(s, " ")
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}

// Words that say nothing about which pharmacy it is.
var generic = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`farmacia farmacie parafarmacia parafarmacie para antica nuova comunale comunali
		dott dottor dottori dottssa dottoressa dr dri drssa ssa prof societa unipersonale socio unico eredi gestione c co
		di del della dello dei delle degli d de da la le lo l il i gli e ed al alla in a n nr num con per the
		san santa sant santo s ss snc sas srl azienda speciale servizi impresa sede succursale dispensario farmaceutico`) {
		generic[w] = true
	}
}

func nameWords(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(NormName(s)) {
		if !generic[w] {
			m[w] = true
		}
	}
	return m
}

// overlap is the share of the shorter name found in the other one.
func overlap(a, b map[string]bool) float64 {
	n := 0
	for w := range a {
		if b[w] {
			n++
		}
	}
	return float64(n) / float64(min(len(a), len(b)))
}

var (
	streetTypes = map[string]bool{"via": true, "viale": true, "piazza": true, "piazzale": true, "piazzetta": true, "corso": true,
		"largo": true, "strada": true, "vicolo": true, "localita": true, "contrada": true, "frazione": true, "borgo": true,
		"vle": true, "pza": true, "pzza": true, "cso": true, "str": true, "loc": true, "fraz": true, "lungomare": true}
	firstNumber = regexp.MustCompile(`\d+`)
	addrSplit   = regexp.MustCompile(`^(.*?)[\s,]+(\d+.*)$`)
)

// AddressKey is an address without case, accents and street type, to tell
// whether two shops have the same one.
func AddressKey(addr string) string {
	var out []string
	for _, w := range strings.Fields(NormName(addr)) {
		if !streetTypes[w] {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

// sameAddress compares street (its last word: the first names are often cut)
// and the first house number. ok is false when one of them has no full address.
func sameAddress(msal, osm Tags) (same, ok bool) {
	street, number := str(osm["addr:street"]), str(osm["addr:housenumber"])
	if street == "" || number == "" {
		return false, false
	}
	ps, pn := str(msal["addr:street"]), str(msal["addr:housenumber"])
	if ps == "" || pn == "" {
		m := addrSplit.FindStringSubmatch(str(msal["addr:street_address"]))
		if m == nil {
			return false, false
		}
		ps, pn = m[1], m[2]
	}
	a, b := strings.Fields(AddressKey(ps)), strings.Fields(AddressKey(street))
	if len(a) == 0 || len(b) == 0 {
		return false, false
	}
	return a[len(a)-1] == b[len(b)-1] && firstNumber.FindString(pn) == firstNumber.FindString(number), true
}

// Similarity says how much name and address agree: 1.0 for the same address
// or the same name, 0.0 for nothing in common, nil when there is nothing to compare.
func Similarity(msal, osm Tags) *float64 {
	one, best := 1.0, -1.0
	if same, ok := sameAddress(msal, osm); ok {
		if same {
			return &one
		}
		best = 0
	}
	if pw := nameWords(str(msal["name"])); len(pw) > 0 {
		for _, k := range []string{"name", "operator", "brand", "official_name", "alt_name"} {
			if ow := nameWords(str(osm[k])); len(ow) > 0 {
				best = math.Max(best, overlap(pw, ow))
			}
		}
	}
	if best < 0 {
		// "Farmacia Comunale" on both sides, with nothing more to tell.
		comunale := func(t Tags) bool {
			return strings.Contains(" "+NormName(str(t["name"]))+" ", " comunale ") && len(nameWords(str(t["name"]))) == 0
		}
		if comunale(msal) && comunale(osm) {
			best = 0.6
			return &best
		}
		return nil
	}
	return &best
}

// CompareValue returns "same", "equiv" (same meaning, written differently)
// or "conflict".
func CompareValue(key, mv, ov string) string {
	if strings.TrimSpace(mv) == strings.TrimSpace(ov) {
		return "same"
	}
	switch key {
	case RefKey: // one of the codes OSM lists; missing zeros are a conflict
		for _, p := range splitValues(ov) {
			if p == mv {
				return "equiv"
			}
		}
	case VATKey:
		for _, p := range splitValues(ov) {
			if VAT(p) == VAT(mv) {
				return "equiv"
			}
		}
	}
	return "conflict"
}

// Diff maps each key that is not identical to [msal_value, osm_value, state].
type Diff map[string][3]any

// Compared are the keys compared with OSM. The name is only shown: the
// Ministry's is often the company or its owner, not the sign.
var Compared = []string{"amenity", "dispensing", "healthcare", RefKey, VATKey}

// TagCheck compares the Ministry's tags with the OSM tags and returns the
// status ("ok", "missing" or "conflict") and the differences.
func TagCheck(msal, osm Tags) (string, Diff) {
	diff := Diff{}
	status := "ok"
	for _, k := range Compared {
		mv := msal[k]
		if pyval.Empty(mv) {
			continue
		}
		st := "missing"
		ov, ok := osm[k]
		if ok && ov != nil {
			if st = CompareValue(k, str(mv), str(ov)); st == "same" {
				continue
			}
		} else {
			ov = nil
		}
		diff[k] = [3]any{mv, ov, st}
		if st == "conflict" || st == "missing" && status == "ok" {
			status = st
		}
	}
	return status, diff
}

// Cand is one possible pair. Dist is -1 when the Ministry has no position.
type Cand struct {
	MSAL     string
	OSM      OSMKey
	Dist     float64
	Sim      *float64
	Ref, VAT bool
	Approx   bool // the Ministry's position is approximate or missing (the official one, whatever its source)
	KindOK   bool // false: OSM says it is the other kind
	Pharmacy bool // false: a shop=chemist
	// Alt: measured from the Ministry's position of a shop placed by the
	// region's. It counts only with the same VAT number, name or address.
	Alt   bool
	Score float64
}

type OSMKey struct {
	Type string
	ID   int64
}

// Radii are the distances of the match types.
type Radii struct{ Near, Match, Approx, VAT float64 }

// ScorePair combines distance, similarity and codes into one score.
func ScorePair(c Cand, r Radii) float64 {
	radius := r.Match
	if c.Approx {
		radius = r.Approx
	}
	s := 0.5 * 0.5
	if c.Sim != nil {
		s = 0.5 * *c.Sim
	}
	if c.Dist >= 0 {
		s += 0.5 * math.Max(0, 1-c.Dist/radius)
	}
	switch {
	case c.Ref:
		s += 4
	case c.VAT:
		s += 2
	}
	if !c.KindOK {
		s -= 0.3
	}
	if c.Alt {
		s -= 0.2
	}
	return pyval.Round(s, 4)
}

// Classify returns the match type, or "" if the candidate is not a match.
func Classify(c Cand, r Radii) string {
	alike := c.Sim != nil && *c.Sim >= 0.5
	switch {
	case c.Alt && !alike && !c.VAT:
		return ""
	case c.Ref:
		return "ref"
	case c.VAT && (c.KindOK || alike) && (c.Dist < 0 || c.Dist <= r.VAT || c.Approx && c.Dist <= 5*r.Approx):
		return "vat"
	case c.Dist < 0 || (!c.KindOK || !c.Pharmacy) && !alike:
		return ""
	case c.Approx:
		if alike && c.Dist <= r.Approx {
			return "probable"
		}
	case c.Dist <= r.Near && !c.Alt:
		return "near"
	case alike && c.Dist <= r.Match, c.Sim == nil && c.Dist <= 2*r.Near:
		return "probable"
	}
	return ""
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// str is the text of a tag value, "" for a missing one.
func str(v any) string {
	if v == nil {
		return ""
	}
	return pyval.Str(v)
}
