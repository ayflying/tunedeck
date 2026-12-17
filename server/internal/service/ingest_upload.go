package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/google/uuid"
)

const (
	defaultUploadChunkBytes int64 = 5 * 1024 * 1024        // 默认每片 5MB，兼容主流反向代理默认限制
	minUploadChunkBytes     int64 = 1 * 1024 * 1024        // 最小单片 1MB
	maxUploadChunkBytes     int64 = 20 * 1024 * 1024       // 最大单片 20MB
	maxChunkedUploadBytes   int64 = 2 * 1024 * 1024 * 1024 // 分片上传单文件上限 2GB
	uploadSessionTTL              = 2 * time.Hour          // 未提交分析的临时上传分片保留时长
)

var safeUploadIDPattern = regexp.MustCompile(`^[a-zA-Z0-9-]{8,64}$`)

// InitUploadInput 初始化一个大文件/ZIP 分片上传会话。
type InitUploadInput struct {
	Filename  string
	FileSize  int64
	ChunkSize int64
}

// InitUploadView 返回分片上传会话元数据，供前端按固定分片大小依次上传。
type InitUploadView struct {
	UploadID    string `json:"uploadId"`
	Filename    string `json:"filename"`
	FileSize    int64  `json:"fileSize"`
	ChunkSize   int64  `json:"chunkSize"`
	TotalChunks int    `json:"totalChunks"`
}

// UploadChunkView 返回单个分片落盘后的上传进度。
type UploadChunkView struct {
	UploadID       string `json:"uploadId"`
	ChunkIndex     int    `json:"chunkIndex"`
	UploadedChunks int    `json:"uploadedChunks"`
	TotalChunks    int    `json:"totalChunks"`
	Completed      bool   `json:"completed"`
}

type stagedUploadMeta struct {
	UploadID    string    `json:"uploadId"`
	UserID      int64     `json:"userId"`
	Filename    string    `json:"filename"`
	FileSize    int64     `json:"fileSize"`
	ChunkSize   int64     `json:"chunkSize"`
	TotalChunks int       `json:"totalChunks"`
	CreatedAt   time.Time `json:"createdAt"`
}

type stagedUploadFile struct {
	UploadID    string
	Filename    string
	PayloadPath string
	DirPath     string
}

var uploadLocks sync.Map // map[string]*sync.Mutex，按 uploadID 串行化并发分片写入

func lockForUpload(uploadID string) *sync.Mutex {
	val, _ := uploadLocks.LoadOrStore(uploadID, &sync.Mutex{})
	return val.(*sync.Mutex)
}

func isSafeUploadID(id string) bool {
	return safeUploadIDPattern.MatchString(strings.TrimSpace(id))
}

func normalizeUploadChunkSize(req int64) int64 {
	if req <= 0 {
		return defaultUploadChunkBytes
	}
	if req < minUploadChunkBytes {
		return minUploadChunkBytes
	}
	if req > maxUploadChunkBytes {
		return maxUploadChunkBytes
	}
	return req
}

func expectedUploadChunkSize(meta *stagedUploadMeta, chunkIndex int) int64 {
	if chunkIndex < meta.TotalChunks-1 {
		return meta.ChunkSize
	}
	return meta.FileSize - int64(chunkIndex)*meta.ChunkSize
}

func sanitizeUploadFilename(raw string) string {
	clean := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	base := filepath.Base(clean)
	if base == "" || base == "." || base == "/" || base == ".." {
		return ""
	}
	return base
}

func (s *IngestService) userUploadsRoot(userID int64) (string, error) {
	relDir := filepath.ToSlash(filepath.Join("users", fmt.Sprintf("%d", userID), ".uploads"))
	return s.resolveIngestWorkDir(relDir)
}

func (s *IngestService) resolveUploadDir(userID int64, uploadID string) (string, error) {
	cleanID := strings.TrimSpace(uploadID)
	if !isSafeUploadID(cleanID) {
		return "", gerror.NewCode(gcode.CodeInvalidParameter, "上传会话 ID 无效")
	}
	relDir := filepath.ToSlash(filepath.Join("users", fmt.Sprintf("%d", userID), ".uploads", cleanID))
	return s.resolveIngestWorkDir(relDir)
}

