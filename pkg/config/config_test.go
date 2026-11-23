package config

import (
	"strings"
	"testing"
	"time"
)

func TestEnvReadsValuesAndDefaults(t *testing.T) {
	env := FromMap(map[string]string{
		"VC_HTTP_ADDR":    ":8080",
		"VC_POOL":         "16",
		"VC_TIMEOUT":      "250ms",
		"VC_FLAG":         "true",
		"VC_PEERS":        " a, b ,,c ",
		"VC_JWT_KEY_FILE": "/run/secrets/jwt",
	}, map[string][]byte{"/run/secrets/jwt": []byte("k3y\n")})

	if got := env.String("HTTP_ADDR", ":1"); got != ":8080" {
		t.Fatalf("String = %q", got)
	}
	if got := env.String("MISSING", "def"); got != "def" {
		t.Fatalf("default = %q", got)
	}
	if got := env.Int("POOL", 1); got != 16 {
		t.Fatalf("Int = %d", got)
	}
	if got := env.Duration("TIMEOUT", time.Second); got != 250*time.Millisecond {
		t.Fatalf("Duration = %v", got)
	}
	if !env.Bool("FLAG", false) {
		t.Fatal("Bool = false")
	}
	if got := strings.Join(env.List("PEERS", nil), "|"); got != "a|b|c" {
		t.Fatalf("List = %q", got)
	}
	if got := string(env.Secret("JWT_KEY")); got != "k3y" {
		t.Fatalf("Secret = %q", got)
	}
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestEnvAccumulatesAllErrors(t *testing.T) {
	env := FromMap(map[string]string{"VC_POOL": "x", "VC_TIMEOUT": "soon", "VC_DB_PASSWORD_FILE": "/nope"}, nil)
	env.Int("POOL", 1)
	env.Duration("TIMEOUT", time.Second)
	env.Required("MYSQL_DSN")
	env.Secret("DB_PASSWORD")
	err := env.Err()
	if err == nil {
		t.Fatal("expected error")
	}
	for _, name := range []string{"VC_POOL", "VC_TIMEOUT", "VC_MYSQL_DSN", "VC_DB_PASSWORD_FILE"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not mention %s", err, name)
		}
	}
}
