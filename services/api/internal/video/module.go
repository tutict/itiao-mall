// Package video 是短视频导购模块。
//
// 里程碑 A 只放**声明**，同 internal/community 的理由。
// 注意它有里程碑 B 之外的前置依赖：媒体存储抽象（当前契约里没有任何上传端点，
// 商品只有一个 cover_url 字符串）。详见方案 R3。
package video

import "github.com/tutic/itiao-mall/services/api/internal/modules"

const (
	FeatureAutoplay = "autoplay"
	FeatureDanmaku  = "danmaku"
	FeatureComment  = "comment"
)

type module struct{}

func New() modules.Module { return module{} }

func (module) Key() string         { return "video" }
func (module) Capability() string  { return "ext:video_feed" }
func (module) Version() string     { return "1.0.0" }
func (module) DependsOn() []string { return nil }
func (module) RoutePrefix() string { return "/api/v1/video" }

func (module) Tables() []string { return nil }

func (module) Features() []modules.FeatureSpec {
	return []modules.FeatureSpec{
		{Key: FeatureAutoplay, Name: "自动播放",
			Description: "列表内视频自动播放", Default: true},
		// 弹幕默认关：它是强打扰特性，默认关让用户自己选。
		{Key: FeatureDanmaku, Name: "弹幕",
			Description: "允许显示与发送弹幕", Default: false},
		{Key: FeatureComment, Name: "评论",
			Description: "允许对视频评论", Default: true},
	}
}

func (module) ValidateConfig(map[string]any) error { return nil }

func (module) FrontendManifest() *modules.FrontendEntry { return nil }
