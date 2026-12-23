package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/tutic/itiao-mall/services/api/internal/service"
)

// S4：匿名公开评价列表的条目（PublicProductReview）不得包含 order_item_id 等内部业务主键；
// 创建评价响应 / 订单详情用的 ProductReview 仍必须带 order_item_id（正控制）。
func TestPublicProductReviewJSONOmitsInternalOrderItemID(t *testing.T) {
	itemID := uuid.NewString()
	view := service.ReviewView{
		ID:          uuid.NewString(),
		OrderItemID: itemID, // 即使 service 层误填了，公开转换也不能把它带出去
		ProductID:   uuid.NewString(),
		Rating:      5,
		Content:     "很好用",
		SkuName:     "默认规格",
		CreatedAt:   time.Unix(0, 0).UTC(),
	}

	publicRaw, err := json.Marshal(toGenPublicProductReview(view))
	if err != nil {
		t.Fatalf("序列化公开评价失败: %v", err)
	}
	if strings.Contains(string(publicRaw), "order_item_id") || strings.Contains(string(publicRaw), itemID) {
		t.Fatalf("公开评价 JSON 泄露了内部明细主键: %s", publicRaw)
	}
	var fields map[string]any
	if err := json.Unmarshal(publicRaw, &fields); err != nil {
		t.Fatalf("解析公开评价 JSON 失败: %v", err)
	}
	for _, key := range []string{"id", "product_id", "rating", "content", "sku_name", "created_at"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("公开评价缺少字段 %q: %s", key, publicRaw)
		}
	}

	// 正控制：订单侧评价（创建响应 / 订单详情）必须仍带 order_item_id，否则前端无法按明细标记已评。
	orderRaw, err := json.Marshal(toGenProductReview(view))
	if err != nil {
		t.Fatalf("序列化订单评价失败: %v", err)
	}
	if !strings.Contains(string(orderRaw), "order_item_id") || !strings.Contains(string(orderRaw), itemID) {
		t.Fatalf("订单侧评价丢了 order_item_id: %s", orderRaw)
	}
}
