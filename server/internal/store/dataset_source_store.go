package store

import (
	"context"
	"strings"

	"github.com/gogf/gf/v2/errors/gerror"
	"github.com/gogf/gf/v2/frame/g"

	"tunedeck/server/internal/model"
)

// DatasetSourceStore 封装数据集样本原文指纹溯源表（td_dataset_sample_sources）的 PostgreSQL 访问。
// 所有查询均强制按 user_id 过滤，确保多用户之间指纹互不串扰。
type DatasetSourceStore struct{}

func NewDatasetSourceStore() *DatasetSourceStore {
	return &DatasetSourceStore{}
}

// BatchInsert 分批写入数据集样本的原文指纹映射，冲突时按 (dataset_id, line_no) 幂等更新。
func (s *DatasetSourceStore) BatchInsert(ctx context.Context, records []model.DatasetSampleSource) error {
	if len(records) == 0 {
		return nil
	}

	// 单次最多写入 500 条（500 * 7 = 3500 个参数，远低于 PostgreSQL 65535 参数上限）。
	const batchSize = 500
	for start := 0; start < len(records); start += batchSize {
		end := start + batchSize
		if end > len(records) {
			end = len(records)
		}
		chunk := records[start:end]

		var (
			placeholders = make([]string, 0, len(chunk))
			args         = make([]any, 0, len(chunk)*7)
		)
		for _, r := range chunk {
			placeholders = append(placeholders, "(?, ?, ?, ?, ?, ?, ?)")
			args = append(args,
				r.DatasetID,
				r.UserID,
				r.Stage,
				r.LineNo,
				r.SourceHash,
				r.SampleHash,
				r.SourcePath,
			)
		}

		sql := `INSERT INTO td_dataset_sample_sources
			(dataset_id, user_id, stage, line_no, source_hash, sample_hash, source_path)
			VALUES ` + strings.Join(placeholders, ",") + `
			ON CONFLICT (dataset_id, line_no) DO UPDATE SET
				stage = EXCLUDED.stage,
				source_hash = EXCLUDED.source_hash,
				sample_hash = EXCLUDED.sample_hash,
				source_path = EXCLUDED.source_path`
		if _, err := g.DB().Exec(ctx, sql, args...); err != nil {
			return gerror.Wrap(err, "批量写入数据集样本原文指纹失败")
		}
	}
	return nil
}

// FindExistingSourceHashes 查询指定用户在同训练阶段下已存在数据集里的原文指纹集合。
// 因外键带 ON DELETE CASCADE，已删除数据集的指纹会自动消失，不会误判。
func (s *DatasetSourceStore) FindExistingSourceHashes(
	ctx context.Context,
	userID int64,
	stage string,
	hashes []string,
) (map[string]struct{}, error) {
	found := make(map[string]struct{})
	unique := dedupeHashes(hashes)
	if len(unique) == 0 {
		return found, nil
	}

	const batchSize = 1000
	for start := 0; start < len(unique); start += batchSize {
		end := start + batchSize
		if end > len(unique) {
			end = len(unique)
		}
		part := unique[start:end]

		placeholders := make([]string, len(part))
		args := make([]any, 0, len(part)+2)
		args = append(args, userID, stage)
		for i, h := range part {
			placeholders[i] = "?"
			args = append(args, h)
		}

		sql := `SELECT DISTINCT source_hash
			FROM td_dataset_sample_sources
			WHERE user_id = ? AND stage = ? AND source_hash IN (` + strings.Join(placeholders, ",") + `)`
		rows, err := g.DB().GetAll(ctx, sql, args...)
		if err != nil {
			return nil, gerror.Wrap(err, "查询历史已采集原文指纹失败")
		}
		for _, r := range rows {
			if h := strings.TrimSpace(r["source_hash"].String()); h != "" {
				found[h] = struct{}{}
			}
		}
	}
	return found, nil
}

// ListByDatasetIDs 按数据集 ID 列表批量加载当前用户的样本原文指纹（datasetID -> lineNo -> 溯源记录）。
func (s *DatasetSourceStore) ListByDatasetIDs(
	ctx context.Context,
	userID int64,
	datasetIDs []string,
) (map[string]map[int]model.DatasetSampleSource, error) {
	result := make(map[string]map[int]model.DatasetSampleSource)
	uniqueIDs := dedupeHashes(datasetIDs)
	if len(uniqueIDs) == 0 {
		return result, nil
	}

	placeholders := make([]string, len(uniqueIDs))
	args := make([]any, 0, len(uniqueIDs)+1)
	args = append(args, userID)
	for i, id := range uniqueIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}

	sql := `SELECT dataset_id, user_id, stage, line_no, source_hash, sample_hash, source_path
		FROM td_dataset_sample_sources
		WHERE user_id = ? AND dataset_id IN (` + strings.Join(placeholders, ",") + `)
		ORDER BY dataset_id ASC, line_no ASC`
	rows, err := g.DB().GetAll(ctx, sql, args...)
	if err != nil {
		return nil, gerror.Wrap(err, "批量查询数据集样本原文指纹失败")
	}
	for _, r := range rows {
		var item model.DatasetSampleSource
		if err = r.Struct(&item); err != nil {
			return nil, gerror.Wrap(err, "解析样本原文指纹记录失败")
		}
		byLine, ok := result[item.DatasetID]
		if !ok {
			byLine = make(map[int]model.DatasetSampleSource)
			result[item.DatasetID] = byLine
		}
		byLine[item.LineNo] = item
	}
	return result, nil
}

func dedupeHashes(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
