package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"

	"tunedeck/server/internal/config"
	"tunedeck/server/internal/consts"
	"tunedeck/server/internal/model"
)

type memSettingsKV struct {
	data map[string]string
}

func (m *memSettingsKV) Get(_ context.Context, key string) (string, bool, error) {
	v, ok := m.data[key]
	return v, ok, nil
}

func (m *memSettingsKV) Set(_ context.Context, key, value string) error {
	m.data[key] = value
	return nil
}

func TestAIServiceConfigAndChatJSON(t *testing.T) {
	var seenAuth string
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": "```json\n{\"stage\":\"sft\",\"reason\":\"适合指令微调\"}\n```",
					},
				},
			},
		})
	}))
	defer mockLLM.Close()

	kv := &memSettingsKV{data: map[string]string{}}
	aiSvc := NewAIService(&config.AppConfig{}, kv)

	normalUser := &model.User{ID: 2, Role: consts.RoleUser}
	adminUser := &model.User{ID: 1, Role: consts.RoleAdmin}

	if _, err := aiSvc.SaveConfig(context.Background(), normalUser, AIProviderConfig{
		BaseURL: mockLLM.URL,
		APIKey:  "sk-test-12345678",
		Model:   "deepseek-chat",
	}); gerror.Code(err) != gcode.CodeSecurityReason {
		t.Fatalf("普通用户保存 AI 配置应被拒绝，实际: %v", err)
	}

	view, err := aiSvc.SaveConfig(context.Background(), adminUser, AIProviderConfig{
		BaseURL: mockLLM.URL,
		APIKey:  "sk-test-12345678",
		Model:   "deepseek-chat",
	})
	if err != nil || !view.Configured || !view.HasAPIKey || strings.Contains(view.MaskedKey, "12345678") {
		t.Fatalf("保存 AI 配置视图异常: view=%+v err=%v", view, err)
	}

	// 二次保存留空 APIKey 应自动沿用旧密钥
	view2, err := aiSvc.SaveConfig(context.Background(), adminUser, AIProviderConfig{
		BaseURL: mockLLM.URL,
		APIKey:  "",
		Model:   "qwen-plus",
	})
	if err != nil || !view2.HasAPIKey || view2.Model != "qwen-plus" {
		t.Fatalf("留空 APIKey 未保留原密钥: view=%+v err=%v", view2, err)
	}

	var parsed struct {
		Stage  string `json:"stage"`
		Reason string `json:"reason"`
	}
	if err = aiSvc.ChatJSON(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}, &parsed, 0.2, 200); err != nil {
		t.Fatalf("ChatJSON 解析失败: %v", err)
	}
	if parsed.Stage != "sft" || seenAuth != "Bearer sk-test-12345678" {
		t.Fatalf("AI 调用结果或鉴权头异常: parsed=%+v auth=%s", parsed, seenAuth)
	}
}

