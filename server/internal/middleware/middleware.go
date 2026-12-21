package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/net/ghttp"

	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/model"
	"tunedeck/server/internal/service"
)

// CORS 允许开发期前端跨域携带 Cookie/Token 调试。
func CORS(r *ghttp.Request) {
	r.Response.CORSDefault()
	r.Middleware.Next()
}

// Response 统一将控制器返回包装为 {code, message, data} 结构，并映射常见 HTTP 状态码。
func Response(r *ghttp.Request) {
	r.Middleware.Next()

	// 若路由已直接写入二进制流/文件下载或原始响应，则不再覆盖。
	if r.Response.BufferLength() > 0 || r.Response.BytesWritten() > 0 || r.Response.Status >= 300 && r.Response.Status < 400 {
		return
	}

	var (
		err  = r.GetError()
		res  = r.GetHandlerResponse()
		code = gerror.Code(err)
	)
	if err != nil {
		if code == gcode.CodeNil {
			code = gcode.CodeInternalError
		}
		httpStatus := mapHTTPStatus(code)
		r.Response.WriteStatus(httpStatus)
		r.Response.WriteJson(ghttp.DefaultHandlerResponse{
			Code:    code.Code(),
			Message: err.Error(),
			Data:    nil,
		})
		return
	}

	r.Response.WriteJson(ghttp.DefaultHandlerResponse{
		Code:    0,
		Message: "ok",
		Data:    res,
	})
}

// RequireAuth 校验会话令牌并将当前用户写入请求上下文；支持 HttpOnly Cookie 与 Bearer Header。
func RequireAuth(authSvc *service.AuthService) func(r *ghttp.Request) {
	return func(r *ghttp.Request) {
		rawToken := ExtractToken(r)
		if rawToken == "" {
			r.Response.WriteStatus(http.StatusUnauthorized)
			r.Response.WriteJson(ghttp.DefaultHandlerResponse{
				Code:    gcode.CodeNotAuthorized.Code(),
				Message: "请先登录",
			})
			return
		}
		user, err := authSvc.Authenticate(r.GetCtx(), rawToken)
		if err != nil {
			r.Response.WriteStatus(http.StatusInternalServerError)
			r.Response.WriteJson(ghttp.DefaultHandlerResponse{
				Code:    gcode.CodeInternalError.Code(),
				Message: "校验登录态失败",
			})
			return
		}
		if user == nil {
			r.Response.WriteStatus(http.StatusUnauthorized)
			r.Response.WriteJson(ghttp.DefaultHandlerResponse{
				Code:    gcode.CodeNotAuthorized.Code(),
				Message: "登录已过期，请重新登录",
			})
			return
		}

		ctx := context.WithValue(r.GetCtx(), consts.ContextUserKey, user)
		ctx = context.WithValue(ctx, consts.ContextTokenKey, rawToken)
		r.SetCtx(ctx)
		r.Middleware.Next()
	}
}

// ExtractToken 依次从 Authorization: Bearer 与会话 Cookie 中提取明文会话令牌。
func ExtractToken(r *ghttp.Request) string {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
		return strings.TrimSpace(authHeader[7:])
	}
	return strings.TrimSpace(r.Cookie.Get(consts.SessionCookieName).String())
}

// CurrentUser 从鉴权后的上下文读取当前用户；调用方必须位于 RequireAuth 路由组内。
func CurrentUser(ctx context.Context) (*model.User, error) {
	u, ok := ctx.Value(consts.ContextUserKey).(*model.User)
	if !ok || u == nil {
		return nil, gerror.NewCode(gcode.CodeNotAuthorized, "未登录")
	}
	return u, nil
}

// CurrentToken 从鉴权后的上下文读取当前原始会话令牌。
func CurrentToken(ctx context.Context) string {
	t, _ := ctx.Value(consts.ContextTokenKey).(string)
	return t
}

func mapHTTPStatus(code gcode.Code) int {
	switch code.Code() {
	case gcode.CodeValidationFailed.Code(), gcode.CodeInvalidParameter.Code(), gcode.CodeInvalidOperation.Code():
		return http.StatusBadRequest
	case gcode.CodeNotAuthorized.Code():
		return http.StatusUnauthorized
	case gcode.CodeSecurityReason.Code():
		return http.StatusForbidden
	case gcode.CodeNotFound.Code():
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}
