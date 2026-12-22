package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

// maxAddressesPerUser 是每个用户能保存的收货地址上限。
// 没有上限的话，地址簿会变成一个可以无限写入的表（免费存储 + 列表越来越慢）。
const maxAddressesPerUser = 20

// phonePattern 允许 5–20 位：可选 + 号开头，其余为数字、空格、连字符。
// 不写成只认 11 位手机号的 `^1[3-9]\d{9}$`：座机、国际号码、带分机的写法
// 在真实收货场景里都存在，把合法地址挡在门外比放进一个奇怪的号码更糟。
var phonePattern = regexp.MustCompile(`^\+?[0-9][0-9 -]{4,19}$`)

const (
	maxAddressNameRunes   = 64
	maxAddressRegionRunes = 128
	maxAddressDetailRunes = 256
)

// AddressInput 是新增/修改地址的输入。
type AddressInput struct {
	RecipientName string
	Phone         string
	Region        string
	Detail        string
	IsDefault     bool // 仅 Create 使用；Update 刻意不接受（默认标记只能通过设默认/新增/删除提升改变）
}

type normalizedAddress struct {
	recipientName string
	phone         string
	region        string
	detail        string
}

func normalizeAddressInput(in AddressInput) (normalizedAddress, error) {
	out := normalizedAddress{
		recipientName: strings.TrimSpace(in.RecipientName),
		phone:         strings.TrimSpace(in.Phone),
		region:        strings.TrimSpace(in.Region),
		detail:        strings.TrimSpace(in.Detail),
	}
	if out.recipientName == "" {
		return normalizedAddress{}, domain.UserFacingf("请填写收货人姓名", domain.ErrValidation)
	}
	if utf8.RuneCountInString(out.recipientName) > maxAddressNameRunes {
		return normalizedAddress{}, domain.UserFacingf("收货人姓名过长", domain.ErrValidation)
	}
	if !phonePattern.MatchString(out.phone) {
		return normalizedAddress{}, domain.UserFacingf("请填写有效的收货手机号", domain.ErrValidation)
	}
	if out.region != "" && utf8.RuneCountInString(out.region) > maxAddressRegionRunes {
		return normalizedAddress{}, domain.UserFacingf("所在地区过长", domain.ErrValidation)
	}
	if out.detail == "" {
		return normalizedAddress{}, domain.UserFacingf("请填写详细收货地址", domain.ErrValidation)
	}
	if utf8.RuneCountInString(out.detail) > maxAddressDetailRunes {
		return normalizedAddress{}, domain.UserFacingf("详细地址过长", domain.ErrValidation)
	}
	return out, nil
}

// fullAddress 把地区与详细地址拼成订单快照里的一行地址。
func fullAddress(region, detail string) string {
	if region == "" {
		return detail
	}
	return region + " " + detail
}

// lockUserAddressesTx 把同一用户的地址簿写操作串行化（行锁在事务结束时释放）。
// 没有它，两个并发的新增都可能判断"当前没有默认地址"并各自插入默认地址，
// 撞上 user_addresses_default_uniq 变成偶发 500。
func lockUserAddressesTx(ctx context.Context, q *repo.Queries, userID string) error {
	if _, err := q.LockUserForAddress(ctx, userID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("锁定用户地址簿失败: %w", err)
	}
	return nil
}

// ListAddresses 返回当前用户的全部地址，默认地址排在最前。
func (s *Service) ListAddresses(ctx context.Context, userID string) ([]repo.UserAddress, error) {
	items, err := s.Q.ListAddressesForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("查询收货地址失败: %w", err)
	}
	return items, nil
}

