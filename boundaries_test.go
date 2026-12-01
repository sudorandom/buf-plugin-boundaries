package boundaries

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"buf.build/go/bufplugin/check"
	"buf.build/go/bufplugin/check/checktest"
)

func TestSpec(t *testing.T) {
	checktest.SpecTest(t, Spec)
}

func TestMatchPackage(t *testing.T) {
	tests := []struct {
		pattern string
		pkg     string
		want    bool
	}{
		{"acme.common.**", "acme.common", true},
		{"acme.common.**", "acme.common.v1", true},
		{"acme.common.**", "acme.common.money.v1", true},
		{"acme.common.**", "acme.commoner.v1", false},
		{"acme.*.v*", "acme.billing.v1", true},
		{"acme.*.v*", "acme.billing.v2beta1", true},
		{"acme.*.v*", "acme.billing.admin.v1", false},
		{"**.*internal*.**", "acme.billing.v1internal", true},
		{"**.*internal*.**", "acme.internal.billing.v1", true},
		{"**.*internal*.**", "internal", true},
		{"**.*internal*.**", "acme.billing.v1", false},
		{"**.experimental.**", "acme.api.v1.experimental", true},
		{"**.experimental.**", "acme.api.experimental.v1", true},
		{"**.experimental.**", "acme.api.v1", false},
		{"**", "anything.at.all.v1", true},
		{"**", "", false},
	}

	for _, tc := range tests {
		if got := matchPackage(tc.pattern, tc.pkg); got != tc.want {
			t.Errorf("matchPackage(%q, %q) = %v, want %v", tc.pattern, tc.pkg, got, tc.want)
		}
	}
}

func TestResolveScopeOrder(t *testing.T) {
	cfg, err := parseConfig(`
scopes:
  - name: common
    match: ["acme.common.**"]
  - name: private
    match: ["**.*internal*.**"]
    can_import: ["public", "common"]
  - name: public
    match: ["acme.*.v*"]
    exclude: ["acme.legacy.**"]
    can_import: ["common"]
  - name: other
    match: ["**"]
    can_import: ["common"]
`)
	if err != nil {
		t.Fatalf("parseConfig failed: %v", err)
	}

	cases := map[string]string{
		"acme.common.v1":          "common",
		"acme.billing.v1internal": "private",
		"acme.billing.v1":         "public",
		"acme.legacy.v1":          "other",
		"thirdparty.foo.v1":       "other",
	}
	for pkg, want := range cases {
		got := cfg.resolveScope(pkg)
		if got == nil || got.Name != want {
			t.Fatalf("resolveScope(%q) = %v, want %q", pkg, got, want)
		}
	}
}

