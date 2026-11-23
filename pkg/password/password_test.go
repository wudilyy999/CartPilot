package password

import (
	"errors"
	"testing"
)

func TestHashVerify(t *testing.T) {
	fast := Params{Memory: 64, Time: 1, Threads: 1}
	h := Hash("voyacart123", fast)
	if h == Hash("voyacart123", fast) {
		t.Fatal("salt not random")
	}
	for plain, want := range map[string]bool{"voyacart123": true, "voyacart124": false, "": false} {
		if ok, err := Verify(plain, h); err != nil || ok != want {
			t.Fatalf("Verify(%q) = %v, %v", plain, ok, err)
		}
	}
	if ok, err := Verify("x", ""); ok || err != nil {
		t.Fatalf("empty hash = %v, %v", ok, err)
	}
	for _, bad := range []string{"plain", "$argon2i$v=19$m=1,t=1,p=1$AA$AA", "$argon2id$v=19$m=x$AA$AA"} {
		if _, err := Verify("x", bad); !errors.Is(err, ErrMalformed) {
			t.Fatalf("%q err = %v", bad, err)
		}
	}
}
