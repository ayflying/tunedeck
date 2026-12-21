package cmd

import (
	"testing"

	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"

	"tunedeck/server/internal/controller"
)

// TestRouteRegistrationNoConflict 回归校验：真实启动 GoFrame 路由树，确保所有控制器绑定无重复路由冲突。
func TestRouteRegistrationNoConflict(t *testing.T) {
	s := g.Server("tunedeck-route-check")
	s.SetAddr("127.0.0.1:0")
	s.SetDumpRouterMap(false)
	s.Group("/api/v1", func(group *ghttp.RouterGroup) {
		group.Bind(
			controller.NewHealthController(),
			controller.NewAuthPublicController(nil),
		)
		group.Group("/", func(authed *ghttp.RouterGroup) {
			authed.Bind(
				controller.NewAuthPrivateController(nil),
				controller.NewSystemController(nil, nil, nil),
				controller.NewAIController(nil),
				controller.NewModelController(nil),
				controller.NewDatasetController(nil),
				controller.NewIngestController(nil),
				controller.NewJobController(nil),
				controller.NewExportController(nil),
				controller.NewCompareController(nil),
			)
			authed.GET("/datasets/{id}/download", controller.NewDatasetDownloadHandler(nil))
			authed.GET("/jobs/{id}/artifacts/download", controller.NewJobDownloadHandler(nil))
			authed.GET("/jobs/{id}/artifacts/archive", controller.NewJobArchiveHandler(nil))
			authed.GET("/exports/{id}/artifacts/download", controller.NewExportDownloadHandler(nil))
		})
	})

	if err := s.Start(); err != nil {
		t.Fatalf("启动 GoFrame 路由校验服务失败: %v", err)
	}
	defer func() { _ = s.Shutdown() }()

	routes := s.GetRoutes()
	seen := make(map[string]string, len(routes))
	for _, r := range routes {
		key := r.Method + ":" + r.Route
		seen[key] = r.Handler.Name
	}
	for _, required := range []string{
		"POST:/api/v1/datasets/merge",
		"POST:/api/v1/datasets/distill/scan",
		"POST:/api/v1/datasets/distill/generate",
		"GET:/api/v1/datasets/{id}/download",
		"GET:/api/v1/exports",
		"POST:/api/v1/exports",
		"GET:/api/v1/exports/{id}/artifacts/download",
		"GET:/api/v1/jobs/{id}/artifacts/download",
		"GET:/api/v1/jobs/{id}/artifacts/archive",
		"GET:/api/v1/compare/status",
		"POST:/api/v1/compare/run",
	} {
		if _, ok := seen[required]; !ok {
			t.Fatalf("缺少核心路由 %s", required)
		}
	}
}