// CreateAddress 新增收货地址。
//   - 第一条地址自动成为默认地址（不管请求里 is_default 传什么）；
//   - 显式 is_default=true 会取消原默认地址（同一事务，先清后设）；
//   - 超过 maxAddressesPerUser 返回 ErrConflict（409）。
func (s *Service) CreateAddress(ctx context.Context, userID string, in AddressInput) (repo.UserAddress, error) {
	norm, err := normalizeAddressInput(in)
	if err != nil {
		return repo.UserAddress{}, err
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return repo.UserAddress{}, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	if err := lockUserAddressesTx(ctx, q, userID); err != nil {
		return repo.UserAddress{}, err
	}
	count, err := q.CountAddressesForUser(ctx, userID)
	if err != nil {
		return repo.UserAddress{}, fmt.Errorf("统计收货地址失败: %w", err)
	}
	if count >= maxAddressesPerUser {
		return repo.UserAddress{}, domain.UserFacingf("收货地址最多保存 20 条", domain.ErrConflict)
	}
	makeDefault := in.IsDefault || count == 0
	if makeDefault && count > 0 {
		if err := q.ClearDefaultAddress(ctx, userID); err != nil {
			return repo.UserAddress{}, fmt.Errorf("取消原默认地址失败: %w", err)
		}
	}
	addr, err := q.CreateAddress(ctx, repo.CreateAddressParams{
		UserID:        userID,
		RecipientName: norm.recipientName,
		Phone:         norm.phone,
		Region:        norm.region,
		Detail:        norm.detail,
		IsDefault:     makeDefault,
	})
	if err != nil {
		return repo.UserAddress{}, fmt.Errorf("新增收货地址失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return repo.UserAddress{}, fmt.Errorf("提交事务失败: %w", err)
	}
	return addr, nil
}

// UpdateAddress 修改地址内容，不改变默认标记。非本人地址一律 ErrNotFound（不泄露存在性）。
func (s *Service) UpdateAddress(ctx context.Context, userID, addressID string, in AddressInput) (repo.UserAddress, error) {
	norm, err := normalizeAddressInput(in)
	if err != nil {
		return repo.UserAddress{}, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return repo.UserAddress{}, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)
	if err := lockUserAddressesTx(ctx, q, userID); err != nil {
		return repo.UserAddress{}, err
	}
	addr, err := q.UpdateAddressForUser(ctx, repo.UpdateAddressForUserParams{
		ID:            addressID,
		UserID:        userID,
		RecipientName: norm.recipientName,
		Phone:         norm.phone,
		Region:        norm.region,
		Detail:        norm.detail,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.UserAddress{}, domain.ErrNotFound
		}
		return repo.UserAddress{}, fmt.Errorf("修改收货地址失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return repo.UserAddress{}, fmt.Errorf("提交事务失败: %w", err)
	}
	return addr, nil
}

// DeleteAddress 删除自己的地址。删除的是默认地址时，把剩余地址里最新的一条提升为默认，
// 保证"用户仍有地址时一定恰好有一个默认地址"——否则用户下单不传 address_id 会突然 400。
func (s *Service) DeleteAddress(ctx context.Context, userID, addressID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	if err := lockUserAddressesTx(ctx, q, userID); err != nil {
		return err
	}
	existing, err := q.GetAddressForUser(ctx, repo.GetAddressForUserParams{ID: addressID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		return fmt.Errorf("查询收货地址失败: %w", err)
	}
	n, err := q.DeleteAddressForUser(ctx, repo.DeleteAddressForUserParams{ID: addressID, UserID: userID})
	if err != nil {
		return fmt.Errorf("删除收货地址失败: %w", err)
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	if existing.IsDefault {
		if _, err := q.PromoteNewestAddressDefault(ctx, userID); err != nil {
			return fmt.Errorf("提升新默认地址失败: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

// SetDefaultAddress 把自己的某个地址设为默认地址（先清旧默认、再设新的，同一事务）。
func (s *Service) SetDefaultAddress(ctx context.Context, userID, addressID string) (repo.UserAddress, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return repo.UserAddress{}, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.Q.WithTx(tx)

	if err := lockUserAddressesTx(ctx, q, userID); err != nil {
		return repo.UserAddress{}, err
	}
	if _, err := q.GetAddressForUser(ctx, repo.GetAddressForUserParams{ID: addressID, UserID: userID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.UserAddress{}, domain.ErrNotFound
		}
		return repo.UserAddress{}, fmt.Errorf("查询收货地址失败: %w", err)
	}
	if err := q.ClearDefaultAddress(ctx, userID); err != nil {
		return repo.UserAddress{}, fmt.Errorf("取消原默认地址失败: %w", err)
	}
	addr, err := q.SetAddressDefault(ctx, repo.SetAddressDefaultParams{ID: addressID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return repo.UserAddress{}, domain.ErrNotFound
		}
		return repo.UserAddress{}, fmt.Errorf("设置默认地址失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return repo.UserAddress{}, fmt.Errorf("提交事务失败: %w", err)
	}
	return addr, nil
}

// orderShipping 是下单时写入订单的收货信息快照。
type orderShipping struct {
	Name    string
	Phone   string
	Address string
}

// resolveShippingAddressTx 解析下单使用的收货地址快照。
//   - addressID 非空：必须是当前用户自己的地址（不存在或属于别人 → ErrNotFound 404，不泄露存在性）；
//   - addressID 为空：取默认地址；用户没有任何地址 → ErrValidation（400，提示先添加地址）。
//
// 刻意返回快照值而不是地址 ID：订单不引用地址簿，之后改/删地址不影响历史订单。
func resolveShippingAddressTx(ctx context.Context, q *repo.Queries, userID, addressID string) (orderShipping, error) {
	var addr repo.UserAddress
	var err error
	if addressID != "" {
		addr, err = q.GetAddressForUser(ctx, repo.GetAddressForUserParams{ID: addressID, UserID: userID})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return orderShipping{}, domain.ErrNotFound
			}
			return orderShipping{}, fmt.Errorf("查询收货地址失败: %w", err)
		}
	} else {
		addr, err = q.GetDefaultAddressForUser(ctx, userID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return orderShipping{}, domain.UserFacingf("请先添加并选择收货地址", domain.ErrValidation)
			}
			return orderShipping{}, fmt.Errorf("查询默认收货地址失败: %w", err)
		}
	}
	return orderShipping{
		Name:    addr.RecipientName,
		Phone:   addr.Phone,
		Address: fullAddress(addr.Region, addr.Detail),
	}, nil
}
