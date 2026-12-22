package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/service"
)

// P0-7 地址簿与收货链路。
//
// 这些用例钉住的不变量：
//  1. 默认地址唯一，且"有地址的用户一定恰好有一个默认地址"（新用户第一条自动默认、
//     设默认先清旧默认、删除默认后自动提升）。
//  2. 跨用户访问地址一律 ErrNotFound（404，不泄露存在性）。
//  3. 实物订单无地址被拒（400），且库存一丁点都不动；数字资源订单不需要地址。
//  4. 下单把地址快照进订单；之后修改/删除地址簿不影响历史订单。
//  5. 每用户地址数上限 20。

func addressInputFor(name, phone, region, detail string) service.AddressInput {
	return service.AddressInput{RecipientName: name, Phone: phone, Region: region, Detail: detail}
}

func TestAddress_CRUDDefaultAndIsolation(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	userA := insertUser(t, pool, "user")
	userB := insertUser(t, pool, "user")

	// 第一条地址即使不传 is_default 也自动成为默认。
	first, err := svc.CreateAddress(ctx, userA, addressInputFor("张三", "13800138000", "北京市朝阳区", "建国路 1 号"))
	if err != nil {
		t.Fatalf("新增第一条地址失败: %v", err)
	}
	if !first.IsDefault {
		t.Fatal("第一条地址应自动成为默认地址")
	}

	// 显式 is_default=true 会取消原默认地址，且默认地址始终只有一个。
	inB := addressInputFor("李四", "13900139000", "上海市浦东新区", "世纪大道 2 号")
	inB.IsDefault = true
	second, err := svc.CreateAddress(ctx, userA, inB)
	if err != nil {
		t.Fatalf("新增第二条地址失败: %v", err)
	}
	if !second.IsDefault {
		t.Fatal("显式 is_default=true 的新地址应为默认")
	}
	list, err := svc.ListAddresses(ctx, userA)
	if err != nil {
		t.Fatalf("查询地址列表失败: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("地址数 = %d，want 2", len(list))
	}
	if list[0].ID != second.ID || !list[0].IsDefault {
		t.Fatalf("列表应把默认地址排在最前，实际首条 id=%s is_default=%v", list[0].ID, list[0].IsDefault)
	}
	defaults := 0
	for _, a := range list {
		if a.IsDefault {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("默认地址应恰好 1 条，实际 %d", defaults)
	}

	// 修改地址不改变默认标记；跨用户修改一律 404。
	updated, err := svc.UpdateAddress(ctx, userA, first.ID, addressInputFor("张三改", "13800138001", "北京市海淀区", "中关村 3 号"))
	if err != nil {
		t.Fatalf("修改地址失败: %v", err)
	}
	if updated.RecipientName != "张三改" || updated.Phone != "13800138001" || updated.Region != "北京市海淀区" || updated.Detail != "中关村 3 号" {
		t.Fatalf("修改地址字段未生效: %+v", updated)
	}
	if updated.IsDefault {
		t.Fatal("修改地址不应把非默认地址变成默认")
	}
	if _, err := svc.UpdateAddress(ctx, userB, first.ID, addressInputFor("越权", "13800138002", "", "越权地址")); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("跨用户修改地址错误 = %v，want ErrNotFound", err)
	}
	if _, err := svc.SetDefaultAddress(ctx, userB, first.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("跨用户设默认错误 = %v，want ErrNotFound", err)
	}
	if err := svc.DeleteAddress(ctx, userB, first.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("跨用户删除地址错误 = %v，want ErrNotFound", err)
	}

	// 设默认：旧默认取消，新默认生效。
	if got, err := svc.SetDefaultAddress(ctx, userA, first.ID); err != nil || !got.IsDefault {
		t.Fatalf("设默认失败: is_default=%v err=%v", got.IsDefault, err)
	}
	list, _ = svc.ListAddresses(ctx, userA)
	for _, a := range list {
		want := a.ID == first.ID
		if a.IsDefault != want {
			t.Fatalf("设默认后地址 %s is_default=%v，want %v", a.ID, a.IsDefault, want)
		}
	}

	// 删除默认地址：剩余地址中最新一条自动提升为默认。
	if err := svc.DeleteAddress(ctx, userA, first.ID); err != nil {
		t.Fatalf("删除默认地址失败: %v", err)
	}
	list, _ = svc.ListAddresses(ctx, userA)
	if len(list) != 1 || list[0].ID != second.ID || !list[0].IsDefault {
		t.Fatalf("删除默认地址后应只剩 second 且自动成为默认，实际 %+v", list)
	}

	// 删除非默认地址不影响默认地址。
	if err := svc.DeleteAddress(ctx, userA, second.ID); err != nil {
		t.Fatalf("删除唯一的默认地址失败: %v", err)
	}
	list, _ = svc.ListAddresses(ctx, userA)
	if len(list) != 0 {
		t.Fatalf("删空后应无地址，实际 %d 条", len(list))
	}

	// 每用户最多 20 条：第 21 条返回 ErrConflict（409）。
	userC := insertUser(t, pool, "user")
	for i := 0; i < 20; i++ {
		if _, err := svc.CreateAddress(ctx, userC, addressInputFor("限额", "13800138000", "", "地址 "+strings.Repeat("x", i+1))); err != nil {
			t.Fatalf("第 %d 条地址创建失败: %v", i+1, err)
		}
	}
	if _, err := svc.CreateAddress(ctx, userC, addressInputFor("限额", "13800138000", "", "第 21 条")); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("第 21 条地址错误 = %v，want ErrConflict", err)
	}
	// 跨用户列表互不可见。
	if other, _ := svc.ListAddresses(ctx, userB); len(other) != 0 {
		t.Fatalf("用户 B 不应看到他人地址，实际 %d 条", len(other))
	}
}

