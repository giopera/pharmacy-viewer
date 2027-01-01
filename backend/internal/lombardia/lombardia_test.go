package lombardia

import "testing"

func TestParse(t *testing.T) {
	s, err := Parse([]byte(`[
		{"codice_farmacia":"VA0182","partita_iva":"01873540122","indirizzo":"VIALE LUIGI BORRI, 121","comune":"VARESE","cap":"21100","provincia":"VA","latitudine":"45.8022261904000","longitudine":"8.8425227016000","location":{"type":"Point","coordinates":[8.8,45.8]}},
		{"codice_farmacia":"XX1","comune":"NOWHERE"},
		{"codice_farmacia":"XX2","latitudine":"0","longitudine":"0"}]`))
	if err != nil || len(s) != 1 {
		t.Fatal(s, err)
	}
	if s[0].Code != "VA0182" || s[0].Lon != 8.8425227016 || s[0].Lat != 45.8022261904 || s[0].Province != "VA" {
		t.Error(s[0])
	}
	if _, err := Parse([]byte(`[{"other":"1"}]`)); err == nil {
		t.Error("a changed format must be an error")
	}
}
