package service

import (
	"archive/zip"
	"context"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gogf/gf/v2/errors/gcode"
	"github.com/gogf/gf/v2/errors/gerror"
)

// JobArchiveEntry 描述待打入 LoRA 结果 ZIP 包的单个产物文件。
type JobArchiveEntry struct {
	AbsPath   string
	ZipPath   string
	SizeBytes int64
}

// PrepareArtifactsArchive 校验权限并筛选指定训练任务的可导出产物文件列表：
// - 若根目录已生成最终 LoRA 权重（adapter_config.json / adapter_model.*），自动跳过体积庞大的中间 checkpoint-* 目录，确保下载包精简可直接推理/挂载；
// - 若任务尚未写完最终权重（例如中断任务），则打包目录内全部已有文件供用户备份恢复。
func (s *JobService) PrepareArtifactsArchive(ctx context.Context, userID int64, jobID string) (string, []JobArchiveEntry, error) {
	job, err := s.jobs.GetByIDForUser(ctx, jobID, userID)
	if err != nil {
		return "", nil, err
	}
	if job == nil {
		return "", nil, gerror.NewCode(gcode.CodeNotFound, "训练任务不存在或无权导出")
	}
	absOutDir, err := safeJoin(s.cfg.OutputDir, job.OutputRelDir)
	if err != nil {
		return "", nil, err
	}

	entries, err := collectArchiveEntries(absOutDir)
	if err != nil {
		return "", nil, err
	}
	return sanitizeOutputFilename(job.Name) + "-lora.zip", entries, nil
}

// 列表和实际下载共享文件筛选与排序，避免将中间检查点算进下载量。
func collectArchiveEntries(absOutDir string) ([]JobArchiveEntry, error) {
	hasRootAdapter := false
	for _, marker := range []string{"adapter_config.json", "adapter_model.safetensors", "adapter_model.bin"} {
		if info, statErr := os.Stat(filepath.Join(absOutDir, marker)); statErr == nil && !info.IsDir() {
			hasRootAdapter = true
			break
		}
	}

	var entries []JobArchiveEntry
	walkErr := filepath.WalkDir(absOutDir, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return nil
		}
		if p == absOutDir {
			return nil
		}
		rel, relErr := filepath.Rel(absOutDir, p)
		if relErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			if hasRootAdapter && strings.HasPrefix(d.Name(), "checkpoint-") {
				return filepath.SkipDir
			}
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			return nil
		}
		entries = append(entries, JobArchiveEntry{
			AbsPath:   p,
			ZipPath:   relSlash,
			SizeBytes: info.Size(),
		})
		return nil
	})
	if walkErr != nil {
		return nil, gerror.Wrap(walkErr, "扫描任务产物目录失败")
	}
	if len(entries) == 0 {
		return nil, gerror.NewCode(gcode.CodeNotFound, "当前训练任务暂无可导出的产物文件")
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].ZipPath < entries[j].ZipPath
	})

	return entries, nil
}

// archiveSize 按 archive/zip 的 Store 流式布局计数，列表刷新无需读取权重或预打包。
func archiveSize(entries []JobArchiveEntry) int64 {
	if len(entries) == 0 {
		return 0
	}
	var offset, directory int64
	for _, item := range entries {
		// FileInfoHeader 在本地头和中央目录都写入 9 字节扩展时间戳。
		nameAndTime := int64(len(item.ZipPath)) + 9
		directory += 46 + nameAndTime
		if item.SizeBytes >= math.MaxUint32 || offset >= math.MaxUint32 {
			directory += 28 // ZIP64 扩展字段
		}
		offset += 30 + nameAndTime + item.SizeBytes + 16 // 本地头、数据、数据描述符
		if item.SizeBytes >= math.MaxUint32 {
			offset += 8 // ZIP64 数据描述符
		}
	}
	total := offset + directory + 22
	if len(entries) >= math.MaxUint16 || offset >= math.MaxUint32 || directory >= math.MaxUint32 {
		total += 56 + 20 // ZIP64 结束记录及定位器
	}
	return total
}

// StreamArtifactsArchive 统一使用 Store，使下载大小仅由文件元数据决定。
func StreamArtifactsArchive(w io.Writer, entries []JobArchiveEntry) error {
	zw := zip.NewWriter(w)
	for _, item := range entries {
		f, err := os.Open(item.AbsPath)
		if err != nil {
			_ = zw.Close()
			return err
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			_ = zw.Close()
			return err
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			_ = f.Close()
			_ = zw.Close()
			return err
		}
		hdr.Name = item.ZipPath
		hdr.Method = zip.Store

		entryWriter, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = f.Close()
			_ = zw.Close()
			return err
		}
		if _, err = io.Copy(entryWriter, f); err != nil {
			_ = f.Close()
			_ = zw.Close()
			return err
		}
		_ = f.Close()
	}
	return zw.Close()
}
