package controller

import (
	"context"
	"net/http"

	"github.com/gogf/gf/v2/frame/g"

	authv1 "tunedeck/server/api/auth/v1"
	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/service"
)

// AuthPublicController 承载无需登录的认证接口（登录、注册、配置查询）。
type AuthPublicController struct {
	authSvc *service.AuthService
}

func NewAuthPublicController(authSvc *service.AuthService) *AuthPublicController {
	return &AuthPublicController{authSvc: authSvc}
}

func (c *AuthPublicController) Config(_ context.Context, _ *authv1.AuthConfigReq) (*authv1.AuthConfigRes, error) {
	return &authv1.AuthConfigRes{AllowRegister: c.authSvc.AllowRegister()}, nil
}

func (c *AuthPublicController) Register(ctx context.Context, req *authv1.RegisterReq) (*authv1.AuthRes, error) {
	user, token, err := c.authSvc.Register(ctx, req.Username, req.Password, req.DisplayName)
	if err != nil {
		return nil, err
	}
	c.writeSessionCookie(ctx, token)
	return &authv1.AuthRes{Token: token, User: user}, nil
}

func (c *AuthPublicController) Login(ctx context.Context, req *authv1.LoginReq) (*authv1.AuthRes, error) {
	user, token, err := c.authSvc.Login(ctx, req.Username, req.Password)
	if err != nil {
		return nil, err
	}
	c.writeSessionCookie(ctx, token)
	return &authv1.AuthRes{Token: token, User: user}, nil
}

func (c *AuthPublicController) writeSessionCookie(ctx context.Context, token string) {
	if r := g.RequestFromCtx(ctx); r != nil {
		r.Cookie.SetHttpCookie(&http.Cookie{
			Name:     consts.SessionCookieName,
			Value:    token,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   int(c.authSvc.SessionTTL().Seconds()),
		})
	}
}

// AuthPrivateController 承载需登录态的认证接口（当前用户、退出登录）。
type AuthPrivateController struct {
	authSvc *service.AuthService
}

func NewAuthPrivateController(authSvc *service.AuthService) *AuthPrivateController {
	return &AuthPrivateController{authSvc: authSvc}
}

func (c *AuthPrivateController) Me(ctx context.Context, _ *authv1.MeReq) (*authv1.MeRes, error) {
	user, err := middleware.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	return &authv1.MeRes{User: user}, nil
}

func (c *AuthPrivateController) Logout(ctx context.Context, _ *authv1.LogoutReq) (*authv1.LogoutRes, error) {
	token := middleware.CurrentToken(ctx)
	if err := c.authSvc.Logout(ctx, token); err != nil {
		return nil, err
	}
	if r := g.RequestFromCtx(ctx); r != nil {
		r.Cookie.SetHttpCookie(&http.Cookie{
			Name:     consts.SessionCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			MaxAge:   -1,
		})
	}
	return &authv1.LogoutRes{OK: true}, nil
}
