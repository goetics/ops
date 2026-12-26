package contract_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const specDir = "../../spec/ops-v1"

func TestOpenAPIPaths(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(specDir, "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) == "" {
		t.Fatal("empty OpenAPI document")
	}
	paths := regexp.MustCompile(`(?m)^paths:[ \t]*(?:#.*)?\r?\n((?:[ \t]+[^\n]*\n?|\r?\n|#.*\n?)*)`).FindSubmatch(data)
	if paths == nil {
		t.Fatal("missing OpenAPI paths")
	}
	for _, path := range []string{
		"/ops/v1/actions",
		"/ops/v1/actions/{action_id}/runs",
		"/ops/v1/runs/{run_id}",
		"/ops/v1/runs/{run_id}/logs",
	} {
		key := regexp.MustCompile(`(?m)^[ \t]+["']?` + regexp.QuoteMeta(path) + `["']?[ \t]*:`)
		if !key.Match(paths[1]) {
			t.Errorf("missing path %s", path)
		}
	}
}

func TestGoldenSchemas(t *testing.T) {
	for _, tc := range []struct {
		name    string
		invalid map[string]any
	}{
		{"action_manifest", map[string]any{"service": "../example", "actions": "invalid"}},
		{"trigger_request", map[string]any{"requested_by": false, "idempotency_key": 42}},
		{"run_status", map[string]any{"state": "unknown", "run_id": nil}},
		{"run_logs", map[string]any{"run_id": nil, "lines": "invalid", "truncated": "false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema, err := jsonschema.NewCompiler().Compile(filepath.Join(specDir, "schemas", tc.name+".schema.json"))
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(specDir, "examples", tc.name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var golden map[string]any
			if err := json.Unmarshal(data, &golden); err != nil {
				t.Fatal(err)
			}
			if golden == nil {
				t.Fatal("expected a JSON object")
			}
			if err := schema.Validate(golden); err != nil {
				t.Fatal(err)
			}
			for field, value := range tc.invalid {
				malformed := make(map[string]any, len(golden))
				for key, original := range golden {
					malformed[key] = original
				}
				if value == nil {
					delete(malformed, field)
				} else {
					malformed[field] = value
				}
				if err := schema.Validate(malformed); err == nil {
					t.Errorf("accepted malformed fixture with %s set to %v or omitted", field, value)
				}
			}
		})
	}
}
