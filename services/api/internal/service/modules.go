package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/modules"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

// 模块管理用例。
//
// 这一文件是**核心**的一部分，不属于任何模块：模块全部关闭时，
// 「开启模块」的接口必须依然可达，否则只能改数据库才能恢复。
// 这也是 modules.corePrefixes 把 /api/v1/modules 列入不可占用前缀的原因。

// ---------- 视图类型 ----------
//
// 刻意不复用 gen.* 类型：service 层不应依赖传输层类型
// （与 OrderLineInput 不复用 CreateOrderItem 是同一条规矩）。
// 转换发生在 httpapi 层。

// ModuleView 是面向调用方的模块视图（GET /api/v1/modules）。
type ModuleView struct {
	Key        string
	Capability string
	Name       string
	Version    string
	Status     string
	RolloutPct int
	// Features 是子特性开关的当前值，键为 feature key。
	// 前端据此隐藏对应 UI，不必自己再判一次。
	Features map[string]bool
	Entry    *modules.FrontendEntry
}

// ModuleFeatureView 是管理视角的一个子特性。
type ModuleFeatureView struct {
	Key         string
	Name        string
	Description string
	Enabled     bool
}

// ModuleAdminView 是管理视角的单个模块。
type ModuleAdminView struct {
	Key         string
	Capability  string
	Name        string
	Description string
	Version     string
	Status      string
	RolloutPct  int
	Config      map[string]any
	DependsOn   []string
	Features    []ModuleFeatureView
	RuleCount   int
	InstalledAt time.Time
	EnabledAt   *time.Time
	UpdatedAt   time.Time
}

