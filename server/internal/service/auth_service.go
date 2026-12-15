package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"
	"golang.org/x/crypto/bcrypt"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/model"
	"tunedeck/server/internal/store"
)

// AuthService 处理用户注册、登录、会话签发与校验。
// 设计边界：会话明文令牌仅通过 Cookie/Bearer 返回客户端，数据库仅持久化其 SHA-256 哈希。
type AuthService struct {
	cfg   *config.AppConfig
	users *store.UserStore
}

func NewAuthService(cfg *config.AppConfig, users *store.UserStore) *AuthService {
	return &AuthService{cfg: cfg, users: users}
}

// BootstrapAdmin 根据环境变量按需创建初始管理员账号（幂等，已存在则跳过）。
func (s *AuthService) BootstrapAdmin(ctx context.Context) error {
	if s.cfg.AdminUsername == "" || s.cfg.AdminPassword == "" {
		return nil
	}
	existing, err := s.users.GetByUsername(ctx, s.cfg.AdminUsername)
	if err != nil {
		return err
	}
	if existing != nil {
		return nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(s.cfg.AdminPassword), bcrypt.DefaultCost)
	if err != nil {
		return gerror.Wrap(err, "加密初始管理员密码失败")
	}
	if _, err = s.users.CreateUser(ctx, s.cfg.AdminUsername, "管理员", string(hash), consts.RoleAdmin); err != nil {
		return err
	}
	g.Log().Infof(ctx, "已自动初始化管理员账号: %s", s.cfg.AdminUsername)
	return nil
}

// AllowRegister 返回当前是否开放自助注册。
func (s *AuthService) AllowRegister() bool {
	return s.cfg.AllowRegister
}

// SessionTTL 返回会话有效期。
func (s *AuthService) SessionTTL() time.Duration {
	return time.Duration(s.cfg.SessionTTLHours) * time.Hour
}

// Register 注册新用户并自动签发登录令牌；系统首个注册用户自动成为管理员。
func (s *AuthService) Register(ctx context.Context, username, password, displayName string) (*model.User, string, error) {
	if !s.cfg.AllowRegister {
		return nil, "", gerror.NewCode(gcode.CodeNotAuthorized, "当前系统已关闭自助注册，请联系管理员")
	}
	username = strings.TrimSpace(strings.ToLower(username))
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}

	existing, err := s.users.GetByUsername(ctx, username)
	if err != nil {
		return nil, "", err
	}
	if existing != nil {
		return nil, "", gerror.NewCode(gcode.CodeInvalidParameter, "该用户名已被注册")
	}

	count, err := s.users.CountUsers(ctx)
	if err != nil {
		return nil, "", err
	}
	role := consts.RoleUser
	if count == 0 {
		role = consts.RoleAdmin
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, "", gerror.Wrap(err, "密码加密失败")
	}
	user, err := s.users.CreateUser(ctx, username, displayName, string(hash), role)
	if err != nil {
		return nil, "", err
	}

	token, err := s.issueSession(ctx, user.ID)
	if err != nil {
		return nil, "", err
	}
	return user, token, nil
}

// Login 校验账号密码并签发新会话令牌。
func (s *AuthService) Login(ctx context.Context, username, password string) (*model.User, string, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	user, err := s.users.GetByUsername(ctx, username)
	if err != nil {
		return nil, "", err
	}
	if user == nil {
		return nil, "", gerror.NewCode(gcode.CodeNotAuthorized, "用户名或密码错误")
	}
	if err = bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return nil, "", gerror.NewCode(gcode.CodeNotAuthorized, "用户名或密码错误")
	}

	token, err := s.issueSession(ctx, user.ID)
	if err != nil {
		return nil, "", err
	}
	return user, token, nil
}

// Authenticate 根据明文令牌校验并返回有效用户。
func (s *AuthService) Authenticate(ctx context.Context, rawToken string) (*model.User, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, nil
	}
	return s.users.GetUserBySessionHash(ctx, hashToken(rawToken))
}

// Logout 注销指定会话令牌。
func (s *AuthService) Logout(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	return s.users.DeleteSession(ctx, hashToken(rawToken))
}

func (s *AuthService) issueSession(ctx context.Context, userID int64) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", gerror.Wrap(err, "生成安全会话令牌失败")
	}
	rawToken := hex.EncodeToString(buf)
	expiresAt := time.Now().Add(s.SessionTTL())
	if err := s.users.CreateSession(ctx, hashToken(rawToken), userID, expiresAt); err != nil {
		return "", err
	}
	_ = s.users.PurgeExpiredSessions(ctx)
	return rawToken, nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
