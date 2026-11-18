// Package modules_test 是模块系统的**外部**测试包。
//
// 为什么必须是 _test 后缀而不是和 registry_test.go 同在 package modules：
// 这里的用例要 import internal/community 与 internal/video —— 也就是要拿
// **真实的**注册表去对账。而那两个包自己 import internal/modules，
// 放进同一个包就是导入环。Go 的 external test package 正是为这个场景留的口子。
//
// 分工：
//   - package modules（registry_test.go / store_test.go）测不变量本身，用假模块；
//   - package modules_test（本文件）测"真模块 + 真契约 + 真数据库"四者对得上。
//
// 本文件的结构刻意分成两半：
//   - reconcile* 是**返回 findings 的纯函数**，不调 t.Errorf；
//   - Test* 只负责把 findings 翻成测试结论。
//
// 这个拆分不是为了好看：变异验证（TestReconcile_Catches*）需要
// "制造一份坏数据、看 reconcile 报出什么"。如果 reconcile 自己直接调
// t.Fatalf，那它只能在真数据上跑，而变异验证也就不可能做了 ——
// 于是这条守卫永远是"看起来验过了"。
package modules_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tutic/itiao-mall/services/api/internal/community"
	"github.com/tutic/itiao-mall/services/api/internal/modules"
	"github.com/tutic/itiao-mall/services/api/internal/platform/postgres"
	"github.com/tutic/itiao-mall/services/api/internal/resources"
	"github.com/tutic/itiao-mall/services/api/internal/video"
)

// realSpecPath 从 internal/modules 往上四级到仓库根。
// services/api/internal/modules -> internal -> services/api -> 仓库根
const realSpecPath = "../../../../docs/openapi/openapi.yaml"

// ---------- 契约解析 ----------

// specTaggedRoute 是一条带 tag 的契约端点。
type specTaggedRoute struct {
	path string
	tag  string
}

// parseSpecTags 用极简文本解析取出两样东西：tags 段声明的全部 tag，
// 以及每条端点自己挂的 tag。
//
// 刻意不引 yaml 库（理由同 httpapi 的 parseSpecRoutes：为测试把 indirect
// 依赖提成直接依赖要动 go.mod 与锁文件，代价不成比例）。
//
// 只支持行内形式 `tags: [a, b]`。本契约全部是这种写法；一旦有人改成
// 多行 YAML 列表，这里会静默少解析 —— 兜底在 assertSpecParsesSomething 的
// 下限断言（路由数会掉下来），以及在 TestReconcile_CatchesContractMutation 里
// 对"坏契约"的正向期望（少解析就抓不到坏 tag，那条测试会红）。
func parseSpecTags(t *testing.T, specPath string) (declared []string, routes []specTaggedRoute) {
	t.Helper()

	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("读不到契约文件 %s: %v\n（守卫读不到真源时必须报错，不能跳过 —— 跳过等于没有守卫）", specPath, err)
	}

	section := "" // "" | "tags" | "paths"
	curPath := ""
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, " \t\r")

		switch {
		case line == "tags:":
			section = "tags"
			continue
		case line == "paths:":
			section = "paths"
			continue
		case len(line) > 0 && line[0] != ' ' && line[0] != '-':
			// 顶层其它段（openapi/info/servers/components/...）
			section = ""
			continue
		}

		switch section {
		case "tags":
			// 形如 "  - name: auth"
			trimmed := strings.TrimSpace(line)
			if i := strings.Index(trimmed, "- name:"); i >= 0 {
				if name := strings.TrimSpace(trimmed[i+len("- name:"):]); name != "" {
					declared = append(declared, name)
				}
			}
		case "paths":
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "/") && strings.HasSuffix(trimmed, ":") {
				// 形如 "  /api/v1/products:" —— 路径键
				curPath = strings.TrimSuffix(trimmed, ":")
				continue
			}
			if strings.HasPrefix(trimmed, "tags:") {
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "tags:"))
				if strings.HasPrefix(rest, "[") {
					inner := strings.TrimSuffix(strings.TrimPrefix(rest, "["), "]")
					for _, tg := range strings.Split(inner, ",") {
						if tg = strings.TrimSpace(tg); tg != "" {
							routes = append(routes, specTaggedRoute{path: curPath, tag: tg})
						}
					}
				}
			}
		}
	}
	return declared, routes
}

