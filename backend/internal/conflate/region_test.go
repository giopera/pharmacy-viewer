package conflate

import "testing"

func TestStreetAndNumber(t *testing.T) {
	for in, want := range map[string][2]string{
		"VIALE LUIGI BORRI, 121": {"borri", "121"},
		"Via Zanardelli, 9/a":    {"zanardelli", "9"},
		"Via 25 Aprile, 3":       {"aprile", "3"},
		"Via Dorderio 21":        {"dorderio", "21"},
		"VIA CERCA":              {"cerca", ""},
		"Piazza Castello, 014/A": {"castello", "14"},
		"Via Viganò, 72":         {"vigano", "72"},
		"Via S. Bassiano, n. 39": {"bassiano", "39"},
		"":                       {"", ""},
	} {
		if s, n := streetAndNumber(in); s != want[0] || n != want[1] {
			t.Errorf("%q = %q %q", in, s, n)
		}
	}
}

func TestJoinRegion(t *testing.T) {
	shop := func(vat, street, city string) msalRow {
		return msalRow{kind: Farmacia, hasGeom: true, lon: 9, lat: 45, tags: Tags{VATKey: "IT" + vat,
			"addr:street_address": street, "addr:city": city, "addr:province": "MI"}}
	}
	const a, b, c, d = "11111111111", "22222222222", "33333333333", "44444444444"
	msal := map[string]msalRow{
		"1":   shop(a, "Via Roma, 1", "Lodi"),      // a chain: two shops in the same town
		"2":   shop(a, "Via Cavour, 9", "Lodi"),    //
		"3":   shop(b, "Piazza Nuova, 4", "Monza"), // moved in one list, only shop of its owner
		"4":   shop(c, "Via Dante, 7", "Bresso"),   // sold: another VAT number in the region's list
		"5":   shop(d, "Via Verdi, 10", "Desio"),   // two shops on the same street, no number to tell
		"6":   shop(d, "Via Verdi, 90", "Desio"),   //
		"007": {kind: Parafarmacia, tags: Tags{VATKey: "IT66666666666", "addr:street_address": "Via Po, 1", "addr:city": "Cantù", "addr:province": "MI"}},
	}
	got := joinRegion([]RegionShop{
		{Code: "A2", VAT: a, Street: "VIA CAMILLO CAVOUR", City: "LODI", Province: "MI", Lon: 9.2, Lat: 45.2},
		{Code: "A1", VAT: a, Street: "VIA ROMA, 1", City: "LODI", Province: "MI", Lon: 9.1, Lat: 45.1},
		{Code: "A3", VAT: a, Street: "VIA MILANO, 3", City: "LODI", Province: "MI", Lon: 9.15, Lat: 45.1},
		{Code: "B", VAT: b, Street: "VIA VECCHIA, 8", City: "MONZA", Province: "MI", Lon: 9.3, Lat: 45.3},
		{Code: "C", VAT: "55555555555", Street: "VIA DANTE ALIGHIERI, 7", City: "BRESSO", Province: "MI", Lon: 9.4, Lat: 45.4},
		{Code: "D", VAT: d, Street: "VIA VERDI", City: "DESIO", Province: "MI", Lon: 9.5, Lat: 45.5},
		{Code: "P", VAT: "66666666666", Street: "VIA PO, 1", City: "CANTU'", Province: "MI", Lon: 9.5, Lat: 45.5},
	}, msal)
	want := map[string]RegionPos{"1": {9.1, 45.1, false}, "2": {9.2, 45.2, false}, "3": {9.3, 45.3, false}}
	// "Dante" and "Alighieri" are different last words: not joined rather than guessed.
	if len(got) != len(want) {
		t.Errorf("got %v", got)
	}
	for ref, p := range want {
		if got[ref] != p {
			t.Errorf("%s: %v, want %v", ref, got[ref], p)
		}
	}
}

func TestPlace(t *testing.T) {
	msal := map[string]msalRow{
		"exact":  {hasGeom: true, lon: 9, lat: 45},
		"approx": {hasGeom: true, approx: true, lon: 9, lat: 45},
		"none":   {},
	}
	shared := RegionPos{Lon: 9.1, Lat: 45.1, Approx: true}
	if b := place(msal, map[string]RegionPos{"exact": shared, "approx": shared, "none": {Lon: 9.2, Lat: 45.2}}); len(b) != 2 || b["approx"].lon != 9 {
		t.Error(b)
	}
	if m := msal["exact"]; m.lon != 9 || m.from != "" {
		t.Error("a shared position replaced a precise one", m)
	}
	if m := msal["approx"]; m.lon != 9.1 || !m.approx || m.from != FromLombardia {
		t.Error(m)
	}
	if m := msal["none"]; !m.hasGeom || m.approx || m.lon != 9.2 {
		t.Error(m)
	}
}

func TestClassifyAlt(t *testing.T) {
	same, other := 1.0, 0.0
	c := Cand{Dist: 20, Sim: &other, KindOK: true, Pharmacy: true}
	if got := Classify(c, radii); got != "near" {
		t.Error(got)
	}
	c.Alt = true // the region puts it elsewhere: the distance alone says nothing
	if got := Classify(c, radii); got != "" {
		t.Error(got)
	}
	c.Sim = &same
	if got := Classify(c, radii); got != "probable" {
		t.Error(got)
	}
}
