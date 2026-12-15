package config

import (
	"context"
	"os"
	"strconv"
	"strings"

	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/os/gcfg"
)

// AppConfig 汇总 TuneDeck 运行期业务配置。
// 优先级：环境变量 > manifest/config/config.yaml > 代码安全默认值。
type AppConfig struct {
	DataDir         string
	ModelsDir       string
	OutputDir       string
	StaticDir       string
	TrainerURL      string
	TrainerToken    string
	SessionTTLHours int
	AllowRegister   bool
	AdminUsername   string
	AdminPassword   string
	AIBaseURL       string
	AIAPIKey        string
	AIModel         string
}

// Load 从 GoFrame 配置与环境变量加载统一配置，确保容器编排下只需设置 env 即可生效。
func Load(ctx context.Context) *AppConfig {
	cfg := g.Cfg()
	app := &AppConfig{
		DataDir:         strCfg(ctx, cfg, "tunedeck.dataDir", "TUNEDECK_DATA_DIR", "/data"),
		ModelsDir:       strCfg(ctx, cfg, "tunedeck.modelsDir", "TUNEDECK_MODELS_DIR", "/models"),
		OutputDir:       strCfg(ctx, cfg, "tunedeck.outputDir", "TUNEDECK_OUTPUT_DIR", "/output"),
		StaticDir:       strCfg(ctx, cfg, "tunedeck.staticDir", "TUNEDECK_STATIC_DIR", "/app/web"),
		TrainerURL:      strings.TrimRight(strCfg(ctx, cfg, "tunedeck.trainerUrl", "TUNEDECK_TRAINER_URL", "http://trainer:8090"), "/"),
		TrainerToken:    strCfg(ctx, cfg, "tunedeck.trainerToken", "TUNEDECK_TRAINER_TOKEN", "tunedeck-internal-token"),
		SessionTTLHours: intCfg(ctx, cfg, "tunedeck.sessionTtlHours", "TUNEDECK_SESSION_TTL_HOURS", 168),
		AllowRegister:   boolCfg(ctx, cfg, "tunedeck.allowRegister", "TUNEDECK_ALLOW_REGISTER", true),
		AdminUsername:   strings.TrimSpace(strCfg(ctx, cfg, "tunedeck.adminUsername", "TUNEDECK_ADMIN_USERNAME", "")),
		AdminPassword:   strCfg(ctx, cfg, "tunedeck.adminPassword", "TUNEDECK_ADMIN_PASSWORD", ""),
		AIBaseURL:       strings.TrimRight(strCfg(ctx, cfg, "tunedeck.aiBaseUrl", "TUNEDECK_AI_BASE_URL", ""), "/"),
		AIAPIKey:        strings.TrimSpace(strCfg(ctx, cfg, "tunedeck.aiApiKey", "TUNEDECK_AI_API_KEY", "")),
		AIModel:         strings.TrimSpace(strCfg(ctx, cfg, "tunedeck.aiModel", "TUNEDECK_AI_MODEL", "")),
	}
	if app.SessionTTLHours <= 0 {
		app.SessionTTLHours = 168
	}
	return app
}

func strCfg(ctx context.Context, cfg *gcfg.Config, yamlKey, envKey, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
		return v
	}
	if v, err := cfg.Get(ctx, yamlKey); err == nil && !v.IsNil() && strings.TrimSpace(v.String()) != "" {
		return strings.TrimSpace(v.String())
	}
	return fallback
}

func intCfg(ctx context.Context, cfg *gcfg.Config, yamlKey, envKey string, fallback int) int {
	if raw := strings.TrimSpace(os.Getenv(envKey)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			return n
		}
	}
	if v, err := cfg.Get(ctx, yamlKey); err == nil && !v.IsNil() {
		return v.Int()
	}
	return fallback
}

func boolCfg(ctx context.Context, cfg *gcfg.Config, yamlKey, envKey string, fallback bool) bool {
	if raw := strings.TrimSpace(os.Getenv(envKey)); raw != "" {
		if b, err := strconv.ParseBool(raw); err == nil {
			return b
		}
	}
	if v, err := cfg.Get(ctx, yamlKey); err == nil && !v.IsNil() {
		return v.Bool()
	}
	return fallback
}
