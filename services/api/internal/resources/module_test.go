package resources

import (
	"testing"

	"github.com/tutic/itiao-mall/services/api/internal/modules"
)

func TestModuleRegistersWithResourceTablesAndEntry(t *testing.T) {
	mod := New()
	reg, err := modules.NewRegistry(mod)
	if err != nil {
		t.Fatalf("资源模块声明应可注册：%v", err)
	}
	if got := mod.RoutePrefix(); got != "/api/v1/resources" {
		t.Fatalf("RoutePrefix = %q, want /api/v1/resources", got)
	}
	if len(mod.Tables()) < 3 {
		t.Fatalf("资源模块应声明资源、权益与审计表，got %v", mod.Tables())
	}
	entry := mod.FrontendManifest()
	if entry == nil || entry.Route != "/resources" {
		t.Fatalf("资源模块前端入口 = %#v, want /resources", entry)
	}
	if _, ok := reg.Module("resources"); !ok {
		t.Fatal("注册表未收录 resources 模块")
	}
}
