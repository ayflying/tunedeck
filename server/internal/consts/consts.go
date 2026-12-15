package consts

const (
	// SessionCookieName 会话 Cookie 名称（HttpOnly，防前端脚本窃取）
	SessionCookieName = "tunedeck_session"

	// ContextUserKey 存储在请求上下文中的当前已认证用户键名
	ContextUserKey = "tunedeck_current_user"

	// ContextTokenKey 存储在请求上下文中的原始会话令牌键名（用于退出注销）
	ContextTokenKey = "tunedeck_session_token"

	// InternalTokenHeader 后端与内网 trainer 通信的共享密钥请求头
	InternalTokenHeader = "X-Internal-Token"

	RoleAdmin = "admin"
	RoleUser  = "user"

	JobStatusQueued    = "queued"
	JobStatusRunning   = "running"
	JobStatusSucceeded = "succeeded"
	JobStatusFailed    = "failed"
	JobStatusCancelled = "cancelled"
)