// InitUpload 创建当前用户的分片上传会话，支持大体积 ZIP 与单文件（最高 2GB）低内存落盘。
func (s *IngestService) InitUpload(_ context.Context, userID int64, in InitUploadInput) (*InitUploadView, error) {
	filename := sanitizeUploadFilename(in.Filename)
	if filename == "" {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "上传文件名无效")
	}
	if in.FileSize <= 0 {
		return nil, gerror.NewCode(gcode.CodeInvalidParameter, "上传文件不能为空")
	}
	if in.FileSize > maxChunkedUploadBytes {
		return nil, gerror.NewCodef(
			gcode.CodeInvalidParameter,
			"单个上传文件不能超过 %dGB",
			maxChunkedUploadBytes/(1024*1024*1024),
		)
	}

	// 顺手清理当前用户超过有效期的残余临时上传目录，防止中途取消导致磁盘泄漏。
	s.cleanupExpiredUploadsForUser(userID)

	chunkSize := normalizeUploadChunkSize(in.ChunkSize)
	totalChunks := int((in.FileSize + chunkSize - 1) / chunkSize)
	uploadID := uuid.NewString()

	dirPath, err := s.resolveUploadDir(userID, uploadID)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Join(dirPath, "chunks"), 0o755); err != nil {
		return nil, gerror.Wrap(err, "创建分片暂存目录失败")
	}

	meta := &stagedUploadMeta{
		UploadID:    uploadID,
		UserID:      userID,
		Filename:    filename,
		FileSize:    in.FileSize,
		ChunkSize:   chunkSize,
		TotalChunks: totalChunks,
		CreatedAt:   time.Now().UTC(),
	}
	if err = writeUploadMeta(dirPath, meta); err != nil {
		_ = os.RemoveAll(dirPath)
		return nil, err
	}

	return &InitUploadView{
		UploadID:    meta.UploadID,
		Filename:    meta.Filename,
		FileSize:    meta.FileSize,
		ChunkSize:   meta.ChunkSize,
		TotalChunks: meta.TotalChunks,
	}, nil
}

// UploadChunk 接收并校验单个分片，按偏移量直接写入 payload.bin（不产生二次合并拷贝，支持失败重试）。
func (s *IngestService) UploadChunk(
	_ context.Context,
	userID int64,
	uploadID string,
	chunkIndex int,
	reader io.Reader,
) (*UploadChunkView, error) {
	dirPath, err := s.resolveUploadDir(userID, uploadID)
	if err != nil {
		return nil, err
	}
	meta, err := readUploadMeta(dirPath)
	if err != nil {
		return nil, gerror.NewCode(gcode.CodeNotFound, "上传会话不存在或已过期，请重新上传")
	}
	if meta.UserID != userID {
		return nil, gerror.NewCode(gcode.CodeNotAuthorized, "无权操作该上传会话")
	}
	if chunkIndex < 0 || chunkIndex >= meta.TotalChunks {
		return nil, gerror.NewCodef(gcode.CodeInvalidParameter, "分片序号越界（有效范围 0~%d）", meta.TotalChunks-1)
	}

	expectedLen := expectedUploadChunkSize(meta, chunkIndex)
	data, err := io.ReadAll(io.LimitReader(reader, expectedLen+1))
	if err != nil {
		return nil, gerror.Wrapf(err, "读取第 %d 个分片数据失败", chunkIndex+1)
	}
	if int64(len(data)) != expectedLen {
		return nil, gerror.NewCodef(
			gcode.CodeInvalidParameter,
			"第 %d 个分片大小不匹配（期望 %d 字节，实际 %d 字节）",
			chunkIndex+1, expectedLen, len(data),
		)
	}

	mu := lockForUpload(meta.UploadID)
	mu.Lock()
	defer mu.Unlock()

	payloadPath := filepath.Join(dirPath, "payload.bin")
	f, err := os.OpenFile(payloadPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, gerror.Wrap(err, "打开分片目标文件失败")
	}
	offset := int64(chunkIndex) * meta.ChunkSize
	if _, err = f.WriteAt(data, offset); err != nil {
		_ = f.Close()
		return nil, gerror.Wrapf(err, "写入第 %d 个分片失败", chunkIndex+1)
	}
	if err = f.Close(); err != nil {
		return nil, gerror.Wrap(err, "刷新分片文件句柄失败")
	}

	markerPath := filepath.Join(dirPath, "chunks", fmt.Sprintf("%d.ok", chunkIndex))
	if err = os.WriteFile(markerPath, []byte("1"), 0o644); err != nil {
		return nil, gerror.Wrap(err, "记录分片完成标记失败")
	}

	uploaded := countUploadedChunkMarkers(filepath.Join(dirPath, "chunks"))
	return &UploadChunkView{
		UploadID:       meta.UploadID,
		ChunkIndex:     chunkIndex,
		UploadedChunks: uploaded,
		TotalChunks:    meta.TotalChunks,
		Completed:      uploaded >= meta.TotalChunks,
	}, nil
}

