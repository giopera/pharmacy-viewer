package conflate

import "testing"

var radii = Radii{Near: 75, Match: 500, Approx: 3000, VAT: 1000}

func TestRefIDs(t *testing.T) {
	if r := RefIDs(Tags{"ref:msal": "4839"}); !r["4839"] || r["004839"] {
		t.Error("a pharmacy code keeps its form", r)
	}
	if r := RefIDs(Tags{"ref:msal": "4839", "dispensing": "no"}); !r["004839"] || r["4839"] {
		t.Error("a parapharmacy code gets its zeros back", r)
	}
	if r := RefIDs(Tags{"ref:msal": "12; 13"}); !r["12"] || !r["13"] {
		t.Error(r)
	}
}

func TestVAT(t *testing.T) {
	for in, want := range map[string]string{"IT01234567890": "01234567890", "01234567890": "01234567890", "123": "", "00000000000": "", "": ""} {
		if got := VAT(in); got != want {
			t.Errorf("VAT(%q) = %q", in, got)
		}
	}
}

func TestOSMKind(t *testing.T) {
	for _, c := range []struct {
		tags     Tags
		kind     string
		explicit bool
	}{
		{Tags{"amenity": "pharmacy", "dispensing": "no"}, Parafarmacia, true},
		{Tags{"amenity": "pharmacy", "ref:msal": "004839"}, Parafarmacia, true},
		{Tags{"amenity": "pharmacy", "name": "Parafarmacia Rossi"}, Parafarmacia, true},
		{Tags{"amenity": "pharmacy", "name": "Farmacia Rossi"}, Farmacia, false},
		{Tags{"shop": "chemist", "name": "Acqua & Sapone"}, Parafarmacia, false},
	} {
		if k, e := OSMKind(c.tags); k != c.kind || e != c.explicit {
			t.Error(c.tags, k, e)
		}
	}
}

func TestSimilarity(t *testing.T) {
	m := Tags{"name": "FARMACIA SAN MARCO SNC DEL DR. ROSSI", "addr:street_address": "VIA G. GARIBALDI, 12/A"}
	if s := Similarity(m, Tags{"name": "Farmacia San Marco"}); s == nil || *s != 1 {
		t.Error("name", s)
	}
	if s := Similarity(m, Tags{"name": "Farmacia Verdi"}); s == nil || *s != 0 {
		t.Error("other name", s)
	}
	if s := Similarity(Tags{"name": "Comunale - di"}, Tags{"name": "Farmacia Comunale"}); s == nil || *s < 0.5 {
		t.Error("comunale", s)
	}
	if s := Similarity(m, Tags{"name": "Farmacia"}); s != nil {
		t.Error("nothing to compare", *s)
	}
	if s := Similarity(m, Tags{"name": "Farmacia Verdi", "addr:street": "Via Giuseppe Garibaldi", "addr:housenumber": "12"}); s == nil || *s != 1 {
		t.Error("same address", s)
	}
}

func TestTagCheck(t *testing.T) {
	m := Tags{"amenity": "pharmacy", "healthcare": "pharmacy", "dispensing": "no", "ref:msal": "004839", "ref:vatin": "IT01234567890", "name": "X"}
	st, d := TagCheck(m, Tags{"amenity": "pharmacy", "healthcare": "pharmacy", "dispensing": "no", "ref:msal": "004839", "ref:vatin": "01234567890", "name": "Y"})
	if st != "ok" || len(d) != 1 || d["ref:vatin"][2] != "equiv" {
		t.Error("ok", st, d)
	}
	if st, d = TagCheck(m, Tags{"shop": "chemist"}); st != "missing" || len(d) != 5 {
		t.Error("missing", st, d)
	}
	if st, d = TagCheck(m, Tags{"amenity": "pharmacy", "dispensing": "no", "ref:msal": "4839"}); st != "conflict" || d["ref:msal"][2] != "conflict" {
		t.Error("code without its zeros", st, d)
	}
}

func TestClassify(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		name string
		c    Cand
		want string
	}{
		{"code at any distance", Cand{Dist: 90000, Ref: true}, "ref"},
		{"code, no position", Cand{Dist: -1, Ref: true}, "ref"},
		{"vat", Cand{Dist: 800, VAT: true, KindOK: true, Pharmacy: true}, "vat"},
		{"vat of another branch", Cand{Dist: 5000, VAT: true, KindOK: true, Pharmacy: true}, ""},
		{"near", Cand{Dist: 60, Sim: f(0), KindOK: true, Pharmacy: true}, "near"},
		{"near, other kind", Cand{Dist: 20, Sim: f(0), Pharmacy: true}, ""},
		{"near, other kind, same name", Cand{Dist: 20, Sim: f(1), Pharmacy: true}, "near"},
		{"near, chemist", Cand{Dist: 20, KindOK: true}, ""},
		{"no name to compare", Cand{Dist: 140, KindOK: true, Pharmacy: true}, "probable"},
		{"no name to compare, too far", Cand{Dist: 160, KindOK: true, Pharmacy: true}, ""},
		{"probable", Cand{Dist: 400, Sim: f(1), KindOK: true, Pharmacy: true}, "probable"},
		{"too different", Cand{Dist: 200, Sim: f(0.2), KindOK: true, Pharmacy: true}, ""},
		{"approximate, close but unlike", Cand{Dist: 20, Sim: f(0), Approx: true, KindOK: true, Pharmacy: true}, ""},
		{"approximate, same name", Cand{Dist: 2000, Sim: f(1), Approx: true, KindOK: true, Pharmacy: true}, "probable"},
	} {
		if got := Classify(c.c, radii); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
