package sshx

import (
	"context"
	"testing"
)

func TestParseEnv(t *testing.T) {
	raw := `
# comment line
APP_ENV = production
FOO=bar=baz
INVALID KEY=123
1BAD=nope
MISSING_EQ
_OK_2=value
`
	env := ParseEnv(raw)
	if len(env) != 3 {
		t.Fatalf("expected 3 valid env vars, got %v", env)
	}
	if env["APP_ENV"] != "production" || env["FOO"] != "bar=baz" || env["_OK_2"] != "value" {
		t.Fatalf("unexpected parsed env: %v", env)
	}
	if ParseEnv("   \n# only comment\n") != nil {
		t.Fatal("expected nil map for empty env")
	}
}

func TestProbeTCPValidation(t *testing.T) {
	if _, err := ProbeTCP(t.Context(), "", 22, ""); err == nil {
		t.Fatal("expected error for empty address")
	}
	if _, err := ProbeTCP(t.Context(), "example.com", 22, "not-a-proxy"); err == nil {
		t.Fatal("expected error for invalid proxy URL")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ProbeTCP(ctx, "example.com", 22, ""); err == nil {
		t.Fatal("expected error for canceled context")
	}
}
