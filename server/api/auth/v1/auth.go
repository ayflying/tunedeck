package v1

import (
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/model"
)

type AuthConfigReq struct {
	g.Meta `path:"/auth/config" method:"get" tags:"认证" summary:"获取认证配置（是否开放注册）"`
}

type AuthConfigRes struct {
	AllowRegister bool `json:"allowRegister"`
}

type RegisterReq struct {
	g.Meta      `path:"/auth/register" method:"post" tags:"认证" summary:"注册新账号并自动登录"`
	Username    string `json:"username" v:"required|length:3,32|regex:^[a-zA-Z0-9_-]+$#请输入用户名|用户名长度需在 3-32 位|用户名仅支持字母、数字、下划线和短横线"`
	Password    string `json:"password" v:"required|length:6,64#请输入密码|密码长度需在 6-64 位"`
	DisplayName string `json:"displayName" v:"max-length:64#昵称最多 64 字"`
}

type AuthRes struct {
	Token string      `json:"token"`
	User  *model.User `json:"user"`
}

type LoginReq struct {
	g.Meta   `path:"/auth/login" method:"post" tags:"认证" summary:"账号密码登录"`
	Username string `json:"username" v:"required#请输入用户名"`
	Password string `json:"password" v:"required#请输入密码"`
}

type LogoutReq struct {
	g.Meta `path:"/auth/logout" method:"post" tags:"认证" summary:"退出当前会话"`
}

type LogoutRes struct {
	OK bool `json:"ok"`
}

type MeReq struct {
	g.Meta `path:"/auth/me" method:"get" tags:"认证" summary:"获取当前登录用户信息"`
}

type MeRes struct {
	User *model.User `json:"user"`
}
