package sammlung

import (
	"bufio"
	"strings"
	"testing"
)

func TestOhnePDFs(t *testing.T) {
	gross := strings.Repeat("QUJD", 1000) // länger als der Puffer
	ein := `{"a":"pdf","b\\":"x\\\"y","pdf" : "` + gross + `","c":{"pdf":"QQ==","pdfx":"bleibt"}}`
	rest, s, err := ohnePDFs(bufio.NewReaderSize(strings.NewReader(ein), 16))
	if err != nil || string(rest) != `{"a":"pdf","b\\":"x\\\"y","pdf" : "0","c":{"pdf":"1","pdfx":"bleibt"}}` || len(s) != 2 {
		t.Fatal(err, string(rest), s)
	}
	if ein[s[0].ab:s[0].ab+s[0].laenge] != gross || ein[s[1].ab:s[1].ab+s[1].laenge] != "QQ==" {
		t.Error("falsche Stelle", s)
	}
}

func TestLiesAngaben(t *testing.T) {
	s := strings.Repeat("a", 64)
	d := func(pfad, summe, groesse string) string {
		return `{"pfad":"` + pfad + `","summe":"` + summe + `","groesse":` + groesse + `}`
	}
	if x, err := LiesAngaben([]byte(`{"format":1,"dateien":[` + d("A/a.pdf", s, "9") + "," + d("A/b.pdf", s, "9") + `]}`)); err != nil || len(x.Dateien) != 2 {
		t.Error(err)
	}
	q := func(id, paket string) string { return `{"id":"` + id + `","paket":"` + paket + `"}` }
	for n, l := range map[string]string{
		"":                  q("a", "Zw") + "," + q("b", "Zw"),
		"doppelt":           q("a", "Zw") + "," + q("a", "Zw"),
		"ohne Namen":        q("", "Zw"),
		"ohne Inhalt":       q("a", ""),
		"zweite Angabe":     q("a", "Zw&start=1"),
		"Zeilenumbruch":     q("a", `Zw\n`),
		"zu lang für Links": q("a", strings.Repeat("Zwaa", 20_000)),
	} {
		if _, err := LiesAngaben([]byte(`{"format":1,"dateien":[],"quizze":[` + l + `]}`)); (err == nil) != (n == "") {
			t.Error("Quiz", n, err)
		}
	}
	for n, l := range map[string]string{
		"Weg hinaus":          d("../a.pdf", s, "9"),
		"Weg hinaus Windows":  d(`..\\a.pdf`, s, "9"),
		"doppelt":             d("a.pdf", s, "9") + "," + d("a.pdf", s, "9"),
		"Summe als Weg":       d("a.pdf", "../../"+s[:58], "9"),
		"Summe groß":          d("a.pdf", strings.ToUpper(s), "9"),
		"zu groß":             d("a.pdf", s, "999999999999"),
		"verschiedene Größen": d("a.pdf", s, "9") + "," + d("b.pdf", s, "10"),
	} {
		if _, err := LiesAngaben([]byte(`{"format":1,"dateien":[` + l + `]}`)); err == nil {
			t.Error(n)
		}
	}
}
