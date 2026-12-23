package cmd

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"
	"github.com/gogf/gf/v2/os/gcmd"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/controller"
	"tunedeck/server/internal/dbmigrate"
	"tunedeck/server/internal/middleware"
	"tunedeck/server/internal/service"
	"tunedeck/server/internal/store"
	"tunedeck/server/internal/trainerclient"
)

var Main = gcmd.Command{
	Name:  "tunedeck-server",
	Usage: "tunedeck-server",
	Brief: "TuneDeck 大模型微调控制台后端服务（GoFrame v2 + PostgreSQL）",
	Func: func(ctx context.Context, _ *gcmd.Parser) error {
		appCfg := config.Load(ctx)

		if err := dbmigrate.WaitAndMigrate(ctx); err != nil {
			return err
		}

		var (
			userStore          = store.NewUserStore()
			datasetStore       = store.NewDatasetStore()
			datasetSourceStore = store.NewDatasetSourceStore()
			ingestStore        = store.NewIngestStore()
			jobStore           = store.NewJobStore()
			exportStore        = store.NewExportStore()
			settingsStore      = store.NewSettingsStore()
			trainerCli         = trainerclient.New(appCfg.TrainerURL, appCfg.TrainerToken)

			authSvc      = service.NewAuthService(appCfg, userStore)
			aiSvc        = service.NewAIService(appCfg, settingsStore)
			datasetSvc   = service.NewDatasetService(appCfg, datasetStore)
			ingestSvc    = service.NewIngestService(appCfg, datasetSvc, aiSvc, ingestStore)
			modelSvc     = service.NewModelService(appCfg, trainerCli)
			jobSvc       = service.NewJobService(appCfg, jobStore, datasetSvc, modelSvc, trainerCli)
			exportSvc    = service.NewExportService(appCfg, exportStore, jobSvc, trainerCli)
			compareSvc   = service.NewCompareService(appCfg, jobSvc, trainerCli)
			telemetrySvc = service.NewTelemetryService(appCfg, trainerCli)
			dashboardSvc = service.NewDashboardService(appCfg, jobSvc, datasetSvc, modelSvc, telemetrySvc)

			healthCtrl      = controller.NewHealthController()
			authPublicCtrl  = controller.NewAuthPublicController(authSvc)
			authPrivateCtrl = controller.NewAuthPrivateController(authSvc)
			systemCtrl      = controller.NewSystemController(trainerCli, modelSvc, dashboardSvc)
			aiCtrl          = controller.NewAIController(aiSvc)
			modelCtrl       = controller.NewModelController(modelSvc)
			datasetCtrl     = controller.NewDatasetController(datasetSvc)
			ingestCtrl      = controller.NewIngestController(ingestSvc)
			jobCtrl         = controller.NewJobController(jobSvc)
			exportCtrl      = controller.NewExportController(exportSvc)
			compareCtrl     = controller.NewCompareController(compareSvc)
		)
		datasetSvc.SetSourceRepo(datasetSourceStore)
		ingestSvc.SetSourceRepo(datasetSourceStore)

		if err := authSvc.BootstrapAdmin(ctx); err != nil {
			return err
		}

		syncCtx, cancelSync := context.WithCancel(ctx)
		defer cancelSync()
		go jobSvc.StartSyncLoop(syncCtx)
		go ingestSvc.StartQueueLoop(syncCtx)
		go exportSvc.StartSyncLoop(syncCtx)
		go telemetrySvc.StartSampleLoop(syncCtx)

		s := g.Server()
		s.Group("/api/v1", func(group *ghttp.RouterGroup) {
			group.Middleware(middleware.CORS, middleware.Response)

			// 公开接口：健康检查、登录、注册、注册开关查询
			group.Bind(healthCtrl, authPublicCtrl)

			// 受保护业务接口：统一要求已登录，内部严格按 user_id 隔离数据
			group.Group("/", func(authed *ghttp.RouterGroup) {
				authed.Middleware(middleware.RequireAuth(authSvc))
				authed.Bind(authPrivateCtrl, systemCtrl, aiCtrl, modelCtrl, datasetCtrl, ingestCtrl, jobCtrl, exportCtrl, compareCtrl)
				authed.GET("/datasets/{id}/download", controller.NewDatasetDownloadHandler(datasetSvc))
				authed.GET("/jobs/{id}/artifacts/download", controller.NewJobDownloadHandler(jobSvc))
				authed.GET("/jobs/{id}/artifacts/archive", controller.NewJobArchiveHandler(jobSvc))
				authed.GET("/exports/{id}/artifacts/download", controller.NewExportDownloadHandler(exportSvc))
			})
		})

		mountFrontendSPA(ctx, s, appCfg.StaticDir)
		s.Run()
		return nil
	},
}

// mountFrontendSPA 在存在构建好的前端目录时，提供单端口一体化 SPA 静态托管。
// 这样部署时只需暴露后端一个端口，无需额外维护 Nginx 容器。
func mountFrontendSPA(ctx context.Context, s *ghttp.Server, staticDir string) {
	indexPath := filepath.Join(staticDir, "index.html")
	if _, err := os.Stat(indexPath); err != nil {
		g.Log().Infof(ctx, "未检测到前端构建目录 (%s)，以纯 API 模式运行", staticDir)
		return
	}
	g.Log().Infof(ctx, "已启用一体化前端静态托管: %s", staticDir)

	s.BindHandler("/*", func(r *ghttp.Request) {
		reqPath := r.URL.Path
		if strings.HasPrefix(reqPath, "/api/") || reqPath == "/api.json" || strings.HasPrefix(reqPath, "/swagger") {
			r.Response.WriteStatus(http.StatusNotFound)
			return
		}
		cleaned := filepath.Clean(strings.TrimPrefix(reqPath, "/"))
		if cleaned != "." && cleaned != "" && !strings.HasPrefix(cleaned, "..") {
			candidate := filepath.Join(staticDir, cleaned)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				r.Response.ServeFile(candidate)
				return
			}
		}
		// 前端路由回退至 index.html
		r.Response.ServeFile(indexPath)
	})
}
