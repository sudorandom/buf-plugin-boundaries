// Package boundaries implements a Buf check plugin that enforces import
// boundaries between configured Protobuf package scopes.
package boundaries

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"

	"buf.build/go/bufplugin/check"
	"buf.build/go/bufplugin/check/checkutil"
	"buf.build/go/bufplugin/descriptor"
	"buf.build/go/bufplugin/info"
	"buf.build/go/bufplugin/option"
	"google.golang.org/protobuf/reflect/protoreflect"
	"gopkg.in/yaml.v3"
)

const (
	// RuleID is the lint rule identifier exposed by this plugin.
	RuleID = "PACKAGE_BOUNDARY"

	configOptionKey       = "config"
	requireScopeOptionKey = "require_scope"
	checkWKTOptionKey     = "check_wkt"

	fileDescriptorPackageFieldNumber    int32 = 2
	fileDescriptorDependencyFieldNumber int32 = 3
)

var (
	packageBoundaryRuleSpec = &check.RuleSpec{
		ID:      RuleID,
		Default: true,
		Purpose: "Checks that Protobuf files only import packages allowed by their configured scope.",
		Type:    check.RuleTypeLint,
		Handler: checkutil.NewFileRuleHandler(checkPackageBoundary, checkutil.WithoutImports()),
	}

	// Spec is the bufplugin check specification for buf-plugin-boundaries.
	Spec = &check.Spec{
		Rules: []*check.RuleSpec{
			packageBoundaryRuleSpec,
		},
		Info: &info.Spec{
			Documentation: "Enforces architectural import boundaries between Protobuf package scopes.",
			SPDXLicenseID: "apache-2.0",
			LicenseURL:    "https://github.com/sudorandom/buf-plugin-boundaries/blob/main/LICENSE",
		},
	}

	configCache sync.Map // map[string]*boundaryConfig
)

type boundaryConfig struct {
	Scopes []scopeConfig `yaml:"scopes"`
}

type scopeConfig struct {
	Name      string   `yaml:"name"`
	Match     []string `yaml:"match"`
	Exclude   []string `yaml:"exclude"`
	CanImport []string `yaml:"can_import"`
}

func checkPackageBoundary(
	_ context.Context,
	responseWriter check.ResponseWriter,
	request check.Request,
	fileDescriptor descriptor.FileDescriptor,
) error {
	rawConfig, err := option.GetStringValue(request.Options(), configOptionKey)
	if err != nil {
		return err
	}
	if strings.TrimSpace(rawConfig) == "" {
		return fmt.Errorf("option %q is required for rule %s", configOptionKey, RuleID)
	}
	requireScope, err := option.GetBoolValue(request.Options(), requireScopeOptionKey)
	if err != nil {
		return err
	}
	checkWKT, err := option.GetBoolValue(request.Options(), checkWKTOptionKey)
	if err != nil {
		return err
	}

	cfg, err := loadConfig(rawConfig)
	if err != nil {
		return err
	}

	pf := fileDescriptor.ProtoreflectFileDescriptor()
	srcPkg := string(pf.Package())
	srcScope := cfg.resolveScope(srcPkg)
	if srcScope == nil {
		if requireScope {
			locOpt := check.WithDescriptor(pf)
			if srcPkg != "" {
				locOpt = check.WithFileNameAndSourcePath(
					pf.Path(),
					protoreflect.SourcePath{fileDescriptorPackageFieldNumber},
				)
			}
			responseWriter.AddAnnotation(
				check.WithMessagef("Package %q does not match any configured boundary scope.", srcPkg),
				locOpt,
			)
		}
		return nil
	}

	imports := pf.Imports()
	for i := range imports.Len() {
		imp := imports.Get(i)
		impPkg := string(imp.Package())
		if !checkWKT && isWellKnownType(impPkg, imp.Path()) {
			continue
		}

		dstScope := cfg.resolveScope(impPkg)
		if dstScope == nil || dstScope.Name == srcScope.Name {
			continue
		}
		if slices.Contains(srcScope.CanImport, dstScope.Name) {
			continue
		}

		allowed := "none (same scope only)"
		if len(srcScope.CanImport) > 0 {
			allowed = strings.Join(srcScope.CanImport, ", ")
		}
		responseWriter.AddAnnotation(
			check.WithMessagef(
				"Package %q (scope %q) cannot import %q (package %q, scope %q); allowed scopes: %s.",
				srcPkg,
				srcScope.Name,
				imp.Path(),
				impPkg,
				dstScope.Name,
				allowed,
			),
			check.WithFileNameAndSourcePath(
				pf.Path(),
				protoreflect.SourcePath{fileDescriptorDependencyFieldNumber, int32(i)},
			),
		)
	}
	return nil
}