func TestParseConfigValidation(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{
			name:    "empty scopes",
			raw:     `scopes: []`,
			wantErr: "at least one scope",
		},
		{
			name: "unknown yaml field",
			raw: `
scopes:
  - name: mobile
    match: ["acme.mobile.**"]
    can_imports: ["common"]
`,
			wantErr: "can_imports",
		},
		{
			name: "empty scope name",
			raw: `
scopes:
  - name: "  "
    match: ["acme.**"]
`,
			wantErr: "scope name cannot be empty",
		},
		{
			name: "duplicate scope name",
			raw: `
scopes:
  - name: common
    match: ["acme.common.**"]
  - name: common
    match: ["acme.types.**"]
`,
			wantErr: `duplicate scope name "common"`,
		},
		{
			name: "missing match patterns",
			raw: `
scopes:
  - name: common
`,
			wantErr: "at least one match pattern",
		},
		{
			name: "empty pattern",
			raw: `
scopes:
  - name: common
    match: [""]
`,
			wantErr: "pattern cannot be empty",
		},
		{
			name: "empty segment in pattern",
			raw: `
scopes:
  - name: common
    match: ["acme..v1"]
`,
			wantErr: "empty segment",
		},
		{
			name: "bad glob syntax",
			raw: `
scopes:
  - name: common
    match: ["acme.[unclosed"]
`,
			wantErr: "invalid pattern",
		},
		{
			name: "unknown can_import target",
			raw: `
scopes:
  - name: mobile
    match: ["acme.mobile.**"]
    can_import: ["commn"]
`,
			wantErr: `unknown scope "commn"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseConfig(tc.raw)
			if err == nil {
				t.Fatalf("parseConfig() succeeded, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("parseConfig() error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestCheckClean(t *testing.T) {
	checktest.CheckTest{
		Spec: Spec,
		Request: &checktest.RequestSpec{
			Files: &checktest.ProtoFileSpec{
				DirPaths: []string{"testdata/clean/proto"},
				FilePaths: []string{
					"shop/shared/v1/ids.proto",
					"shop/orders/v1/order.proto",
					"shop/orders/v1/order_service.proto",
					"shop/gateway/v1/gateway.proto",
				},
			},
			Options: map[string]any{
				"require_scope": true,
				"config": `
scopes:
  - name: shared
    match: ["shop.shared.**"]
  - name: domain
    match: ["shop.orders.**", "shop.inventory.**"]
    can_import: ["shared"]
  - name: gateway
    match: ["shop.gateway.**"]
    can_import: ["domain", "shared"]
`,
			},
		},
		ExpectedAnnotations: nil,
	}.Run(t)
}

func TestCheckLayered(t *testing.T) {
	checktest.CheckTest{
		Spec: Spec,
		Request: &checktest.RequestSpec{
			Files: &checktest.ProtoFileSpec{
				DirPaths: []string{"testdata/layered/proto"},
				FilePaths: []string{
					"acme/billing/v1/invoice.proto",
					"acme/billing/v1internal/ledger.proto",
					"acme/common/v1/bad_common.proto",
					"acme/common/v1/money.proto",
					"acme/desktop/v1/workspace.proto",
					"acme/mobile/v1/home.proto",
					"acme/public/v1/catalog.proto",
					"acme/types/v1/pagination.proto",
				},
			},
			Options: map[string]any{
				"config": `
scopes:
  - name: common
    match: ["acme.common.**", "acme.types.**"]
  - name: private
    match: ["**.*internal*.**", "acme.private.**"]
    can_import: ["public", "common"]
  - name: mobile
    match: ["acme.mobile.**"]
    can_import: ["public", "common"]
  - name: desktop
    match: ["acme.desktop.**"]
    can_import: ["public", "common"]
  - name: public
    match: ["acme.public.**", "acme.*.v*"]
    can_import: ["common"]
  - name: other
    match: ["**"]
    can_import: ["public", "common"]
`,
			},
		},
		ExpectedAnnotations: []checktest.ExpectedAnnotation{
			{
				RuleID:  RuleID,
				Message: `Package "acme.billing.v1" (scope "public") cannot import "acme/billing/v1internal/ledger.proto" (package "acme.billing.v1internal", scope "private"); allowed scopes: common.`,
				FileLocation: &checktest.ExpectedFileLocation{
					FileName:    "acme/billing/v1/invoice.proto",
					StartLine:   4,
					StartColumn: 0,
					EndLine:     4,
					EndColumn:   46,
				},
			},
			{
				RuleID:  RuleID,
				Message: `Package "acme.common.v1" (scope "common") cannot import "acme/public/v1/catalog.proto" (package "acme.public.v1", scope "public"); allowed scopes: none (same scope only).`,
				FileLocation: &checktest.ExpectedFileLocation{
					FileName:    "acme/common/v1/bad_common.proto",
					StartLine:   4,
					StartColumn: 0,
					EndLine:     4,
					EndColumn:   38,
				},
			},
			{
				RuleID:  RuleID,
				Message: `Package "acme.mobile.v1" (scope "mobile") cannot import "acme/billing/v1internal/ledger.proto" (package "acme.billing.v1internal", scope "private"); allowed scopes: public, common.`,
				FileLocation: &checktest.ExpectedFileLocation{
					FileName:    "acme/mobile/v1/home.proto",
					StartLine:   4,
					StartColumn: 0,
					EndLine:     4,
					EndColumn:   46,
				},
			},
			{
				RuleID:  RuleID,
				Message: `Package "acme.mobile.v1" (scope "mobile") cannot import "acme/desktop/v1/workspace.proto" (package "acme.desktop.v1", scope "desktop"); allowed scopes: public, common.`,
				FileLocation: &checktest.ExpectedFileLocation{
					FileName:    "acme/mobile/v1/home.proto",
					StartLine:   5,
					StartColumn: 0,
					EndLine:     5,
					EndColumn:   41,
				},
			},
		},
	}.Run(t)
}

func TestCheckRequireScopeAndExclude(t *testing.T) {
	checktest.CheckTest{
		Spec: Spec,
		Request: &checktest.RequestSpec{
			Files: &checktest.ProtoFileSpec{
				DirPaths: []string{
					"testdata/require_scope/proto",
					"testdata/require_scope/vendor",
				},
				FilePaths: []string{
					"acme/api/v1/public_api.proto",
					"acme/api/v1/experimental/lab.proto",
					"acme/legacy/v1/old.proto",
				},
			},
			Options: map[string]any{
				"require_scope": true,
				"config": `
scopes:
  - name: api
    match: ["acme.api.**"]
    exclude: ["**.experimental.**"]
`,
			},
		},
		ExpectedAnnotations: []checktest.ExpectedAnnotation{
			{
				RuleID:  RuleID,
				Message: `Package "acme.api.v1.experimental" does not match any configured boundary scope.`,
				FileLocation: &checktest.ExpectedFileLocation{
					FileName:    "acme/api/v1/experimental/lab.proto",
					StartLine:   2,
					StartColumn: 0,
					EndLine:     2,
					EndColumn:   33,
				},
			},
			{
				RuleID:  RuleID,
				Message: `Package "acme.legacy.v1" does not match any configured boundary scope.`,
				FileLocation: &checktest.ExpectedFileLocation{
					FileName:    "acme/legacy/v1/old.proto",
					StartLine:   2,
					StartColumn: 0,
					EndLine:     2,
					EndColumn:   23,
				},
			},
		},
	}.Run(t)
}

func TestCheckWKT(t *testing.T) {
	checktest.CheckTest{
		Spec: Spec,
		Request: &checktest.RequestSpec{
			Files: &checktest.ProtoFileSpec{
				DirPaths: []string{"testdata/layered/proto"},
				FilePaths: []string{
					"acme/common/v1/money.proto",
				},
			},
			Options: map[string]any{
				"check_wkt": true,
				"config": `
scopes:
  - name: common
    match: ["acme.common.**"]
  - name: other
    match: ["**"]
`,
			},
		},
		ExpectedAnnotations: []checktest.ExpectedAnnotation{
			{
				RuleID:  RuleID,
				Message: `Package "acme.common.v1" (scope "common") cannot import "google/protobuf/timestamp.proto" (package "google.protobuf", scope "other"); allowed scopes: none (same scope only).`,
				FileLocation: &checktest.ExpectedFileLocation{
					FileName:    "acme/common/v1/money.proto",
					StartLine:   4,
					StartColumn: 0,
					EndLine:     4,
					EndColumn:   41,
				},
			},
		},
	}.Run(t)
}

func TestCheckMissingConfigOption(t *testing.T) {
	client, err := check.NewClientForSpec(Spec)
	if err != nil {
		t.Fatalf("NewClientForSpec: %v", err)
	}
	req, err := (&checktest.RequestSpec{
		Files: &checktest.ProtoFileSpec{
			DirPaths:  []string{"testdata/clean/proto"},
			FilePaths: []string{"shop/shared/v1/ids.proto"},
		},
	}).ToRequest(t.Context())
	if err != nil {
		t.Fatalf("ToRequest: %v", err)
	}
	_, err = client.Check(t.Context(), req)
	if err == nil {
		t.Fatal("expected error when config option is missing, got nil")
	}
	if !strings.Contains(err.Error(), `option "config" is required`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

type bufLintAnnotation struct {
	Path        string `json:"path"`
	StartLine   int    `json:"start_line"`
	StartColumn int    `json:"start_column"`
	Type        string `json:"type"`
	Message     string `json:"message"`
}

func TestBufLintEndToEnd(t *testing.T) {
	bufBin, err := exec.LookPath("buf")
	if err != nil {
		t.Skip("buf binary not found in PATH")
	}

	binDir := t.TempDir()
	pluginBin := filepath.Join(binDir, "buf-plugin-boundaries")
	buildCmd := exec.CommandContext(t.Context(), "go", "build", "-o", pluginBin, "./cmd/buf-plugin-boundaries")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build plugin failed: %v\n%s", err, out)
	}

	env := append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	t.Run("clean", func(t *testing.T) {
		annotations, exitCode := runBufLint(t, bufBin, "testdata/clean", env)
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d; annotations=%+v", exitCode, annotations)
		}
		if len(annotations) != 0 {
			t.Fatalf("expected 0 annotations, got %+v", annotations)
		}
	})

	t.Run("layered", func(t *testing.T) {
		annotations, exitCode := runBufLint(t, bufBin, "testdata/layered", env)
		if exitCode == 0 {
			t.Fatal("expected non-zero exit code for layered violations")
		}

		want := []bufLintAnnotation{
			{
				Path:        "proto/acme/billing/v1/invoice.proto",
				StartLine:   5,
				StartColumn: 1,
				Type:        RuleID,
				Message:     `Package "acme.billing.v1" (scope "public") cannot import "acme/billing/v1internal/ledger.proto" (package "acme.billing.v1internal", scope "private"); allowed scopes: common.`,
			},
			{
				Path:        "proto/acme/common/v1/bad_common.proto",
				StartLine:   5,
				StartColumn: 1,
				Type:        RuleID,
				Message:     `Package "acme.common.v1" (scope "common") cannot import "acme/public/v1/catalog.proto" (package "acme.public.v1", scope "public"); allowed scopes: none (same scope only).`,
			},
			{
				Path:        "proto/acme/mobile/v1/home.proto",
				StartLine:   5,
				StartColumn: 1,
				Type:        RuleID,
				Message:     `Package "acme.mobile.v1" (scope "mobile") cannot import "acme/billing/v1internal/ledger.proto" (package "acme.billing.v1internal", scope "private"); allowed scopes: public, common.`,
			},
			{
				Path:        "proto/acme/mobile/v1/home.proto",
				StartLine:   6,
				StartColumn: 1,
				Type:        RuleID,
				Message:     `Package "acme.mobile.v1" (scope "mobile") cannot import "acme/desktop/v1/workspace.proto" (package "acme.desktop.v1", scope "desktop"); allowed scopes: public, common.`,
			},
		}
		if !slices.Equal(annotations, want) {
			t.Fatalf("buf lint annotations mismatch:\ngot:  %+v\nwant: %+v", annotations, want)
		}
	})

	t.Run("require_scope", func(t *testing.T) {
		annotations, exitCode := runBufLint(t, bufBin, "testdata/require_scope", env)
		if exitCode == 0 {
			t.Fatal("expected non-zero exit code for require_scope violations")
		}

		want := []bufLintAnnotation{
			{
				Path:        "proto/acme/api/v1/experimental/lab.proto",
				StartLine:   3,
				StartColumn: 1,
				Type:        RuleID,
				Message:     `Package "acme.api.v1.experimental" does not match any configured boundary scope.`,
			},
			{
				Path:        "proto/acme/legacy/v1/old.proto",
				StartLine:   3,
				StartColumn: 1,
				Type:        RuleID,
				Message:     `Package "acme.legacy.v1" does not match any configured boundary scope.`,
			},
		}
		if !slices.Equal(annotations, want) {
			t.Fatalf("buf lint annotations mismatch:\ngot:  %+v\nwant: %+v", annotations, want)
		}
	})
}

func runBufLint(t *testing.T, bufBin, dir string, env []string) ([]bufLintAnnotation, int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bufBin, "lint", "--error-format=json")
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	exitCode := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("failed to run buf lint in %s: %v", dir, err)
		}
		exitCode = exitErr.ExitCode()
	}

	if stderr.Len() > 0 && stdout.Len() == 0 {
		t.Fatalf("buf lint in %s wrote to stderr: %s", dir, stderr.String())
	}

	var annotations []bufLintAnnotation
	for line := range strings.SplitSeq(strings.TrimSpace(stdout.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ann bufLintAnnotation
		if err := json.Unmarshal([]byte(line), &ann); err != nil {
			t.Fatalf("unmarshal buf lint output %q: %v (stderr: %s)", line, err, stderr.String())
		}
		annotations = append(annotations, ann)
	}
	return annotations, exitCode
}