// AbortUpload 取消并立即清理指定分片上传会话对应的临时文件。
func (s *IngestService) AbortUpload(_ context.Context, userID int64, uploadID string) error {
	dirPath, err := s.resolveUploadDir(userID, uploadID)
	if err != nil {
		return err
	}
	uploadLocks.Delete(strings.TrimSpace(uploadID))
	_ = os.RemoveAll(dirPath)
	return nil
}

// resolveCompletedUploads 校验所有指定的分片上传会话已完整就绪，并返回其磁盘文件路径供分析阶段流式读取。
func (s *IngestService) resolveCompletedUploads(userID int64, uploadIDs []string) ([]stagedUploadFile, error) {
	seen := make(map[string]bool, len(uploadIDs))
	result := make([]stagedUploadFile, 0, len(uploadIDs))

	for _, rawID := range uploadIDs {
		id := strings.TrimSpace(rawID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true

		dirPath, err := s.resolveUploadDir(userID, id)
		if err != nil {
			return nil, err
		}
		meta, err := readUploadMeta(dirPath)
		if err != nil {
			return nil, gerror.NewCode(gcode.CodeNotFound, "分片上传会话不存在或已过期，请重新上传文件")
		}
		if meta.UserID != userID {
			return nil, gerror.NewCode(gcode.CodeNotAuthorized, "无权使用该上传会话")
		}

		chunksDir := filepath.Join(dirPath, "chunks")
		for idx := 0; idx < meta.TotalChunks; idx++ {
			markerPath := filepath.Join(chunksDir, fmt.Sprintf("%d.ok", idx))
			if _, statErr := os.Stat(markerPath); statErr != nil {
				return nil, gerror.NewCodef(
					gcode.CodeInvalidOperation,
					"文件 %s 尚有分片未上传完成（缺少第 %d/%d 片），请重试上传",
					meta.Filename, idx+1, meta.TotalChunks,
				)
			}
		}

		payloadPath := filepath.Join(dirPath, "payload.bin")
		fi, err := os.Stat(payloadPath)
		if err != nil || fi.Size() != meta.FileSize {
			return nil, gerror.NewCodef(
				gcode.CodeInvalidOperation,
				"文件 %s 合并体积校验未通过，请重新上传",
				meta.Filename,
			)
		}

		result = append(result, stagedUploadFile{
			UploadID:    meta.UploadID,
			Filename:    meta.Filename,
			PayloadPath: payloadPath,
			DirPath:     dirPath,
		})
	}
	return result, nil
}

func (s *IngestService) cleanupExpiredUploadsForUser(userID int64) {
	root, err := s.userUploadsRoot(userID)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-uploadSessionTTL)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirPath := filepath.Join(root, entry.Name())
		if info, statErr := entry.Info(); statErr == nil && info.ModTime().Before(cutoff) {
			uploadLocks.Delete(entry.Name())
			_ = os.RemoveAll(dirPath)
		}
	}
}

func writeUploadMeta(dirPath string, meta *stagedUploadMeta) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return gerror.Wrap(err, "序列化上传元数据失败")
	}
	tmpPath := filepath.Join(dirPath, "meta.json.tmp")
	finalPath := filepath.Join(dirPath, "meta.json")
	if err = os.WriteFile(tmpPath, raw, 0o644); err != nil {
		return gerror.Wrap(err, "写入上传元数据失败")
	}
	if err = os.Rename(tmpPath, finalPath); err != nil {
		return gerror.Wrap(err, "提交上传元数据失败")
	}
	return nil
}

func readUploadMeta(dirPath string) (*stagedUploadMeta, error) {
	raw, err := os.ReadFile(filepath.Join(dirPath, "meta.json"))
	if err != nil {
		return nil, err
	}
	var meta stagedUploadMeta
	if err = json.Unmarshal(raw, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func countUploadedChunkMarkers(chunksDir string) int {
	entries, err := os.ReadDir(chunksDir)
	if err != nil {
		return 0
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".ok") {
			count++
		}
	}
	return count
}
