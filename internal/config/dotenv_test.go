package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDotEnvMissingFileReturnsNil(t *testing.T) {
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "does-not-exist.env")); err != nil {
		t.Fatalf("missing .env should return nil, got %v", err)
	}
}

func TestLoadDotEnvParsingAndPrecedence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := strings.Join([]string{
		"",
		"   # full line comment",
		"MALFORMED_LINE",
		"=missing_key",
		"TOKA_TEST_PLAIN=hello",
		"export TOKA_TEST_EXPORT=world",
		`TOKA_TEST_DOUBLE="has # hash and spaces"`,
		`TOKA_TEST_SINGLE='single quoted # value'`,
		"TOKA_TEST_TRIM =  spaced  ",
		"TOKA_TEST_EXISTING=from_file",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	// Ensure existing environment variables take precedence, and clean up test keys.
	t.Setenv("TOKA_TEST_EXISTING", "from_env")
	for _, k := range []string{
		"TOKA_TEST_PLAIN",
		"TOKA_TEST_EXPORT",
		"TOKA_TEST_DOUBLE",
		"TOKA_TEST_SINGLE",
		"TOKA_TEST_TRIM",
	} {
		_ = os.Unsetenv(k)
		t.Cleanup(func() { _ = os.Unsetenv(k) })
	}

	if err := LoadDotEnv(path); err != nil {
		t.Fatalf("LoadDotEnv failed: %v", err)
	}

	want := map[string]string{
		"TOKA_TEST_PLAIN":    "hello",
		"TOKA_TEST_EXPORT":   "world",
		"TOKA_TEST_DOUBLE":   "has # hash and spaces",
		"TOKA_TEST_SINGLE":   "single quoted # value",
		"TOKA_TEST_TRIM":     "spaced",
		"TOKA_TEST_EXISTING": "from_env",
	}
	for k, w := range want {
		if got := os.Getenv(k); got != w {
			t.Errorf("%s = %q, want %q", k, got, w)
		}
	}
}