func TestAddress_Validation(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	userID := insertUser(t, pool, "user")

	cases := []struct {
		name string
		in   service.AddressInput
	}{
		{"空收货人", service.AddressInput{RecipientName: "  ", Phone: "13800138000", Detail: "某某路 1 号"}},
		{"空详细地址", service.AddressInput{RecipientName: "张三", Phone: "13800138000", Detail: "  "}},
		{"手机号过短", service.AddressInput{RecipientName: "张三", Phone: "123", Detail: "某某路 1 号"}},
		{"手机号含字母", service.AddressInput{RecipientName: "张三", Phone: "1380013800a", Detail: "某某路 1 号"}},
		{"手机号过长", service.AddressInput{RecipientName: "张三", Phone: "1380013800013800138000", Detail: "某某路 1 号"}},
		{"收货人过长", service.AddressInput{RecipientName: strings.Repeat("名", 65), Phone: "13800138000", Detail: "某某路 1 号"}},
		{"详细地址过长", service.AddressInput{RecipientName: "张三", Phone: "13800138000", Detail: strings.Repeat("路", 257)}},
		{"地区过长", service.AddressInput{RecipientName: "张三", Phone: "13800138000", Region: strings.Repeat("省", 129), Detail: "某某路 1 号"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.CreateAddress(ctx, userID, tc.in); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("错误 = %v，want ErrValidation", err)
			}
		})
	}
	if list, _ := svc.ListAddresses(ctx, userID); len(list) != 0 {
		t.Fatalf("非法输入不应写入任何地址，实际 %d 条", len(list))
	}
}

