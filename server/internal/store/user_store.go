package store

import (
	"context"
	"time"

	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/model"
)

// UserStore 封装用户与会话表的 PostgreSQL 读写操作。
type UserStore struct{}

func NewUserStore() *UserStore {
	return &UserStore{}
}

// CountUsers 返回当前已注册用户总数，用于判断首个用户是否自动赋予管理员角色。
func (s *UserStore) CountUsers(ctx context.Context) (int64, error) {
	v, err := g.DB().GetValue(ctx, "SELECT COUNT(1) FROM td_users")
	if err != nil {
		return 0, gerror.Wrap(err, "统计用户数量失败")
	}
	return v.Int64(), nil
}

// CreateUser 插入新用户并返回生成的自增 ID。
func (s *UserStore) CreateUser(ctx context.Context, username, displayName, passwordHash, role string) (*model.User, error) {
	rec, err := g.DB().GetOne(
		ctx,
		`INSERT INTO td_users (username, display_name, password_hash, role)
		 VALUES (?, ?, ?, ?)
		 RETURNING id, username, display_name, password_hash, role, created_at, updated_at`,
		username, displayName, passwordHash, role,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "创建用户失败")
	}
	var user model.User
	if err = rec.Struct(&user); err != nil {
		return nil, gerror.Wrap(err, "解析新用户记录失败")
	}
	return &user, nil
}

// GetByUsername 按用户名查询用户，不存在时返回 (nil, nil)。
func (s *UserStore) GetByUsername(ctx context.Context, username string) (*model.User, error) {
	rec, err := g.DB().GetOne(
		ctx,
		`SELECT id, username, display_name, password_hash, role, created_at, updated_at
		 FROM td_users WHERE username = ?`,
		username,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "按用户名查询失败")
	}
	if rec.IsEmpty() {
		return nil, nil
	}
	var user model.User
	if err = rec.Struct(&user); err != nil {
		return nil, gerror.Wrap(err, "解析用户记录失败")
	}
	return &user, nil
}

// CreateSession 写入哈希后的会话令牌，数据库不保存明文 token。
func (s *UserStore) CreateSession(ctx context.Context, tokenHash string, userID int64, expiresAt time.Time) error {
	_, err := g.DB().Exec(
		ctx,
		`INSERT INTO td_sessions (token_hash, user_id, expires_at) VALUES (?, ?, ?)`,
		tokenHash, userID, expiresAt,
	)
	if err != nil {
		return gerror.Wrap(err, "写入用户会话失败")
	}
	return nil
}

// GetUserBySessionHash 按会话哈希查询未过期的用户；无效或过期返回 (nil, nil)。
func (s *UserStore) GetUserBySessionHash(ctx context.Context, tokenHash string) (*model.User, error) {
	rec, err := g.DB().GetOne(
		ctx,
		`SELECT u.id, u.username, u.display_name, u.password_hash, u.role, u.created_at, u.updated_at
		 FROM td_sessions s
		 INNER JOIN td_users u ON u.id = s.user_id
		 WHERE s.token_hash = ? AND s.expires_at > NOW()`,
		tokenHash,
	)
	if err != nil {
		return nil, gerror.Wrap(err, "校验会话失败")
	}
	if rec.IsEmpty() {
		return nil, nil
	}
	var user model.User
	if err = rec.Struct(&user); err != nil {
		return nil, gerror.Wrap(err, "解析会话用户失败")
	}
	return &user, nil
}

// DeleteSession 注销单条会话令牌。
func (s *UserStore) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := g.DB().Exec(ctx, `DELETE FROM td_sessions WHERE token_hash = ?`, tokenHash)
	if err != nil {
		return gerror.Wrap(err, "删除会话失败")
	}
	return nil
}

// PurgeExpiredSessions 定期清理已过期会话，保持会话表轻量。
func (s *UserStore) PurgeExpiredSessions(ctx context.Context) error {
	_, err := g.DB().Exec(ctx, `DELETE FROM td_sessions WHERE expires_at <= NOW()`)
	return err
}
