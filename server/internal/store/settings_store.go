package store

import (
	"context"

	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"
)

// SettingsStore 读写 td_settings 键值配置表，用于保存 OpenAI 兼容接口等全局配置。
type SettingsStore struct{}

func NewSettingsStore() *SettingsStore {
	return &SettingsStore{}
}

// Get 查询指定配置键的字符串值；不存在时返回 ("", false, nil)。
func (s *SettingsStore) Get(ctx context.Context, key string) (string, bool, error) {
	rec, err := g.DB().GetOne(ctx, `SELECT value FROM td_settings WHERE key = ?`, key)
	if err != nil {
		return "", false, gerror.Wrapf(err, "读取系统配置 %s 失败", key)
	}
	if rec.IsEmpty() {
		return "", false, nil
	}
	return rec["value"].String(), true, nil
}

// Set 幂等写入或更新指定配置键。
func (s *SettingsStore) Set(ctx context.Context, key, value string) error {
	_, err := g.DB().Exec(
		ctx,
		`INSERT INTO td_settings (key, value, updated_at)
		 VALUES (?, ?, NOW())
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`,
		key, value,
	)
	if err != nil {
		return gerror.Wrapf(err, "保存系统配置 %s 失败", key)
	}
	return nil
}
