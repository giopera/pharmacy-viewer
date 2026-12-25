package msal

import (
	"testing"

	"github.com/giopera/pharmacy-viewer/backend/internal/conflate"
)

const farmacie = `[
{"cod_farmacia":"4839","descrizione_farmacia":"FARMACIA SAN MARCO SNC","indirizzo":"Via via Roma, 12","cap":"20121","comune":"SAN GIOVANNI IN PERSICETO","frazione":"-","regione":"EMILIA ROMAGNA","p_iva":"01234567890","data_inizio_validita":"01/07/2023","data_fine_validita":"-","latitudine":"44,64","longitudine":"11,18","descrizione_tipologia":"Ordinaria"},
{"cod_farmacia":"4839","descrizione_farmacia":"VECCHIO NOME","indirizzo":"Via Roma, 12","cap":"20121","comune":"X","regione":"X","p_iva":"-","data_inizio_validita":"01/01/2005","data_fine_validita":"30/06/2023","latitudine":"-","longitudine":"-"},
{"cod_farmacia":"77","descrizione_farmacia":"CHIUSA","indirizzo":"-","cap":"-","comune":"X","regione":"X","p_iva":"-","data_inizio_validita":"01/01/2005","data_fine_validita":"31/12/2010","latitudine":"-","longitudine":"-"},
{"cod_farmacia":"77","descrizione_farmacia":"CHIUSA","indirizzo":"-","cap":"-","comune":"X","regione":"X","p_iva":"-","data_inizio_validita":"01/01/2011","data_fine_validita":"31/12/2015","latitudine":"-","longitudine":"-"},
{"cod_farmacia":78,"descrizione_farmacia":"SENZA POSIZIONE","indirizzo":"LocalitÃ  Padule, 1","cap":"06024","comune":"GUBBIO","regione":"UMBRIA","p_iva":"1151240544","data_inizio_validita":"01/07/2017","data_fine_validita":"-","latitudine":"-","longitudine":"-"}
]`

func TestParseMinistry(t *testing.T) {
	st, closed, err := ParseMinistry([]byte(farmacie), Farmacia)
	if err != nil || len(st) != 2 || len(closed) != 1 {
		t.Fatal(st, closed, err)
	}
	a := st[0]
	if !a.HasGeom || a.Lat != 44.64 || a.Tags["name"] != "FARMACIA SAN MARCO SNC" || a.Tags["ref:msal"] != "4839" ||
		a.Tags["ref:vatin"] != "IT01234567890" || a.Tags["dispensing"] != "yes" || a.Tags["addr:street_address"] != "via Roma, 12" ||
		a.Tags["addr:city"] != "San Giovanni in Persiceto" || a.Tags["@inizio_validita"] != "2023-07-01" || a.Tags["@frazione"] != nil {
		t.Error(a)
	}
	if b := st[1]; b.HasGeom || b.Ref != "78" || b.Tags["addr:street_address"] != "Località Padule, 1" || b.Tags["ref:vatin"] != nil {
		t.Error(b)
	}
	if c := closed[0]; c.Ref != "77" || c.On != "2015-12-31" {
		t.Error(c)
	}
	if _, _, err := ParseMinistry([]byte(`[{"altro":"x"}]`), Farmacia); err == nil {
		t.Error("a changed format must be an error")
	}
	p, _, err := ParseMinistry([]byte(`[{"codice_identificativo_sito":"004839","sito_logistico":"Parafarmacia","indirizzo":"Via Po 1","cap":"1","comune":"X","regione":"X","partita_iva":"02137430712","data_inizio_validita":"01/10/2006","data_fine_validita":"-","latitudine":"41.5","longitudine":"15.2"}]`), Parafarmacia)
	if err != nil || p[0].Ref != "004839" || p[0].Tags["dispensing"] != "no" || p[0].Lon != 15.2 {
		t.Error(p, err)
	}
}

func TestParseATP(t *testing.T) {
	day, st, err := ParseATP([]byte(`{"type":"FeatureCollection","dataset_attributes":{"spider:collection_time":"2026-12-15T08:22:11"},"features":[
		{"type":"Feature","properties":{"ref":"1","ref:msal":"1","ref:vatin":"IT09384220019","start_date":"2023-07-01","name":"SAN FRANCESCO DA PAOLA","addr:street_address":"Via San Francesco Da Paola, 10","addr:city":"TORINO","addr:state":"Piemonte"},"geometry":{"type":"Point","coordinates":[7.68,45.06]}},
		{"type":"Feature","properties":{"ref":"2","pharmacy":"dispensario"},"geometry":null}]}`), Farmacia)
	if err != nil || day != "2026-12-15" || len(st) != 2 || !st[0].HasGeom || st[1].HasGeom ||
		st[0].Tags["addr:city"] != "Torino" || st[1].Tags["@tipologia"] != "Dispensario" {
		t.Error(day, st, err)
	}
}

func TestMarkApprox(t *testing.T) {
	at := func(lon float64, addr string) Station {
		return Station{HasGeom: true, Lon: lon, Lat: 45, Tags: map[string]any{"addr:street_address": addr}}
	}
	st := []Station{at(9, "Via Roma, 1"), at(9, "Via Verdi, 2"), at(10, "Via Po, 3"), at(10, "VIA PO 3"), at(11, "Via Po, 3")}
	if n := MarkApprox(st); n != 2 || !st[0].Approx || !st[1].Approx || st[2].Approx || st[4].Approx {
		t.Error(n, st)
	}
}

func TestFindJSON(t *testing.T) {
	page := []byte(`<a href="/sites/default/files/opendata/FRM_FARMA_5_20261215.csv">CSV</a>
		<a class="x" href="/sites/default/files/opendata/FRM_FARMA_5_20261215.json">JSON</a>`)
	u, day, err := findJSON(page, "https://www.dati.salute.gov.it/it/dataset/farmacie/", "FRM_FARMA_")
	if err != nil || day != "2026-12-15" || u != "https://www.dati.salute.gov.it/sites/default/files/opendata/FRM_FARMA_5_20261215.json" {
		t.Error(u, day, err)
	}
	if _, _, err := findJSON(page, "https://x/", "FRM_PFARMA_"); err == nil {
		t.Error("no link")
	}
}

func TestTitleCase(t *testing.T) {
	for in, want := range map[string]string{
		"REGGIO NELL'EMILIA": "Reggio nell'Emilia", "L'AQUILA": "L'Aquila", "CASSANO D'ADDA": "Cassano d'Adda",
		"Trezzo sull'Adda": "Trezzo sull'Adda",
	} {
		if got := TitleCase(in); got != want {
			t.Errorf("TitleCase(%q) = %q, want %q", in, got, want)
		}
	}
	if conflate.AddressKey("Via Roma, 12") != conflate.AddressKey("VIA ROMA 12") {
		t.Error("AddressKey")
	}
}
