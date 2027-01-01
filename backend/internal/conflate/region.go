package conflate

import (
	"math"
	"regexp"
	"strings"
)

// Where the position of a shop comes from.
const (
	FromMinistry  = "ministero"
	FromLombardia = "lombardia"
)

// RegionShop is one pharmacy of Regione Lombardia's own list. Its code is not
// the Ministry's, so it is joined by VAT number, town and address.
type RegionShop struct {
	Code, VAT, Street, City, Province string
	Lon, Lat                          float64
}

// RegionPos is the position the region gives to a shop of the Ministry.
type RegionPos struct {
	Lon, Lat float64
	Approx   bool // shared by shops with other addresses
}

var (
	commaNumber = regexp.MustCompile(`^(.*?),\D*(\d+)[^,]*$`)
	lastNumber  = regexp.MustCompile(`^(.*\D)\s(\d+)\S*$`)
)

// streetAndNumber gives the last word of the street (the first names are
// often cut) and the house number, "" when there is none.
func streetAndNumber(addr string) (street, number string) {
	addr = strings.TrimSpace(addr)
	m := commaNumber.FindStringSubmatch(addr)
	if m == nil {
		m = lastNumber.FindStringSubmatch(addr)
	}
	if m != nil {
		addr, number = m[1], strings.TrimLeft(m[2], "0")
	}
	words := strings.Fields(AddressKey(addr))
	for i := len(words) - 1; i >= 0; i-- {
		if words[i][0] > '9' {
			return words[i], number
		}
	}
	return "", number
}

func townKey(city, province string) string {
	return strings.ReplaceAll(NormName(city), " ", "") + "|" + strings.ToUpper(strings.TrimSpace(province))
}

// joinRegion finds the Ministry's shop of each shop of the region. The rules
// go from the strictest to the loosest, each one only on what the previous
// ones left. A shop is joined only when the rule leaves one choice on both sides.
func joinRegion(shops []RegionShop, msal map[string]msalRow) map[string]RegionPos {
	type side struct{ id, vat, town, street, number string }
	byTown, byVAT := map[string][]side{}, map[string][]side{}
	for ref, m := range msal {
		if m.kind != Farmacia {
			continue
		}
		s := side{id: ref, vat: VAT(str(m.tags[VATKey])), town: townKey(str(m.tags["addr:city"]), str(m.tags["addr:province"]))}
		s.street, s.number = streetAndNumber(str(m.tags["addr:street_address"]))
		byTown[s.town] = append(byTown[s.town], s)
		if s.vat != "" {
			byVAT[s.vat] = append(byVAT[s.vat], s)
		}
	}
	region := make([]side, len(shops))
	vatShops, vatTownShops := map[string]int{}, map[string]int{}
	places := map[[2]int64]map[string]bool{}
	at := func(s RegionShop) [2]int64 {
		return [2]int64{int64(math.Round(s.Lon * 1e5)), int64(math.Round(s.Lat * 1e5))}
	}
	for i, r := range shops {
		s := side{id: r.Code, vat: VAT(r.VAT), town: townKey(r.City, r.Province)}
		s.street, s.number = streetAndNumber(r.Street)
		region[i] = s
		vatShops[s.vat]++
		vatTownShops[s.vat+"|"+s.town]++
		if places[at(r)] == nil {
			places[at(r)] = map[string]bool{}
		}
		places[at(r)][AddressKey(r.Street)] = true
	}

	sameStreet := func(r, m side) bool { return r.street != "" && r.street == m.street }
	sameNumber := func(r, m side) bool { return r.number != "" && r.number == m.number }
	sameOwner := func(r, m side) bool { return r.vat != "" && r.vat == m.vat }
	only := func(list []side, vat string) bool {
		n := 0
		for _, m := range list {
			if m.vat == vat {
				n++
			}
		}
		return n == 1
	}
	rules := []func(r, m side) bool{
		func(r, m side) bool { return sameOwner(r, m) && sameStreet(r, m) && sameNumber(r, m) },
		func(r, m side) bool { return sameOwner(r, m) && sameStreet(r, m) },
		func(r, m side) bool { return sameStreet(r, m) && sameNumber(r, m) },
		// The owner has one shop in that town in both lists (the street may be written otherwise).
		func(r, m side) bool {
			return sameOwner(r, m) && vatTownShops[r.vat+"|"+r.town] == 1 && only(byTown[r.town], r.vat)
		},
		// Another owner: the same street, when a house number is missing.
		func(r, m side) bool { return sameStreet(r, m) && (r.number == "" || m.number == "") },
	}
	joined, taken := map[int]bool{}, map[string]bool{}
	out := map[string]RegionPos{}
	apply := func(candidates func(r side) []side, ok func(r, m side) bool) {
		claims := map[string][]int{}
		for i, r := range region {
			if joined[i] {
				continue
			}
			found := ""
			n := 0
			for _, m := range candidates(r) {
				if !taken[m.id] && ok(r, m) {
					found = m.id
					n++
				}
			}
			if n == 1 {
				claims[found] = append(claims[found], i)
			}
		}
		for ref, who := range claims {
			if len(who) != 1 {
				continue
			}
			s := shops[who[0]]
			joined[who[0]], taken[ref] = true, true
			out[ref] = RegionPos{Lon: s.Lon, Lat: s.Lat, Approx: len(places[at(s)]) > 1}
		}
	}
	for _, rule := range rules {
		apply(func(r side) []side { return byTown[r.town] }, rule)
	}
	// The owner has one shop in all (towns get merged and renamed).
	apply(func(r side) []side {
		if r.vat == "" || vatShops[r.vat] != 1 || len(byVAT[r.vat]) != 1 {
			return nil
		}
		return byVAT[r.vat]
	}, func(r, m side) bool { return true })
	return out
}

// place gives the shops the region's positions, which are far closer to the
// real ones than the Ministry's. A shared position never replaces a precise one.
// It returns the shops as they were, for the few the region puts in a wrong place.
func place(msal map[string]msalRow, pos map[string]RegionPos) map[string]msalRow {
	before := map[string]msalRow{}
	for ref, p := range pos {
		m := msal[ref]
		if p.Approx && !m.vague() {
			continue
		}
		before[ref] = m
		m.lon, m.lat, m.hasGeom, m.approx, m.from = p.Lon, p.Lat, true, p.Approx, FromLombardia
		msal[ref] = m
	}
	return before
}
