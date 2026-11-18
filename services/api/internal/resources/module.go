// Package resources implements the digital-download resource module.
package resources

import "github.com/tutic/itiao-mall/services/api/internal/modules"

type module struct{}

func New() modules.Module { return module{} }

func (module) Key() string         { return "resources" }
func (module) Capability() string  { return "ext:digital_resources" }
func (module) Version() string     { return "1.0.0" }
func (module) DependsOn() []string { return nil }
func (module) RoutePrefix() string { return "/api/v1/resources" }
func (module) Tables() []string {
	return []string{
		"resources_items",
		"resources_scan_jobs",
		"resources_entitlements",
		"resources_download_tickets",
		"resources_download_audit",
	}
}

func (module) Features() []modules.FeatureSpec { return nil }

func (module) ValidateConfig(map[string]any) error { return nil }

func (module) FrontendManifest() *modules.FrontendEntry {
	return &modules.FrontendEntry{Route: "/resources", Label: "资源库", Icon: "download", Order: 20}
}