func loadConfig(raw string) (*boundaryConfig, error) {
	if cached, ok := configCache.Load(raw); ok {
		return cached.(*boundaryConfig), nil
	}
	cfg, err := parseConfig(raw)
	if err != nil {
		return nil, err
	}
	configCache.Store(raw, cfg)
	return cfg, nil
}

func parseConfig(raw string) (*boundaryConfig, error) {
	var cfg boundaryConfig
	dec := yaml.NewDecoder(strings.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse %s config: %w", RuleID, err)
	}
	if len(cfg.Scopes) == 0 {
		return nil, errors.New("config must define at least one scope")
	}

	defined := make(map[string]struct{}, len(cfg.Scopes))
	for _, s := range cfg.Scopes {
		if strings.TrimSpace(s.Name) == "" {
			return nil, errors.New("scope name cannot be empty")
		}
		if _, exists := defined[s.Name]; exists {
			return nil, fmt.Errorf("duplicate scope name %q", s.Name)
		}
		if len(s.Match) == 0 {
			return nil, fmt.Errorf("scope %q must specify at least one match pattern", s.Name)
		}
		for _, pat := range append(slices.Clone(s.Match), s.Exclude...) {
			if err := validatePattern(pat); err != nil {
				return nil, fmt.Errorf("scope %q has invalid pattern %q: %w", s.Name, pat, err)
			}
		}
		defined[s.Name] = struct{}{}
	}

	for _, s := range cfg.Scopes {
		for _, target := range s.CanImport {
			if _, ok := defined[target]; !ok {
				return nil, fmt.Errorf("scope %q references unknown scope %q in can_import", s.Name, target)
			}
		}
	}
	return &cfg, nil
}

func (c *boundaryConfig) resolveScope(pkg string) *scopeConfig {
	for i := range c.Scopes {
		if c.Scopes[i].matches(pkg) {
			return &c.Scopes[i]
		}
	}
	return nil
}

func (s *scopeConfig) matches(pkg string) bool {
	matched := false
	for _, pat := range s.Match {
		if matchPackage(pat, pkg) {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	for _, pat := range s.Exclude {
		if matchPackage(pat, pkg) {
			return false
		}
	}
	return true
}

func validatePattern(pattern string) error {
	if pattern == "" {
		return errors.New("pattern cannot be empty")
	}
	for seg := range strings.SplitSeq(pattern, ".") {
		if seg == "" {
			return errors.New("pattern contains an empty segment")
		}
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return err
		}
	}
	return nil
}

// matchPackage matches a dot-separated Protobuf package against a glob pattern.
// "*" matches within a single segment (via path.Match), and "**" matches zero
// or more whole segments.
func matchPackage(pattern, pkg string) bool {
	if pkg == "" {
		return false
	}
	patParts := strings.Split(pattern, ".")
	pkgParts := strings.Split(pkg, ".")

	dp := make([][]bool, len(patParts)+1)
	for i := range dp {
		dp[i] = make([]bool, len(pkgParts)+1)
	}
	dp[0][0] = true

	for i := 1; i <= len(patParts); i++ {
		if patParts[i-1] == "**" {
			dp[i][0] = dp[i-1][0]
		}
		for j := 1; j <= len(pkgParts); j++ {
			if patParts[i-1] == "**" {
				dp[i][j] = dp[i-1][j] || dp[i][j-1]
			} else if dp[i-1][j-1] {
				matched, err := path.Match(patParts[i-1], pkgParts[j-1])
				dp[i][j] = err == nil && matched
			}
		}
	}
	return dp[len(patParts)][len(pkgParts)]
}

func isWellKnownType(pkg, filePath string) bool {
	return pkg == "google.protobuf" || strings.HasPrefix(filePath, "google/protobuf/")
}
