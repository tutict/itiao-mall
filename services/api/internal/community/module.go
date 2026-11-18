// Package community 是社区图文模块（里程碑 B 的参考模块）。
//
// 里程碑 A 只放**声明**：模块名、capability、子特性清单、路由前缀。
// handler / service / repo / 前端入口都在里程碑 B 补齐。
//
// 为什么声明要先于实现落地：模块化地基的守卫（G2）要拿 registry 的声明
// 与数据库种子对账。若等实现做完再声明，地基在里程碑 A 就是**未被验证**的 ——
// 而"地基看起来能跑"和"地基被证明能承重"是两件事，这个项目已经为后者付过代价。
package community

import "github.com/tutic/itiao-mall/services/api/internal/modules"

// 子特性 key。导出成常量而不是散落字符串：模块内部的每个判断点
// （if features.Danmaku）都要用它，写错一次的后果是那个判断恒为 false，
// 而现象只是"功能没出现"，没有任何报错。
const (
	FeatureReviewRequired = "review_required"
	FeatureComment        = "comment"
	FeatureLike           = "like"
)

type module struct{}

// New 返回社区模块的声明。
func New() modules.Module { return module{} }

func (module) Key() string         { return "community" }
func (module) Capability() string  { return "ext:content_feed" }
func (module) Version() string     { return "1.0.0" }
func (module) DependsOn() []string { return nil }

// RoutePrefix 与 Key 的对应关系由 modules.validate 强制（必须是 /api/v1/<key>）。
func (module) RoutePrefix() string { return "/api/v1/community" }

// Tables 在里程碑 B 建表时填入（形如 community_posts）。
// 现在是空的，于是 G3（表归属守卫）此刻检查的是"没有任何 community_ 表"——
// 一条有意义的反向断言，不是空转。
func (module) Tables() []string { return nil }

func (module) Features() []modules.FeatureSpec {
	return []modules.FeatureSpec{
		{Key: FeatureReviewRequired, Name: "发布需审核",
			Description: "用户发布的图文先进入审核队列", Default: true},
		{Key: FeatureComment, Name: "评论",
			Description: "允许对社区内容评论", Default: true},
		{Key: FeatureLike, Name: "点赞",
			Description: "允许对社区内容点赞", Default: true},
	}
}

// ValidateConfig 目前接受任何配置。
//
// 这是**刻意的中间态**，不是疏漏：此刻没有任何代码读取 community 的 config，
// 所以存什么都不会造成行为差异。里程碑 B 引入第一个配置项时，
// 这里必须同时换成真实 schema —— 那条纪律由
// TestModuleValidateConfig_RejectsUnknownKeys（里程碑 B 补）守住。
// 在那之前，"接受一切"至少比"拒绝一切"更诚实：拒绝会让管理界面的保存按钮
// 对一个还没定义任何配置的模块报错。
func (module) ValidateConfig(map[string]any) error { return nil }

// FrontendManifest 返回 nil：里程碑 A 的社区模块没有前端入口。
//
// 返回 nil 而不是一个指向 /community 的入口，是因为那个路由还不存在 ——
// 给出一个点了就 404 的入口，比不给入口更难排查。
func (module) FrontendManifest() *modules.FrontendEntry { return nil }