// ModuleRuleView 是一条分域规则。
type ModuleRuleView struct {
	ID        int64
	ModuleKey string
	Scope     string
	Subject   string
	State     string
	Note      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ModuleUpdate 是一次模块更新。全部字段为 nil / 空表示不改那一项。
type ModuleUpdate struct {
	Status     *string
	RolloutPct *int
	Config     map[string]any
	Features   []ModuleFeatureToggle
}

// ModuleFeatureToggle 要修改的一个子特性。
type ModuleFeatureToggle struct {
	Key     string
	Enabled bool
}

// ModuleRuleInput 是要写入的一条分域规则。
type ModuleRuleInput struct {
	Scope   string
	Subject string
	State   string
	Note    string
}

// ---------- 查询 ----------

// VisibleModules 返回对某个调用方可见的模块。
//
// scope/subject 为空表示匿名调用方，此时只按全局状态判定。
// 模块系统未装配时（registry 为 nil）返回空列表而不是错误 ——
// 那种状态下路由层也不会挂 moduleGate，"没有任何模块"是与之一致的真相。
func (s *Service) VisibleModules(_ context.Context, scope, subject string) ([]ModuleView, error) {
	if s.ModuleRegistry == nil || s.ModuleStore == nil {
		return nil, nil
	}

	out := make([]ModuleView, 0, len(s.ModuleRegistry.Modules()))
	for _, m := range s.ModuleRegistry.Modules() {
		if !s.ModuleStore.Visible(m.Key(), scope, subject) {
			continue
		}
		out = append(out, ModuleView{
			Key:        m.Key(),
			Capability: m.Capability(),
			Name:       s.ModuleStore.Name(m.Key()),
			Version:    m.Version(),
			Status:     s.ModuleStore.Status(m.Key()),
			RolloutPct: s.ModuleStore.RolloutPct(m.Key()),
			Features:   s.ModuleStore.FeaturesOf(m.Key()),
			Entry:      m.FrontendManifest(),
		})
	}
	return out, nil
}

// AllModules 返回管理视角的全部模块，按 key 排序。
//
// 由**数据库驱动**而不是注册表驱动：滚动发布时，新二进制里没有的旧模块行
// 依然要能出现在列表里（否则运营没法把它关掉）。注册表与数据库的一致性
// 由 TestModuleRegistry_MatchesContractAndTable 在测试期保证。
func (s *Service) AllModules(ctx context.Context) ([]ModuleAdminView, error) {
	views, err := s.moduleAdminViews(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ModuleAdminView, 0, len(views))
	for _, v := range views {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// ModuleRules 列出某个模块的分域规则。
func (s *Service) ModuleRules(ctx context.Context, key string) ([]ModuleRuleView, error) {
	// 与 UpdateModule / ReplaceModuleRules 保持同一形态：模块系统未装配时
	// 返回错误而不是解引用 nil。管理面那几个端点在契约里是无条件注册的，
	// 少了这道守卫的话，一个没装配模块系统的部署会在 /admin/modules/* 上
	// panic（被 Recoverer 接成 500），而现象与"权限坏了"难以区分。
	if s.ModuleRegistry == nil || s.ModuleStore == nil {
		return nil, fmt.Errorf("模块系统未装配")
	}
	if _, ok := s.ModuleRegistry.Module(key); !ok {
		return nil, domain.ErrNotFound
	}
	rows, err := s.Q.ListModuleRulesByModule(ctx, key)
	if err != nil {
		return nil, err
	}
	out := make([]ModuleRuleView, 0, len(rows))
	for _, r := range rows {
		out = append(out, toRuleView(r))
	}
	return out, nil
}

// ---------- 变更 ----------

// UpdateModule 启用/关闭模块、调灰度、改配置、改子特性。
func (s *Service) UpdateModule(ctx context.Context, key string, upd ModuleUpdate) (ModuleAdminView, error) {
	if s.ModuleRegistry == nil || s.ModuleStore == nil {
		return ModuleAdminView{}, fmt.Errorf("模块系统未装配")
	}
	mod, ok := s.ModuleRegistry.Module(key)
	if !ok {
		return ModuleAdminView{}, domain.ErrNotFound
	}
	row, err := s.Q.GetModuleByKey(ctx, key)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ModuleAdminView{}, domain.ErrNotFound
		}
		return ModuleAdminView{}, err
	}

	if err := s.validateModuleUpdate(mod, upd); err != nil {
		return ModuleAdminView{}, err
	}
	if err := s.checkStatusChange(ctx, mod, key, row.Status, upd.Status); err != nil {
		return ModuleAdminView{}, err
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return ModuleAdminView{}, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	if upd.Status != nil {
		if err := q.SetModuleStatus(ctx, repo.SetModuleStatusParams{
			Status: *upd.Status, Key: key,
		}); err != nil {
			return ModuleAdminView{}, err
		}
	}
	if upd.RolloutPct != nil {
		if err := q.SetModuleRolloutPct(ctx, repo.SetModuleRolloutPctParams{
			RolloutPct: int16(*upd.RolloutPct), Key: key,
		}); err != nil {
			return ModuleAdminView{}, err
		}
	}
	if upd.Config != nil {
		raw, err := json.Marshal(upd.Config)
		if err != nil {
			return ModuleAdminView{}, domain.ErrValidation
		}
		if err := q.SetModuleConfig(ctx, repo.SetModuleConfigParams{
			Config: raw, Key: key,
		}); err != nil {
			return ModuleAdminView{}, err
		}
	}
	for _, f := range upd.Features {
		spec, ok := featureSpec(mod, f.Key)
		if !ok {
			// validateModuleUpdate 已经挡过，这里是纵深防御。
			return ModuleAdminView{}, domain.UserFacingf(
				fmt.Sprintf("未知的子特性 %s", f.Key), domain.ErrValidation)
		}
		if err := q.UpsertModuleFeature(ctx, repo.UpsertModuleFeatureParams{
			ModuleKey:   key,
			FeatureKey:  f.Key,
			Name:        spec.Name,
			Description: spec.Description,
			Enabled:     f.Enabled,
			Config:      []byte(`{}`),
		}); err != nil {
			return ModuleAdminView{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		// 同 capability 并发启用：应用层的前置检查有竞态，最终由数据库的
		// 部分唯一索引裁决。走到这里说明另一个管理员刚刚赢了这一拍。
		if isUniqueViolation(err) {
			other, _ := s.Q.GetEnabledModuleByCapability(ctx, mod.Capability())
			return ModuleAdminView{}, domain.UserFacingf(
				fmt.Sprintf("同一能力的模块「%s」刚刚被启用，请稍后重试", moduleNameOf(other, key)),
				domain.ErrConflict)
		}
		return ModuleAdminView{}, err
	}

	s.publishModuleChange(ctx)

	views, err := s.moduleAdminViews(ctx)
	if err != nil {
		return ModuleAdminView{}, err
	}
	return views[key], nil
}

// ReplaceModuleRules 整体替换某个模块的分域规则。
//
// 整体替换而不是逐条 diff：diff 会出现"删了又插回同一条"的中间态，
// 而那个中间态在并发下会被另一个请求读到，表现为规则时有时无。
func (s *Service) ReplaceModuleRules(ctx context.Context, key string, rules []ModuleRuleInput) ([]ModuleRuleView, error) {
	if s.ModuleRegistry == nil || s.ModuleStore == nil {
		return nil, fmt.Errorf("模块系统未装配")
	}
	if _, ok := s.ModuleRegistry.Module(key); !ok {
		return nil, domain.ErrNotFound
	}
	for i, r := range rules {
		if r.Scope != modules.ScopeUser && r.Scope != modules.ScopeMerchant {
			return nil, domain.UserFacingf(
				fmt.Sprintf("第 %d 条规则的 scope 必须是 user 或 merchant", i+1), domain.ErrValidation)
		}
		if r.State != modules.StatusEnabled && r.State != modules.StatusDisabled {
			return nil, domain.UserFacingf(
				fmt.Sprintf("第 %d 条规则的 state 必须是 ENABLED 或 DISABLED", i+1), domain.ErrValidation)
		}
		if _, err := uuid.Parse(r.Subject); err != nil {
			// 只校验**格式**，不查库确认这个用户真的存在。
			//
			// 查库的代价：批量导入几百条规则时就是几百次查询；
			// 而收益只是防拼写错误。更要紧的是"为还没注册的用户预留规则"
			// 是真实需求（上线当天就要放行一批邀请用户），查库会把它堵死。
			// 拼错的后果是一条永不命中的死规则 —— 无害，且 note 字段可追溯。
			return nil, domain.UserFacingf(
				fmt.Sprintf("第 %d 条规则的 subject 不是合法的 UUID", i+1), domain.ErrValidation)
		}
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	if err := q.DeleteModuleRulesByModule(ctx, key); err != nil {
		return nil, err
	}
	for i, r := range rules {
		if err := q.InsertModuleRule(ctx, repo.InsertModuleRuleParams{
			ModuleKey: key,
			Scope:     r.Scope,
			Subject:   r.Subject,
			State:     r.State,
			Note:      r.Note,
		}); err != nil {
			// 同一 subject 在同一批里出现两次：唯一索引挡下。
			if isUniqueViolation(err) {
				return nil, domain.UserFacingf(
					fmt.Sprintf("第 %d 条规则与前面的规则作用于同一个对象", i+1),
					domain.ErrConflict)
			}
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	s.publishModuleChange(ctx)

	rows, err := s.Q.ListModuleRulesByModule(ctx, key)
	if err != nil {
		return nil, err
	}
	out := make([]ModuleRuleView, 0, len(rows))
	for _, r := range rows {
		out = append(out, toRuleView(r))
	}
	return out, nil
}

// ---------- 内部 ----------

// validateModuleUpdate 校验与模块声明有关的部分（与当前状态无关）。
func (s *Service) validateModuleUpdate(mod modules.Module, upd ModuleUpdate) error {
	if upd.RolloutPct != nil {
		p := *upd.RolloutPct
		if p < 0 || p > 100 {
			return domain.UserFacingf(
				fmt.Sprintf("灰度百分比必须在 0 到 100 之间（当前 %d）", p), domain.ErrValidation)
		}
	}
	if upd.Config != nil {
		if err := mod.ValidateConfig(upd.Config); err != nil {
			// config 的语义只有模块自己懂，所以错误文案也由它给。
			// 但必须包一层 UserFacing，否则 WriteProblem 只会回固定标题，
			// 运营看到"请求无效"而不知道哪儿无效。
			return domain.UserFacingf(err.Error(), domain.ErrValidation)
		}
	}
	if len(upd.Features) > 0 {
		seen := map[string]bool{}
		for _, f := range upd.Features {
			if _, ok := featureSpec(mod, f.Key); !ok {
				return domain.UserFacingf(
					fmt.Sprintf("模块未声明子特性 %s", f.Key), domain.ErrValidation)
			}
			if seen[f.Key] {
				return domain.UserFacingf(
					fmt.Sprintf("子特性 %s 在一次请求里出现了两次", f.Key), domain.ErrValidation)
			}
			seen[f.Key] = true
		}
	}
	return nil
}

// checkStatusChange 校验状态变更的前置条件。
//
// 两类冲突都回 409 而不是直接写下去让数据库报错：运营需要知道
// "要先关掉谁"，而不是看到一条唯一约束违规。
func (s *Service) checkStatusChange(ctx context.Context, mod modules.Module, key, current string, next *string) error {
	if next == nil || *next == current {
		return nil
	}

	switch *next {
	case modules.StatusEnabled:
		// 依赖必须已启用。用全局状态而不是 Visible —— 后者叠加了白名单与灰度，
		// 一个被个别用户放行的依赖模块会让这里误判为"已启用"，
		// 于是得到一个只有个别人能用的半开状态。
		for _, dep := range mod.DependsOn() {
			if s.ModuleStore.Status(dep) != modules.StatusEnabled {
				return domain.UserFacingf(
					fmt.Sprintf("它依赖的模块 %s 尚未启用，请先启用 %s", dep, dep),
					domain.ErrConflict)
			}
		}
		// 同 capability 不能有两个同时启用。这里是快路径（给个好文案），
		// 并发下的最终裁决在数据库部分唯一索引（见 UpdateModule 的提交分支）。
		other, err := s.Q.GetEnabledModuleByCapability(ctx, mod.Capability())
		if err == nil && other.Key != key {
			return domain.UserFacingf(
				fmt.Sprintf("同一能力的模块「%s」已启用，请先关闭它", other.Name),
				domain.ErrConflict)
		}

	case modules.StatusDisabled, modules.StatusDeprecated:
		// 不能把别人正依赖的模块关掉。扫注册表而不是扫数据库：
		// "谁依赖谁"是编译期事实，写在模块的 DependsOn() 里。
		for _, m := range s.ModuleRegistry.Modules() {
			if m.Key() == key {
				continue
			}
			for _, dep := range m.DependsOn() {
				if dep == key && s.ModuleStore.Status(m.Key()) == modules.StatusEnabled {
					return domain.UserFacingf(
						fmt.Sprintf("模块 %s 正在依赖它，请先关闭 %s", m.Key(), m.Key()),
						domain.ErrConflict)
				}
			}
		}

	default:
		return domain.UserFacingf(
			fmt.Sprintf("未知的模块状态 %s", *next), domain.ErrValidation)
	}
	return nil
}

// publishModuleChange 广播一次变更，并让本实例立即重载。
//
// 两步都要：广播通知其它实例（秒级跟上），本实例直接重载是为了
// 紧接着的 gate 判定立刻用上新状态 —— 只靠广播的话，
// 本条请求之后的几个请求仍会读到旧快照。
//
// 广播失败不阻断主流程：状态已经落库，最坏是其它实例晚 30s（TTL）跟上。
func (s *Service) publishModuleChange(ctx context.Context) {
	if err := modules.Publish(ctx, s.Redis); err != nil {
		s.Logger().Warn("模块变更广播失败（其它实例将等待 TTL 兜底）", slog.Any("err", err))
	}
	if s.ModuleStore != nil {
		if err := s.ModuleStore.Reload(ctx); err != nil {
			s.Logger().Warn("模块变更后本实例重载失败", slog.Any("err", err))
		}
	}
}

// moduleAdminViews 一次性读出管理视角需要的全部数据。
//
// 三次全量查询而不是按模块逐个查：模块表只有几行，
// 而三次查询对管理端点完全可接受（它不在请求热路径上）。
// 少一条"按模块查特性"的 SQL，也少一处需要维护的生成物。
func (s *Service) moduleAdminViews(ctx context.Context) (map[string]ModuleAdminView, error) {
	mods, err := s.Q.ListAllModules(ctx)
	if err != nil {
		return nil, err
	}
	feats, err := s.Q.ListAllModuleFeatures(ctx)
	if err != nil {
		return nil, err
	}
	rules, err := s.Q.ListAllModuleRules(ctx)
	if err != nil {
		return nil, err
	}

	ruleCnt := make(map[string]int, len(mods))
	for _, r := range rules {
		ruleCnt[r.ModuleKey]++
	}
	featsByMod := make(map[string][]repo.ModuleFeature, len(mods))
	for _, f := range feats {
		featsByMod[f.ModuleKey] = append(featsByMod[f.ModuleKey], f)
	}

	out := make(map[string]ModuleAdminView, len(mods))
	for _, m := range mods {
		// 特性顺序按**注册表的声明顺序**而不是数据库的字典序：
		// 模块自己最清楚哪个特性更常用，管理界面该跟它的意图走。
		// 注册表里没有的模块（滚动发布时的旧行）退回数据库顺序。
		declared := map[string]bool{}
		if mod, ok := s.ModuleRegistry.Module(m.Key); ok {
			for _, spec := range mod.Features() {
				declared[spec.Key] = true
			}
		}
		rows := featsByMod[m.Key]
		sort.SliceStable(rows, func(i, j int) bool {
			di, dj := declared[rows[i].FeatureKey], declared[rows[j].FeatureKey]
			if di != dj {
				return di // 已声明的排在前面
			}
			return rows[i].FeatureKey < rows[j].FeatureKey
		})

		views := make([]ModuleFeatureView, 0, len(rows))
		for _, f := range rows {
			views = append(views, ModuleFeatureView{
				Key:         f.FeatureKey,
				Name:        f.Name,
				Description: f.Description,
				Enabled:     f.Enabled,
			})
		}

		out[m.Key] = ModuleAdminView{
			Key:         m.Key,
			Capability:  m.Capability,
			Name:        m.Name,
			Description: m.Description,
			Version:     m.Version,
			Status:      m.Status,
			RolloutPct:  int(m.RolloutPct),
			Config:      decodeConfig(m.Config),
			DependsOn:   m.DependsOn,
			Features:    views,
			RuleCount:   ruleCnt[m.Key],
			InstalledAt: pgTime(m.InstalledAt),
			EnabledAt:   pgTimePtr(m.EnabledAt),
			UpdatedAt:   pgTime(m.UpdatedAt),
		}
	}
	return out, nil
}

// ---------- 小工具 ----------

func toRuleView(r repo.ModuleRule) ModuleRuleView {
	return ModuleRuleView{
		ID:        r.ID,
		ModuleKey: r.ModuleKey,
		Scope:     r.Scope,
		Subject:   r.Subject,
		State:     r.State,
		Note:      r.Note,
		CreatedAt: pgTime(r.CreatedAt),
		UpdatedAt: pgTime(r.UpdatedAt),
	}
}

// moduleNameOf 取"另一个已启用模块"的展示名，用于 409 文案。
// 拿不到名字时退回 key —— 运营至少知道该去关哪个。
func moduleNameOf(other repo.GetEnabledModuleByCapabilityRow, fallback string) string {
	if other.Name != "" {
		return other.Name
	}
	return fallback
}

func featureSpec(mod modules.Module, key string) (modules.FeatureSpec, bool) {
	for _, f := range mod.Features() {
		if f.Key == key {
			return f, true
		}
	}
	return modules.FeatureSpec{}, false
}

// decodeConfig 解析模块配置。解析失败返回空 map 而不是错误：
// 配置是模块自己的事，核心读不懂它不该让整个列表 500。
// 而"读不懂"本身会被模块自己的 ValidateConfig 在下次写入时挡住。
func decodeConfig(raw []byte) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}
