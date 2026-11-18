package httpapi

import (
	"context"

	"github.com/tutic/itiao-mall/services/api/internal/auth"
	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/httpapi/gen"
	"github.com/tutic/itiao-mall/services/api/internal/modules"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

// moduleAdminHandler 实现模块管理的 5 个契约方法。
//
// 单独一个类型而不是并进 coreHandler：模块管理是**核心**的一部分
// （模块全关时它必须可达），但它是与交易链路无关的一条关注线。
// 分开放让 handlers.go 不被它撑大，也让"哪些方法属于模块管理"一眼可辨。
//
// 里程碑 B 起，各业务模块的 handler 也照这个形状各自成包、由 Handler 嵌入。
type moduleAdminHandler struct {
	svc *service.Service
}

func newModuleAdminHandler(svc *service.Service) *moduleAdminHandler {
	return &moduleAdminHandler{svc: svc}
}

// ---------- 用户侧 ----------

// ListVisibleModules 返回按调用方身份解析后的模块清单。
//
// 身份从 context 取而不是从参数取：authGate 已经把 claims 放进来了，
// 再让客户端传一遍"我是谁"等于开一个伪造入口。
// 取不到 claims 就是匿名，按全局状态判定。
func (h *moduleAdminHandler) ListVisibleModules(ctx context.Context, _ gen.ListVisibleModulesRequestObject) (gen.ListVisibleModulesResponseObject, error) {
	scope, subject := "", ""
	if claims, ok := auth.FromContext(ctx); ok {
		scope = modules.ScopeForRole(claims.Role)
		subject = claims.UserID
	}

	views, err := h.svc.VisibleModules(ctx, scope, subject)
	if err != nil {
		return nil, err
	}

	items := make([]gen.ModuleSummary, 0, len(views))
	for _, v := range views {
		items = append(items, toGenModuleSummary(v))
	}
	return gen.ListVisibleModules200JSONResponse{Items: items}, nil
}

// ---------- 管理侧 ----------

func (h *moduleAdminHandler) ListAllModules(ctx context.Context, _ gen.ListAllModulesRequestObject) (gen.ListAllModulesResponseObject, error) {
	views, err := h.svc.AllModules(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]gen.ModuleDetail, 0, len(views))
	for _, v := range views {
		items = append(items, toGenModuleDetail(v))
	}
	return gen.ListAllModules200JSONResponse{Items: items}, nil
}

func (h *moduleAdminHandler) UpdateModule(ctx context.Context, req gen.UpdateModuleRequestObject) (gen.UpdateModuleResponseObject, error) {
	if req.Body == nil {
		return nil, domain.ErrValidation
	}
	view, err := h.svc.UpdateModule(ctx, string(req.ModuleKey), toModuleUpdate(*req.Body))
	if err != nil {
		return nil, err
	}
	return gen.UpdateModule200JSONResponse(toGenModuleDetail(view)), nil
}

func (h *moduleAdminHandler) ListModuleRules(ctx context.Context, req gen.ListModuleRulesRequestObject) (gen.ListModuleRulesResponseObject, error) {
	views, err := h.svc.ModuleRules(ctx, string(req.ModuleKey))
	if err != nil {
		return nil, err
	}
	items := make([]gen.ModuleRule, 0, len(views))
	for _, v := range views {
		items = append(items, toGenModuleRule(v))
	}
	return gen.ListModuleRules200JSONResponse{Items: items}, nil
}

func (h *moduleAdminHandler) ReplaceModuleRules(ctx context.Context, req gen.ReplaceModuleRulesRequestObject) (gen.ReplaceModuleRulesResponseObject, error) {
	if req.Body == nil {
		return nil, domain.ErrValidation
	}
	rules := make([]service.ModuleRuleInput, 0, len(req.Body.Rules))
	for _, r := range req.Body.Rules {
		rules = append(rules, service.ModuleRuleInput{
			Scope:   string(r.Scope),
			Subject: r.Subject,
			State:   string(r.State),
			Note:    derefStr(r.Note),
		})
	}
	views, err := h.svc.ReplaceModuleRules(ctx, string(req.ModuleKey), rules)
	if err != nil {
		return nil, err
	}
	items := make([]gen.ModuleRule, 0, len(views))
	for _, v := range views {
		items = append(items, toGenModuleRule(v))
	}
	return gen.ReplaceModuleRules200JSONResponse{Items: items}, nil
}