// ---------- querier：让 reconcile 既能接连接池也能接事务 ----------

// querier 是 reconcile 需要的全部数据库能力。
// *pgxpool.Pool 与 pgx.Tx 都满足它 —— 后者是变异验证的关键：
// 坏数据只活在一个事务里，回滚即消失，真库一个字节都不会被改。
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// ---------- reconcile：纯函数，返回全部问题 ----------

// reconcileContractOnly 是 G2 的契约半边（方向一 + 方向二）。
//
// 单独拆出来是为了契约变异验证不需要数据库 —— 坏契约写在临时文件里，
// 配一个 nil querier 就能跑。若它埋在 reconcileContractAndTables 里，
// 那条测试就得连库，而"制造坏契约"这件事本身与库无关。
func reconcileContractOnly(t *testing.T, reg *modules.Registry, specPath string) []string {
	t.Helper()

	declared, routes := parseSpecTags(t, specPath)
	var problems []string

	// ---- 方向一：契约路径的归属 ----
	//
	// 每条路径要么属于某个已注册模块（此时 tag 必须等于该模块 key），
	// 要么属于核心（此时不许挂在模块 key 下，前缀也不许被模块罩住）。
	//
	// 抓的具体事故：社区接口写成 /api/v1/community/posts 但 tag 成 products，
	// 于是它在管理界面里归到商品那边，而 moduleGate 罩住的路径和文档说的
	// 不是同一片。
	for _, rt := range routes {
		if m, ok := reg.ModuleForPath(rt.path); ok {
			if rt.tag != m.Key() {
				problems = append(problems, fmt.Sprintf(
					"契约路径 %s 属于模块 %s，但 tag 是 %q（应为 %q）",
					rt.path, m.Key(), rt.tag, m.Key()))
			}
			continue
		}
		for _, m := range reg.Modules() {
			if rt.tag == m.Key() {
				problems = append(problems, fmt.Sprintf(
					"契约路径 %s 不属于任何模块，却 tag 成了模块 %q（模块一关它会跟着 404）",
					rt.path, rt.tag))
			}
		}
		// 模块前缀也不许罩住任何核心路径。
		// 与 validate 里的核心前缀清单是两道独立的闸：前者是静态名单，
		// 会漏掉新增的核心前缀；这里从契约真源现算。
		for _, m := range reg.Modules() {
			if modules.IsUnderPrefix(rt.path, m.RoutePrefix()) {
				problems = append(problems, fmt.Sprintf(
					"模块 %s 的前缀 %s 罩住了核心路径 %s（模块一关它会 404）",
					m.Key(), m.RoutePrefix(), rt.path))
			}
		}
	}

	// ---- 方向二：声明的 tag 必须被用到 ----
	//
	// 声明了却没有任何端点挂它 = 死 tag。对模块来说这就是
	// "契约说有个 community 分组，但一个接口都没有"—— 前端会等一个
	// 永远不来的分组。
	usedTags := map[string]bool{}
	for _, rt := range routes {
		usedTags[rt.tag] = true
	}
	for _, tg := range declared {
		if !usedTags[tg] {
			problems = append(problems, fmt.Sprintf("契约声明了 tag %q，但没有任何端点使用它", tg))
		}
	}

	return problems
}