func TestCollectFromZipAndFilterNoise(t *testing.T) {
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	addFile := func(name string, body []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	addFile("demo/main.go", []byte("package main\nfunc main() { println(\"hi\") }\n"))
	addFile("demo/node_modules/pkg/index.js", []byte("console.log('ignored')"))
	addFile("demo/go.sum", []byte("github.com/foo v1.0.0 h1:abc"))
	addFile("demo/logo.png", []byte{0x89, 0x50, 0x4E, 0x47, 0x00, 0x01})
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	summary, err := collectFromUploads([]UploadedSourceFile{
		{Filename: "demo.zip", Content: zbuf.Bytes()},
	})
	if err != nil {
		t.Fatalf("解压采集失败: %v", err)
	}
	if summary.TotalFiles != 1 || summary.Docs[0].Path != "demo/main.go" || summary.SkippedFiles < 3 {
		t.Fatalf("ZIP 过滤结果不符合预期: total=%d skipped=%d docs=%+v", summary.TotalFiles, summary.SkippedFiles, summary.Docs)
	}
}

func TestCollectFromWebURLs(t *testing.T) {
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>TuneDeck 指南</title><style>body{color:red}</style></head>
		<body><nav>导航栏噪音</nav><main><h1>快速上手</h1><p>上传代码压缩包即可开始微调。</p></main><script>alert(1)</script></body></html>`))
	}))
	defer webSrv.Close()

	summary, err := collectFromWebURLs(context.Background(), []string{webSrv.URL}, webSrv.Client())
	if err != nil {
		t.Fatalf("网页抓取失败: %v", err)
	}
	text := summary.Docs[0].Content
	if !strings.Contains(text, "TuneDeck 指南") || !strings.Contains(text, "上传代码压缩包即可开始微调") {
		t.Fatalf("正文提取不完整: %s", text)
	}
	if strings.Contains(text, "alert(1)") || strings.Contains(text, "导航栏噪音") {
		t.Fatalf("未过滤 script/nav 噪音: %s", text)
	}

	if _, err = collectFromWebURLs(context.Background(), []string{"http://169.254.169.254/latest/meta-data"}, webSrv.Client()); err == nil {
		t.Fatalf("云元数据地址应当被拦截")
	}
}

func TestIngestAnalyzeAndManualSwitchToPT(t *testing.T) {
	callIdx := 0
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		callIdx++
		content := `{"stage":"sft","reason":"用户希望按团队规范写 GoFrame 代码，推荐 SFT。","systemPrompt":"你是 GoFrame 资深架构师。"}`
		if callIdx >= 2 {
			content = `[{"messages":[{"role":"system","content":"你是 GoFrame 资深架构师。"},{"role":"user","content":"如何写一个健康检查接口？"},{"role":"assistant","content":"func Health() string { return \"ok\" }"}]}]`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": content}},
			},
		})
	}))
	defer mockLLM.Close()

	aiSvc := NewAIService(&config.AppConfig{
		AIBaseURL: mockLLM.URL,
		AIModel:   "mock-model",
	}, nil)
	ingestSvc := NewIngestService(&config.AppConfig{DataDir: t.TempDir()}, nil, aiSvc, nil)

	analysis, err := ingestSvc.Analyze(context.Background(), 10, AnalyzeIngestInput{
		Name:        "后端源码集",
		SourceType:  "files",
		Instruction: "希望模型学会按我们的 GoFrame 规范写接口",
		Files: []UploadedSourceFile{
			{Filename: "health.go", Content: []byte("package ctrl\nfunc Health() string { return \"ok\" }\n")},
		},
	})
	if err != nil {
		t.Fatalf("AI 智能分析失败: %v", err)
	}
	if analysis.RecommendedStage != "sft" || !analysis.AIUsed || len(analysis.PreviewSamples) != 1 {
		t.Fatalf("AI 分析预览不符合预期: %+v", analysis)
	}

	// 用户手动纠正为 PT 模式，重新试转预览应直接返回 text 格式样本
	ptView, err := ingestSvc.RePreview(context.Background(), 10, analysis.SessionID, RePreviewInput{
		Stage: "pt",
	})
	if err != nil {
		t.Fatalf("手动切换 PT 预览失败: %v", err)
	}
	if ptView.RecommendedStage != "pt" || len(ptView.PreviewSamples) == 0 || !strings.Contains(string(ptView.PreviewSamples[0]), `"text"`) {
		t.Fatalf("PT 预览结果异常: %+v", ptView)
	}

	// 验证 parseAndNormalizeJSONL 能直接识别 text 格式
	_, fmtName, count, _, err := parseAndNormalizeJSONL([]byte("{\"text\":\"// file: a.go\\npackage main\"}\n"))
	if err != nil || fmtName != "text" || count != 1 {
		t.Fatalf("text 格式解析失败: err=%v fmt=%s count=%d", err, fmtName, count)
	}
}

func TestBuildGitBasicAuthHeader(t *testing.T) {
	// 1. 公开仓库：全空返回空头
	h, secs, err := buildGitBasicAuthHeader("", "", "")
	if err != nil || h != "" || len(secs) != 0 {
		t.Fatalf("公开仓库结果异常: h=%q secs=%v err=%v", h, secs, err)
	}

	// 2. 账号 + 密码认证
	h2, secs2, err := buildGitBasicAuthHeader("alice", "s3cr3t!", "")
	if err != nil || !strings.HasPrefix(h2, "Authorization: Basic ") || len(secs2) != 2 {
		t.Fatalf("账号密码认证结果异常: h=%q secs=%v err=%v", h2, secs2, err)
	}

	// 3. 仅访问令牌（oauth2:token）
	h3, secs3, err := buildGitBasicAuthHeader("", "", "tok_123456")
	if err != nil || !strings.HasPrefix(h3, "Authorization: Basic ") || len(secs3) != 2 {
		t.Fatalf("令牌认证结果异常: h=%q secs=%v err=%v", h3, secs3, err)
	}

	// 4. 只填密码未填账号应拦截
	if _, _, err = buildGitBasicAuthHeader("", "onlypass", ""); err == nil {
		t.Fatalf("只填密码未填账号应当返回参数错误")
	}
	// 5. 只填账号未填密码或令牌应拦截
	if _, _, err = buildGitBasicAuthHeader("alice", "", ""); err == nil {
		t.Fatalf("只填账号未填密码应当返回参数错误")
	}
}

func TestIngestUnlimitedChunksAndOptionalMaxChunks(t *testing.T) {
	// 构造 420 个源码文件，验证不再被旧的 300 切片或 400 文件硬上限截断。
	files := make([]UploadedSourceFile, 0, 420)
	for i := 0; i < 420; i++ {
		files = append(files, UploadedSourceFile{
			Filename: fmt.Sprintf("pkg/mod_%03d.go", i),
			Content:  []byte(fmt.Sprintf("package pkg\nfunc Fn%d() int { return %d }\n", i, i)),
		})
	}

	repo := newMemIngestRepo()
	svc := NewIngestService(&config.AppConfig{DataDir: t.TempDir()}, nil, nil, repo)

	analysis, err := svc.Analyze(context.Background(), 9, AnalyzeIngestInput{
		Name:       "大仓库测试",
		SourceType: "files",
		Files:      files,
	})
	if err != nil {
		t.Fatalf("大仓库 Analyze 失败: %v", err)
	}
	if analysis.TotalFiles != 420 || analysis.TotalChunks != 420 || analysis.TruncatedFiles != 0 {
		t.Fatalf("大仓库不应被 300/400 截断: files=%d chunks=%d truncated=%d", analysis.TotalFiles, analysis.TotalChunks, analysis.TruncatedFiles)
	}
	if analysis.EstimatedAICalls != 0 {
		t.Fatalf("PT 模式预计调 AI 次数应为 0，实际: %d", analysis.EstimatedAICalls)
	}

	// 1. 不填 MaxChunks（0）：全量入队 420 块
	fullTask, err := svc.StartConvert(context.Background(), 9, analysis.SessionID, StartConvertInput{
		Name:  "大仓库全量PT",
		Stage: "pt",
	})
	if err != nil {
		t.Fatalf("全量 StartConvert 失败: %v", err)
	}
	if fullTask.TotalChunks != 420 {
		t.Fatalf("全量入队应保留 420 个切片，实际: %d", fullTask.TotalChunks)
	}

	// 2. 显式传入 MaxChunks=50：精确只截取前 50 块
	limitedTask, err := svc.StartConvert(context.Background(), 9, analysis.SessionID, StartConvertInput{
		Name:      "大仓库限量50块",
		Stage:     "pt",
		MaxChunks: 50,
	})
	if err != nil {
		t.Fatalf("限量 StartConvert 失败: %v", err)
	}
	if limitedTask.TotalChunks != 50 {
		t.Fatalf("限量入队应精确截取 50 个切片，实际: %d", limitedTask.TotalChunks)
	}
}
