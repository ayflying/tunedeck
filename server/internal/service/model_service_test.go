package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/model"
	"tunedeck/server/internal/trainerclient"
)

func TestModelServiceListSkipsHiddenStagingDir(t *testing.T) {
	modelsDir := t.TempDir()
	readyDir := filepath.Join(modelsDir, "Qwen3-8B")
	stagingDir := filepath.Join(modelsDir, ".downloading", "Qwen3-4B")
	if err := os.MkdirAll(readyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(readyDir, "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagingDir, "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewModelService(&config.AppConfig{ModelsDir: modelsDir}, nil)
	list, err := svc.ListBaseModels(context.Background())
	if err != nil {
		t.Fatalf("扫描模型列表失败: %v", err)
	}
	if len(list) != 1 || list[0].Name != "Qwen3-8B" || !list[0].Ready {
		t.Fatalf("期望仅返回就绪模型 Qwen3-8B 且跳过 .downloading，实际: %+v", list)
	}
}

func TestModelServiceDownloadAuthAndProxy(t *testing.T) {
	var receivedToken string
	var receivedReq trainerclient.StartModelDownloadRequest
	var deletedName string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedToken = r.Header.Get(consts.InternalTokenHeader)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/models/downloads":
			_ = json.NewDecoder(r.Body).Decode(&receivedReq)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"task": map[string]any{
					"id":              "dl-001",
					"repoId":          receivedReq.RepoID,
					"localName":       receivedReq.LocalName,
					"source":          receivedReq.Source,
					"targetPath":      "/models/" + receivedReq.LocalName,
					"status":          "downloading",
					"progress":        0,
					"downloadedBytes": 0,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/models/downloads":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tasks": []map[string]any{
					{"id": "dl-001", "repoId": "Qwen/Qwen3-8B", "status": "downloading"},
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/models/Qwen3-8B":
			deletedName = "Qwen3-8B"
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cli := trainerclient.New(srv.URL, "internal-secret")
	svc := NewModelService(&config.AppConfig{ModelsDir: t.TempDir()}, cli)

	normalUser := &model.User{ID: 2, Username: "alice", Role: consts.RoleUser}
	adminUser := &model.User{ID: 1, Username: "admin", Role: consts.RoleAdmin}

	// 普通用户禁止发起下载或删除
	if _, err := svc.StartDownload(context.Background(), normalUser, StartModelDownloadInput{
		RepoID: "Qwen/Qwen3-8B",
		Source: "modelscope",
	}); gerror.Code(err) != gcode.CodeSecurityReason {
		t.Fatalf("普通用户发起下载应返回权限不足，实际: %v", err)
	}
	if err := svc.DeleteBaseModel(context.Background(), normalUser, "Qwen3-8B"); gerror.Code(err) != gcode.CodeSecurityReason {
		t.Fatalf("普通用户删除模型应返回权限不足，实际: %v", err)
	}

	// 非法参数应在控制面直接拦截
	if _, err := svc.StartDownload(context.Background(), adminUser, StartModelDownloadInput{
		RepoID: "../bad",
		Source: "modelscope",
	}); gerror.Code(err) != gcode.CodeInvalidParameter {
		t.Fatalf("非法仓库名应返回参数错误，实际: %v", err)
	}

	// 管理员正常发起拉取
	task, err := svc.StartDownload(context.Background(), adminUser, StartModelDownloadInput{
		RepoID: "Qwen/Qwen3-8B",
		Source: "modelscope",
		Token:  "hf_dummy",
	})
	if err != nil {
		t.Fatalf("管理员发起拉取失败: %v", err)
	}
	if task.ID != "dl-001" || receivedToken != "internal-secret" || receivedReq.LocalName != "Qwen3-8B" {
		t.Fatalf("透传结果不符合预期: task=%+v req=%+v token=%s", task, receivedReq, receivedToken)
	}

	// 所有登录用户均可查询下载列表
	tasks, err := svc.ListDownloads(context.Background())
	if err != nil || len(tasks) != 1 {
		t.Fatalf("查询下载列表失败: err=%v len=%d", err, len(tasks))
	}

	// 管理员删除模型
	if err = svc.DeleteBaseModel(context.Background(), adminUser, "Qwen3-8B"); err != nil || deletedName != "Qwen3-8B" {
		t.Fatalf("管理员删除模型失败: err=%v deleted=%s", err, deletedName)
	}
}
