package template_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sanlilab/localspace/internal/core/template"
)

// builtins are the attributes of lo's built-in resource kinds, as their providers declare them; the core passes
// the installed providers to the checker.
func builtins() template.KindMap {
	return template.KindMap{
		"postgres": {"url", "readonly_url", "host", "port", "name"},
		"redis":    {"url"},
		"mongo":    {"url", "host", "port", "name"},
		"s3":       {"url", "host", "port", "bucket", "region", "access_key", "secret_key"},
		"volume":   {"name"},
	}
}

// The shopping template uses every part of the template format; if it stops validating, the format changed under it.
func TestShoppingExampleIsValid(t *testing.T) {
	t.Parallel()

	report, err := template.Validate("testdata/shopping", builtins())
	if err != nil {
		t.Fatal(err)
	}

	if len(report.Problems) != 0 {
		t.Errorf("problems: %+v", report.Problems)
	}
}

func TestPostgresImageIsAcceptedAndOtherKindsRejectIt(t *testing.T) {
	for _, kind := range []string{"postgres", "redis"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			src := "services:\n  web: {image: nginx}\nresources:\n  db: {kind: " + kind + ", image: 'pgvector/pgvector:pg16'}\n"
			if err := os.WriteFile(filepath.Join(dir, template.FileName), []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
			report, err := template.Validate(dir, builtins())
			if err != nil {
				t.Fatal(err)
			}
			if kind == "postgres" && len(report.Problems) != 0 {
				t.Fatalf("postgres image rejected: %+v", report.Problems)
			}
			if kind != "postgres" && (len(report.Problems) != 1 || !strings.Contains(report.Problems[0].Message, "image is only supported")) {
				t.Fatalf("unsupported image was not rejected: %+v", report.Problems)
			}
		})
	}
}

// Typical mistakes must all be reported in one run, each at its line, before anything starts. The misspelt
// "exspose" also leaves booking unexposed, so the frontend's public_url is reported too; an image service has no
// source, so a repo on it is a mistake.
func TestMistakesAreReportedAtTheirLines(t *testing.T) {
	t.Parallel()

	report, err := template.Validate("testdata/broken", builtins())
	if err != nil {
		t.Fatal(err)
	}

	want := []struct {
		line int
		msg  string
	}{
		{11, `unknown field "exspose"`},
		{13, `unknown service or resource "booking-bd"`},
		{21, `public_url needs service "booking" to have expose: true`},
		{24, `repo is for services built from a source`},
		{30, `unknown resource kind "mongodb"`},
	}

	if len(report.Problems) != len(want) {
		t.Fatalf("got %d problems, want %d: %+v", len(report.Problems), len(want), report.Problems)
	}

	for i, w := range want {
		p := report.Problems[i]
		if p.Line != w.line || !strings.Contains(p.Message, w.msg) {
			t.Errorf("problem %d: got line %d %q, want line %d %q", i, p.Line, p.Message, w.line, w.msg)
		}
	}
}

// A resource kind a plugin provides is as usable as a built-in one: accepted, and its references checked against
// the attributes the plugin declares.
func TestAPluginsResourceKindIsCheckedLikeABuiltIn(t *testing.T) {
	t.Parallel()

	kinds := builtins()
	kinds["mysql"] = []string{"url", "host"}

	for _, tc := range []struct {
		ref, problem string
	}{
		{"${db.url}", ""},
		{"${db.dsn}", `mysql resource "db" has no dsn; use url, host`},
	} {
		dir := t.TempDir()
		src := "services:\n  web: {image: nginx, env: {DB: \"" + tc.ref + "\"}}\nresources:\n  db: {kind: mysql}\n"

		if err := os.WriteFile(filepath.Join(dir, template.FileName), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}

		report, err := template.Validate(dir, kinds)
		if err != nil {
			t.Fatal(err)
		}

		var got string
		if len(report.Problems) > 0 {
			got = report.Problems[0].Message
		}

		if len(report.Problems) > 1 || !strings.Contains(got, tc.problem) || (tc.problem == "") != (got == "") {
			t.Errorf("%s: problems %+v, want %q", tc.ref, report.Problems, tc.problem)
		}
	}
}

func TestCustomHostnameValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, host    string
		expose, valid bool
	}{
		{"SSO domain", "login.example.test", true, true},
		{"scheme", "https://login.example.test", true, false},
		{"port", "login.example.test:443", true, false},
		{"hidden service", "login.example.test", false, false},
		{"wildcard", "*.example.test", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := fmt.Sprintf("services:\n  frontend: {image: nginx, port: 3030, expose: %t, hostname: %q}\n", tc.expose, tc.host)
			if err := os.WriteFile(filepath.Join(dir, template.FileName), []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
			report, err := template.Validate(dir, builtins())
			if err != nil {
				t.Fatal(err)
			}
			if (len(report.Problems) == 0) != tc.valid {
				t.Fatalf("problems: %+v", report.Problems)
			}
		})
	}
}