// ---------- 传输层转换 ----------
//
// 全部集中在这里而不是散在各方法里：snake_case 的数据库字段与
// 契约的命名约定之间的差异只有一处，改契约时只改一个文件。

func toGenModuleSummary(v service.ModuleView) gen.ModuleSummary {
	out := gen.ModuleSummary{
		Key:        v.Key,
		Capability: v.Capability,
		Name:       v.Name,
		Version:    v.Version,
		Status:     gen.ModuleStatus(v.Status),
		Features:   v.Features,
	}
	// 灰度百分比只在非全量启用时有意义。全量启用时也返回 0 而不是省略：
	// 前端要能区分"没设灰度"和"灰度 0%"，而省略字段让这两件事同形。
	if p := v.RolloutPct; p > 0 {
		out.RolloutPct = &p
	}
	if v.Entry != nil {
		out.Entry = &gen.ModuleEntry{
			Route: v.Entry.Route,
			Label: v.Entry.Label,
			Icon:  strPtr(v.Entry.Icon),
			Order: v.Entry.Order,
		}
	}
	return out
}

func toGenModuleDetail(v service.ModuleAdminView) gen.ModuleDetail {
	feats := make([]gen.ModuleFeatureDetail, 0, len(v.Features))
	for _, f := range v.Features {
		feats = append(feats, gen.ModuleFeatureDetail{
			Key:         f.Key,
			Name:        f.Name,
			Description: strPtr(f.Description),
			Enabled:     f.Enabled,
		})
	}
	cfg := v.Config
	deps := v.DependsOn
	installed := v.InstalledAt
	updated := v.UpdatedAt
	return gen.ModuleDetail{
		Key:         v.Key,
		Capability:  v.Capability,
		Name:        v.Name,
		Description: strPtr(v.Description),
		Version:     v.Version,
		Status:      gen.ModuleStatus(v.Status),
		RolloutPct:  v.RolloutPct,
		Config:      &cfg,
		DependsOn:   &deps,
		Features:    feats,
		RuleCount:   v.RuleCount,
		InstalledAt: &installed,
		EnabledAt:   v.EnabledAt,
		UpdatedAt:   &updated,
	}
}

func toGenModuleRule(v service.ModuleRuleView) gen.ModuleRule {
	return gen.ModuleRule{
		Id:        v.ID,
		ModuleKey: v.ModuleKey,
		Scope:     gen.ModuleScope(v.Scope),
		Subject:   v.Subject,
		State:     gen.ModuleRuleState(v.State),
		Note:      strPtr(v.Note),
		CreatedAt: v.CreatedAt,
		UpdatedAt: v.UpdatedAt,
	}
}

func toModuleUpdate(b gen.UpdateModuleRequest) service.ModuleUpdate {
	upd := service.ModuleUpdate{
		RolloutPct: b.RolloutPct,
	}
	if b.Status != nil {
		s := string(*b.Status)
		upd.Status = &s
	}
	if b.Config != nil {
		upd.Config = *b.Config
	}
	if b.Features != nil {
		for _, f := range *b.Features {
			upd.Features = append(upd.Features, service.ModuleFeatureToggle{
				Key:     f.Key,
				Enabled: f.Enabled,
			})
		}
	}
	return upd
}

// strPtr 把空串转成 nil。契约里这些字段是 omitempty 的，
// 回一个指向空串的指针会让 JSON 里出现 "description":""，
// 而前端要区分"没有描述"和"描述是空的"时只能靠字段在不在。
func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