// reconcileContractAndTables 是 G2 守卫的本体：契约半边 + 数据库半边。
//
// 四个方向各自抓一种具体的静默失败：
//
//	方向一  契约路径归属   路径在模块前缀下但 tag 不是该模块 key
//	方向二  声明的 tag     声明了却没有任何端点挂它（死 tag）
//	方向三  注册表→modules 表   模块注册了却没有种子行（永远不可见且无报错）
//	方向四  注册表→module_features 表   子特性集合不相等（恒 false / 死开关）
//
// 返回人类可读的问题清单；空清单表示对账通过。
func reconcileContractAndTables(t *testing.T, reg *modules.Registry, specPath string, q querier) []string {
	t.Helper()
	ctx := context.Background()

	problems := reconcileContractOnly(t, reg, specPath)

	// ---- 方向三：注册表 → modules 表 ----
	//
	// 最重要的一条：新模块在 Go 里注册了，但种子行忘了加。
	// 后果是模块永远不可见、管理界面里根本没有它，而**没有任何报错** ——
	// Store 加载到一份没有它的快照，行为与"模块被关掉"完全一致。
	type dbModule struct{ key, capability, name, version string }
	rows, err := q.Query(ctx, `SELECT key, capability, name, version FROM modules ORDER BY key`)
	if err != nil {
		t.Fatalf("查询 modules 表失败: %v", err)
	}
	dbMods := map[string]dbModule{}
	for rows.Next() {
		var m dbModule
		if err := rows.Scan(&m.key, &m.capability, &m.name, &m.version); err != nil {
			t.Fatalf("扫描 modules 行失败: %v", err)
		}
		dbMods[m.key] = m
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("遍历 modules 行失败: %v", err)
	}
	rows.Close()

	for _, m := range reg.Modules() {
		db, ok := dbMods[m.Key()]
		if !ok {
			problems = append(problems, fmt.Sprintf(
				"模块 %s 已在 Go 注册表里，但 modules 表没有对应种子行 —— "+
					"它会永远不可见且没有任何报错。去 db/migrations 里补种子。", m.Key()))
			continue
		}
		if db.capability != m.Capability() {
			problems = append(problems, fmt.Sprintf("模块 %s 的 capability 不一致：注册表 %q vs 数据库 %q",
				m.Key(), m.Capability(), db.capability))
		}
		if db.version != m.Version() {
			problems = append(problems, fmt.Sprintf("模块 %s 的 version 不一致：注册表 %q vs 数据库 %q",
				m.Key(), m.Version(), db.version))
		}
		if db.name == "" {
			problems = append(problems, fmt.Sprintf("模块 %s 的 name 为空：管理界面会显示一个空标题", m.Key()))
		}
	}

	// 反方向：数据库里有、注册表里没有的行。滚动发布期间这是正常的
	// （新二进制的模块行先于代码上线），所以只记录不判失败 ——
	// 但要在日志里留名，否则"删了模块忘删种子"会静默腐烂。
	for key := range dbMods {
		if _, ok := reg.Module(key); !ok {
			t.Logf("注意：modules 表有行 %q 不在本二进制的注册表里（滚动发布期间属正常）", key)
		}
	}

	// ---- 方向四：注册表 → module_features 表 ----
	//
	// 子特性集合必须**恰好**相等，两个方向都不能差：
	//   少一行 → FeatureEnabled 恒 false，功能不显示且无报错；
	//   多一行 → 数据库里躺着一个模块代码再也不读的开关，运营以为它能用。
	frows, err := q.Query(ctx, `SELECT module_key, feature_key FROM module_features ORDER BY module_key, feature_key`)
	if err != nil {
		t.Fatalf("查询 module_features 表失败: %v", err)
	}
	dbFeats := map[string]map[string]bool{}
	for frows.Next() {
		var mk, fk string
		if err := frows.Scan(&mk, &fk); err != nil {
			t.Fatalf("扫描 module_features 行失败: %v", err)
		}
		if dbFeats[mk] == nil {
			dbFeats[mk] = map[string]bool{}
		}
		dbFeats[mk][fk] = true
	}
	if err := frows.Err(); err != nil {
		t.Fatalf("遍历 module_features 行失败: %v", err)
	}
	frows.Close()

	for _, m := range reg.Modules() {
		want := map[string]bool{}
		for _, f := range m.Features() {
			want[f.Key] = true
		}
		got := dbFeats[m.Key()]

		for fk := range want {
			if !got[fk] {
				problems = append(problems, fmt.Sprintf(
					"模块 %s 声明了子特性 %q，但 module_features 表里没有这一行 —— "+
						"FeatureEnabled 会恒为 false，功能不显示且无报错", m.Key(), fk))
			}
		}
		for fk := range got {
			if !want[fk] {
				problems = append(problems, fmt.Sprintf(
					"module_features 表里有模块 %s 的子特性 %q，但注册表没声明它 —— "+
						"数据库里躺着一个模块代码从不读取的开关", m.Key(), fk))
			}
		}
	}

	// 反向：module_features 引用了 modules 表里没有的模块（外键挡住，正常不可能）。
	for mk := range dbFeats {
		if _, ok := dbMods[mk]; !ok {
			problems = append(problems, fmt.Sprintf("module_features 表引用了不存在的模块 %q", mk))
		}
	}

	return problems
}

// ---------- 夹具 ----------