func TestOrder_RequiresAddressAndUsesSnapshot(t *testing.T) {
	svc, pool := newTestService(t)
	ctx := context.Background()
	skuID, userID := seedStockFixture(t, pool, 10)
	cleanupOrdersForUser(t, pool, userID)

	// 清掉夹具的默认地址：无地址用户下实物单必须被拒，且不能预占库存。
	if _, err := pool.Exec(ctx, `DELETE FROM user_addresses WHERE user_id = $1`, userID); err != nil {
		t.Fatalf("清理夹具地址失败: %v", err)
	}
	lines := []service.OrderLineInput{{SkuID: skuID, Qty: 1}}
	if _, err := svc.CreateOrder(ctx, userID, "", lines); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("无收货地址下实物单错误 = %v，want ErrValidation", err)
	}
	if got := stockOf(t, pool, skuID); got != 10 {
		t.Fatalf("无地址下单失败后库存 = %d，want 10（不能预占）", got)
	}

	// 地址 A 自动默认：不传 address_id 时使用默认地址并快照进订单。
	addrA, err := svc.CreateAddress(ctx, userID, addressInputFor("张三", "13800138000", "北京市朝阳区", "建国路 1 号"))
	if err != nil {
		t.Fatalf("新增地址 A 失败: %v", err)
	}
	view, err := svc.CreateOrder(ctx, userID, "", lines)
	if err != nil {
		t.Fatalf("有默认地址后下单失败: %v", err)
	}
	if view.Order.ShippingName != "张三" || view.Order.ShippingPhone != "13800138000" ||
		view.Order.ShippingAddress != "北京市朝阳区 建国路 1 号" {
		t.Fatalf("订单收货快照不对: name=%q phone=%q address=%q",
			view.Order.ShippingName, view.Order.ShippingPhone, view.Order.ShippingAddress)
	}
	if got := stockOf(t, pool, skuID); got != 9 {
		t.Fatalf("下单后库存 = %d，want 9", got)
	}

	// 显式 address_id 优先于默认地址。
	addrB, err := svc.CreateAddress(ctx, userID, addressInputFor("李四", "13900139000", "", "上海市浦东新区世纪大道 2 号"))
	if err != nil {
		t.Fatalf("新增地址 B 失败: %v", err)
	}
	viewB, err := svc.CreateOrderWithAddress(ctx, userID, "", lines, addrB.ID)
	if err != nil {
		t.Fatalf("指定地址 B 下单失败: %v", err)
	}
	if viewB.Order.ShippingName != "李四" || viewB.Order.ShippingPhone != "13900139000" ||
		viewB.Order.ShippingAddress != "上海市浦东新区世纪大道 2 号" {
		t.Fatalf("指定地址 B 的快照不对（应优先于默认地址）: name=%q phone=%q address=%q",
			viewB.Order.ShippingName, viewB.Order.ShippingPhone, viewB.Order.ShippingAddress)
	}
	if got := stockOf(t, pool, skuID); got != 8 {
		t.Fatalf("第二单后库存 = %d，want 8", got)
	}

	// 越权用别人的地址、或用不存在的地址：一律 404，不预占库存。
	otherUser := insertUser(t, pool, "user")
	otherAddr, err := svc.CreateAddress(ctx, otherUser, addressInputFor("外人", "13700137000", "", "别人的地址"))
	if err != nil {
		t.Fatalf("新增他人地址失败: %v", err)
	}
	if _, err := svc.CreateOrderWithAddress(ctx, userID, "", lines, otherAddr.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("使用他人地址下单错误 = %v，want ErrNotFound", err)
	}
	if _, err := svc.CreateOrderWithAddress(ctx, userID, "", lines, uuid.NewString()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("使用不存在地址下单错误 = %v，want ErrNotFound", err)
	}
	if got := stockOf(t, pool, skuID); got != 8 {
		t.Fatalf("地址无效的下单失败后库存 = %d，want 8", got)
	}

	// 快照不随地址簿变化：修改/删除地址 A 后，第一单的收货信息仍是下单时的值。
	if _, err := svc.UpdateAddress(ctx, userID, addrA.ID, addressInputFor("张三改名", "13800138999", "广东省深圳市", "南山区 9 号")); err != nil {
		t.Fatalf("修改地址 A 失败: %v", err)
	}
	if err := svc.DeleteAddress(ctx, userID, addrA.ID); err != nil {
		t.Fatalf("删除地址 A 失败: %v", err)
	}
	detail, err := svc.GetOrder(ctx, userID, view.Order.ID)
	if err != nil {
		t.Fatalf("查询历史订单失败: %v", err)
	}
	if detail.Order.ShippingName != "张三" || detail.Order.ShippingPhone != "13800138000" ||
		detail.Order.ShippingAddress != "北京市朝阳区 建国路 1 号" {
		t.Fatalf("修改/删除地址簿改动了历史订单快照: %+v", detail.Order)
	}
}
