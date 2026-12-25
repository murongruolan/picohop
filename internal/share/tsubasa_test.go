package share

import (
	"strings"
	"testing"
)

func TestTsubasaLinks(t *testing.T) {
	const link = "tsubasa://p%40ss%2B%23@[::1]:15300?ip=10.9.0.0%2F24&obfs=tls#NAME"
	list, err := DecodeAny(link)
	if err != nil || len(list) != 1 {
		t.Fatalf("import: %v %v", list, err)
	}
	n := list[0]
	if n.Password != "p@ss+#" || n.TsubasaIP != "10.9.0.0/24" || n.Server != "::1" || n.Name != "NAME" {
		t.Fatal(n)
	}
	if got, err := Encode(n); err != nil || got != link {
		t.Fatalf("%s %v", got, err)
	}
	for _, suffix := range []string{"host:0", "host:65536", "host:80?ip=bad", "host:80?obfs=unknown", "host:80?via=foo", "host:80?ip=a&ip=b"} {
		if _, err := Decode("tsubasa://secret@" + suffix); err == nil || strings.Contains(err.Error(), "secret") {
			t.Error(suffix, err)
		}
	}
}