func newTestPool(t *testing.T) *pgxpool.Pool {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 DATABASE_URL（check-all.sh 会在这种情况下直接判定失败）")
	}
	pool, err := postgres.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("连接数据库失败: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// realRegistry 构造**真实**的注册表 —— 与 cmd/api/main.go 里的那份保持一致。
func realRegistry(t *testing.T) *modules.Registry {
	t.Helper()
	reg, err := modules.NewRegistry(community.New(), video.New(), resources.New())
	if err != nil {
		t.Fatalf("真实注册表构造失败: %v", err)
	}
	return reg
}

// ---------- G3：表归属 ----------

// reconcileTableOwnership 校验"schema 里的表"与"模块声明的表"互为镜像。
//
// 两个方向，各自抓一种失败：
//
//	schema → registry  出现了一张 community_xxx 表，但模块没声明它。
//	                   后果：卸载/禁用模块时漏删数据，而且这张表
//	                   在任何模块文档里都找不到。
//	registry → schema  模块声明了 community_posts，但表不存在。
//	                   后果：里程碑 B 一上线就是 500，而不是一个清晰的报错。
//
// 这条守卫存在的根本原因：模块化最容易出现的腐败不是"加了模块没登记"，
// 而是"某个模块偷偷建了一张不带前缀的表"（比如复用 users 表存社区用户），
// 于是模块的边界在数据层被无声地拆掉了。
func reconcileTableOwnership(t *testing.T, reg *modules.Registry, q querier) []string {
	t.Helper()
	ctx := context.Background()

	rows, err := q.Query(ctx, `
		SELECT table_name FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatalf("查询表清单失败: %v", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("扫描表名失败: %v", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("遍历表清单失败: %v", err)
	}
	rows.Close()

	var problems []string

	// schema → registry
	declared := map[string]bool{} // "moduleKey\x00tableName"
	for _, m := range reg.Modules() {
		for _, tb := range m.Tables() {
			declared[m.Key()+"\x00"+tb] = true
		}
	}
	for _, tb := range tables {
		for _, m := range reg.Modules() {
			// 前缀匹配必须按段边界：community_posts 属于 community，
			// 而 communityx_posts 不属于（没有这种模块，但规则要写对）。
			if strings.HasPrefix(tb, m.Key()+"_") {
				if !declared[m.Key()+"\x00"+tb] {
					problems = append(problems, fmt.Sprintf(
						"schema 里有表 %q，但模块 %s 没有声明它（Tables() 里补上，或把表改名）",
						tb, m.Key()))
				}
			}
		}
	}

	// registry → schema
	existing := map[string]bool{}
	for _, tb := range tables {
		existing[tb] = true
	}
	for _, m := range reg.Modules() {
		for _, tb := range m.Tables() {
			if !existing[tb] {
				problems = append(problems, fmt.Sprintf(
					"模块 %s 声明了表 %q，但 schema 里没有它", m.Key(), tb))
			}
		}
	}

	return problems
}

func TestModuleTables_Ownership(t *testing.T) {
	pool := newTestPool(t)
	reg := realRegistry(t)

	// 里程碑 A 两个模块都还没建表，所以此刻这条守卫查的是
	// "schema 里没有任何 community_* / video_* 表"—— 一条有意义的反向断言，
	// 不是空转。等里程碑 B 建了表，两个方向才同时有数据可查。
	problems := reconcileTableOwnership(t, reg, pool)
	for _, p := range problems {
		t.Errorf("表归属对账失败：%s", p)
	}
}

// TestReconcile_CatchesTableOwnershipMutation 是 G3 的变异验证。
//
// 坏表建在事务里、用完回滚，真库一个字节都不会被改。
// 这也是本项目唯一一处"建真表来验证守卫"的地方 —— 之所以允许，
// 是因为它活不过一个 ROLLBACK。
func TestReconcile_CatchesTableOwnershipMutation(t *testing.T) {
	pool := newTestPool(t)
	reg := realRegistry(t)
	ctx := context.Background()

	cases := []struct {
		name   string
		ddl    string
		expect string
	}{
		{
			// 典型腐败：某模块绕过 Tables() 声明直接建表。
			name:   "建一张模块没声明的表",
			ddl:    `CREATE TABLE community_probe_tmp (id integer PRIMARY KEY)`,
			expect: "没有声明它",
		},
		{
			// 段边界：communityx_ 不属于 community，不该被算成越界。
			// 这条是正向控制 —— 只有"该拒的拒了"没有"该放的放了"，
			// 掩码写宽（把 HasPrefix 写成 Contains）时全部用例都会绿。
			name:   "建一张段边界不同的合法表",
			ddl:    `CREATE TABLE communityx_probe_tmp (id integer PRIMARY KEY)`,
			expect: "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatalf("开启事务失败: %v", err)
			}
			defer func() { _ = tx.Rollback(ctx) }()

			if _, err := tx.Exec(ctx, c.ddl); err != nil {
				t.Fatalf("建表失败: %v\nDDL: %s", err, c.ddl)
			}

			problems := reconcileTableOwnership(t, reg, tx)

			if c.expect == "" {
				// 正向控制：这条必须**不**被报。
				if len(problems) > 0 {
					t.Fatalf("段边界不同的合法表被误报为越界：\n  %s",
						strings.Join(problems, "\n  "))
				}
				return
			}
			if len(problems) == 0 {
				t.Fatalf("制造了「%s」，却一条都没报 —— 守卫没有牙", c.name)
			}
			var hit bool
			for _, p := range problems {
				if strings.Contains(p, c.expect) {
					hit = true
					break
				}
			}
			if !hit {
				t.Fatalf("制造了「%s」，期望看到含 %q 的报错，实际报的是：\n  %s",
					c.name, c.expect, strings.Join(problems, "\n  "))
			}
		})
	}
}

// TestReconcile_CatchesRegistryToSchemaMutation 盯 registry → schema 方向。
//
// 用一个临时的假模块（真注册表之外的）来验证：声明了不存在的表要被报出来。
// 之所以不能用 community（它的 Tables() 是空的）：给空清单的模块
// 造不出一条"声明了但不存在的表"。
func TestReconcile_CatchesRegistryToSchemaMutation(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()

	// 直接构造一个只含假模块的注册表。它通过 validate 的前提是
	// key/前缀自洽、表名带 key_ 前缀。
	reg, err := modules.NewRegistry(fakeTablesModule{
		key:    "probe",
		tables: []string{"probe_exists", "probe_missing"},
	})
	if err != nil {
		t.Fatalf("构造假注册表失败: %v", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `CREATE TABLE probe_exists (id integer PRIMARY KEY)`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}

	problems := reconcileTableOwnership(t, reg, tx)
	var hit bool
	for _, p := range problems {
		if strings.Contains(p, "probe_missing") && strings.Contains(p, "schema 里没有它") {
			hit = true
			break
		}
	}
	if !hit {
		t.Fatalf("声明了不存在的表却没被报出来：\n  %s", strings.Join(problems, "\n  "))
	}
	// 正向控制：存在的那张表不该被报。
	for _, p := range problems {
		if strings.Contains(p, "probe_exists") {
			t.Errorf("已存在的表被误报：%s", p)
		}
	}
}

// fakeTablesModule 是只带 Tables() 的测试替身，供 G3 的
// registry → schema 方向变异使用。
type fakeTablesModule struct {
	key    string
	tables []string
}

func (m fakeTablesModule) Key() string                         { return m.key }
func (m fakeTablesModule) Capability() string                  { return "ext:" + m.key }
func (m fakeTablesModule) Version() string                     { return "1.0.0" }
func (m fakeTablesModule) DependsOn() []string                 { return nil }
func (m fakeTablesModule) Tables() []string                    { return m.tables }
func (m fakeTablesModule) RoutePrefix() string                 { return "/api/v1/" + m.key }
func (m fakeTablesModule) Features() []modules.FeatureSpec     { return nil }
func (m fakeTablesModule) ValidateConfig(map[string]any) error { return nil }
func (m fakeTablesModule) FrontendManifest() *modules.FrontendEntry {
	return nil
}

// assertSpecParsesSomething 是解析器的下限断言。
//
// 没有它，行匹配哪天失效会让 routes 变成空数组，于是方向一/二全部"通过"
// —— 守卫**真空变绿**。这一类失败比没有守卫更坏，因为它带着"已验证"的外观。
func assertSpecParsesSomething(t *testing.T, specPath string) {
	t.Helper()
	declared, routes := parseSpecTags(t, specPath)
	if len(declared) < 5 {
		t.Fatalf("只从契约解析出 %d 个 tag，解析器可能已失效 —— 此守卫会因此变成真空通过", len(declared))
	}
	if len(routes) < 10 {
		t.Fatalf("只从契约解析出 %d 条端点，解析器可能已失效 —— 此守卫会因此变成真空通过", len(routes))
	}
}

// ---------- G2：真契约 + 真注册表 + 真库 ----------

func TestModuleRegistry_MatchesContractAndTable(t *testing.T) {
	pool := newTestPool(t)
	reg := realRegistry(t)

	assertSpecParsesSomething(t, realSpecPath)

	problems := reconcileContractAndTables(t, reg, realSpecPath, pool)
	for _, p := range problems {
		t.Errorf("对账失败：%s", p)
	}
}

// TestRealRegistry_MatchesMainWiring 盯的是"对账用的注册表"本身。
//
// 这条不是多余的：G2 的全部说服力来自"我拿的是真注册表"。
// 若将来 main.go 加了第三个模块而这里忘了加，G2 会**继续全绿** ——
// 它只对账自己知道的那几个模块。那种失败比没有守卫更坏。
func TestRealRegistry_MatchesMainWiring(t *testing.T) {
	raw, err := os.ReadFile("../../../../services/api/cmd/api/main.go")
	if err != nil {
		t.Fatalf("读不到 main.go: %v", err)
	}
	src := string(raw)

	if !strings.Contains(src, "modules.NewRegistry(") {
		t.Fatalf("main.go 里找不到 modules.NewRegistry( —— 注册表构造方式变了，这条守卫需要同步更新")
	}

	reg := realRegistry(t)
	for _, m := range reg.Modules() {
		// 用 import 路径而不是 New() 调用点：import 路径可以从 key 推出来，
		// 而"这个包有没有被引进来"才是这里要问的问题。
		pkg := "internal/" + m.Key()
		if !strings.Contains(src, pkg) {
			t.Errorf("main.go 没有 import %s，但注册表里有模块 %q —— "+
				"G2 用的注册表与生产用的不是同一个", pkg, m.Key())
		}
	}
}

// ---------- 变异验证：证明 G2 真的有牙 ----------

// TestReconcile_CatchesMutation 是本文件最重要的一条。
//
// 项目纪律：没有做过变异验证的守卫等于没有。上面那条 TestModuleRegistry_*
// 全绿，只说明"当前数据是好的"，不说明"数据坏掉时它报得出来"。
// 这里逐个制造已知的坏数据，逐条断言 reconcile **确实**报出来了。
//
// 数据库变异全部在事务里做、用完回滚 —— 真库一个字节都不会被改。

type dbMutation struct {
	name   string
	do     func(t *testing.T, ctx context.Context, tx pgx.Tx)
	expect string // 期望 findings 里出现的子串
}

func TestReconcile_CatchesMutation(t *testing.T) {
	pool := newTestPool(t)
	reg := realRegistry(t)

	mutations := []dbMutation{
		{
			// 最常见的疏漏：新模块注册了，种子行忘了加。
			name: "删掉 community 的 modules 种子行",
			do: func(t *testing.T, ctx context.Context, tx pgx.Tx) {
				mustExec(t, ctx, tx, `DELETE FROM modules WHERE key = 'community'`)
			},
			expect: "没有对应种子行",
		},
		{
			// 改 capability：注册表说 ext:content_feed，库里说别的。
			// 后果是"同一 capability 只能启用一个"这条约束失去依据。
			name: "篡改 community 的 capability",
			do: func(t *testing.T, ctx context.Context, tx pgx.Tx) {
				mustExec(t, ctx, tx, `UPDATE modules SET capability = 'ext:WRONG' WHERE key = 'community'`)
			},
			expect: "capability 不一致",
		},
		{
			name: "篡改 community 的 version",
			do: func(t *testing.T, ctx context.Context, tx pgx.Tx) {
				mustExec(t, ctx, tx, `UPDATE modules SET version = '9.9.9' WHERE key = 'community'`)
			},
			expect: "version 不一致",
		},
		{
			// 子特性少一行：FeatureEnabled 恒 false，功能不显示且无报错。
			name: "删掉 community 的 like 子特性行",
			do: func(t *testing.T, ctx context.Context, tx pgx.Tx) {
				mustExec(t, ctx, tx,
					`DELETE FROM module_features WHERE module_key = 'community' AND feature_key = 'like'`)
			},
			expect: "声明了子特性 \"like\"",
		},
		{
			// 子特性多一行：数据库里躺着一个模块代码从不读取的开关。
			name: "插入注册表没声明的子特性",
			do: func(t *testing.T, ctx context.Context, tx pgx.Tx) {
				mustExec(t, ctx, tx,
					`INSERT INTO module_features (module_key, feature_key, name) VALUES ('video', 'ghost', '幽灵开关')`)
			},
			expect: "但注册表没声明它",
		},
	}

	ctx := context.Background()
	for _, mut := range mutations {
		t.Run(mut.name, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatalf("开启事务失败: %v", err)
			}
			// 无论断言结果如何都回滚：坏数据不许活过这个子测试。
			defer func() { _ = tx.Rollback(ctx) }()

			mut.do(t, ctx, tx)

			problems := reconcileContractAndTables(t, reg, realSpecPath, tx)
			if len(problems) == 0 {
				t.Fatalf("制造了「%s」，reconcile 却一条都没报 —— 守卫没有牙", mut.name)
			}
			var hit bool
			for _, p := range problems {
				if strings.Contains(p, mut.expect) {
					hit = true
					break
				}
			}
			if !hit {
				t.Fatalf("制造了「%s」，期望看到含 %q 的报错，实际报的是：\n  %s",
					mut.name, mut.expect, strings.Join(problems, "\n  "))
			}
		})
	}
}

// TestReconcile_CatchesContractMutation 是契约侧的变异验证。
// 坏契约写在 t.TempDir() 的临时文件里，仓库中的 openapi.yaml 一个字节都不动。
func TestReconcile_CatchesContractMutation(t *testing.T) {
	reg := realRegistry(t)

	raw, err := os.ReadFile(realSpecPath)
	if err != nil {
		t.Fatalf("读不到契约: %v", err)
	}
	base := string(raw)

	cases := []struct {
		name    string
		rewrite func(string) string
		expect  string
	}{
		{
			// 社区接口 tag 成 products：它在管理界面归到商品那边，
			// 而 moduleGate 罩住的路径和文档说的不是同一片。
			name: "模块路径 tag 成核心 tag",
			rewrite: func(s string) string {
				return strings.Replace(s,
					"  /api/v1/products:\n    get:\n      operationId: listProducts\n",
					"  /api/v1/community/posts:\n    get:\n      operationId: listCommunityPosts\n", 1)
			},
			expect: "tag 是",
		},
		{
			// 核心路径 tag 成模块 key：模块一关，这条核心接口跟着 404。
			name: "核心路径 tag 成模块 key",
			rewrite: func(s string) string {
				return strings.Replace(s,
					"      tags: [products]", "      tags: [community]", 1)
			},
			expect: "却 tag 成了模块",
		},
		{
			// 声明了却没人用的死 tag。
			name: "死 tag",
			rewrite: func(s string) string {
				return strings.Replace(s,
					"  - name: modules\n    description: 模块化（模块开关与分域规则，属核心）",
					"  - name: ghost_tag\n    description: 幽灵分组\n"+
						"  - name: modules\n    description: 模块化（模块开关与分域规则，属核心）", 1)
			},
			expect: "没有任何端点使用它",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.rewrite(base)
			if got == base {
				t.Fatalf("变异没有改动任何内容（锚点没匹配上）—— " +
					"这条用例证明的是契约文件变了，不是守卫有牙")
			}
			path := writeTempSpec(t, got)

			problems := reconcileContractOnly(t, reg, path)
			if len(problems) == 0 {
				t.Fatalf("制造了「%s」，却一条都没报 —— 守卫没有牙", c.name)
			}
			var hit bool
			for _, p := range problems {
				if strings.Contains(p, c.expect) {
					hit = true
					break
				}
			}
			if !hit {
				t.Fatalf("制造了「%s」，期望看到含 %q 的报错，实际报的是：\n  %s",
					c.name, c.expect, strings.Join(problems, "\n  "))
			}
		})
	}
}

// ---------- 小工具 ----------

func mustExec(t *testing.T, ctx context.Context, tx pgx.Tx, sql string) {
	t.Helper()
	if _, err := tx.Exec(ctx, sql); err != nil {
		t.Fatalf("执行变异 SQL 失败: %v\nSQL: %s", err, sql)
	}
}

func writeTempSpec(t *testing.T, content string) string {
	t.Helper()
	path := t.TempDir() + "/openapi.yaml"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写临时契约失败: %v", err)
	}
	return path
}
